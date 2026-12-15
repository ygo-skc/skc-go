package util

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/ygo-skc/skc-go/common/v3/health"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/test/bufconn"
)

const testFullMethod = "/ygo.CardService/GetCardByID"

// interceptAndLog runs ctx through GRPCLogAttributesUnaryInterceptor, logs once from a
// handler-created logger, and returns the decoded JSON entry.
func interceptAndLog(t *testing.T, ctx context.Context) map[string]any {
	t.Helper()
	buf := captureDefaultLogger(t)

	handler := func(ctx context.Context, _ any) (any, error) {
		logger, _ := NewLogger(ctx, "Test Flow")
		logger.Info("hello")
		return nil, nil
	}
	_, err := GRPCLogAttributesUnaryInterceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: testFullMethod}, handler)
	require.NoError(t, err)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	return entry
}

func withPeer(ctx context.Context, addr net.Addr) context.Context {
	return peer.NewContext(ctx, &peer.Peer{Addr: addr})
}

func TestInterceptorLogsAttributesFromMetadata(t *testing.T) {
	md := metadata.MD{}
	md.Append(forwardedForMetaName, "203.0.113.7, 70.41.3.18")
	md.Append(forwardedForMetaName, "150.172.238.178")
	md.Append(userAgentMetaName, "grpc-go/1.86.0", "ignored")
	md.Append(clientIDMetaName, "skc-suggestion-engine")
	ctx := withPeer(metadata.NewIncomingContext(context.Background(), md),
		&net.TCPAddr{IP: net.ParseIP("10.0.0.1"), Port: 5000})

	entry := interceptAndLog(t, ctx)
	assert.Equal(t, "203.0.113.7, 70.41.3.18, 150.172.238.178", entry[clientIPKey])
	assert.Equal(t, "grpc-go/1.86.0", entry[userAgentKey])
	assert.Equal(t, "skc-suggestion-engine", entry[httpClientIDKey])
	assert.Equal(t, testFullMethod, entry[httpURLKey])
	assert.Equal(t, "10.0.0.1", entry[peerAddressKey], "peer stays the real connection despite x-forwarded-for")
}

func TestInterceptorFallsBackToPeerAddress(t *testing.T) {
	tests := []struct {
		name string
		addr net.Addr
		want string
	}{
		{"ipv4 port stripped", &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 1234}, "192.0.2.1"},
		{"ipv6 port and brackets stripped", &net.TCPAddr{IP: net.ParseIP("2001:db8::2"), Port: 443}, "2001:db8::2"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			md := metadata.Pairs(forwardedForMetaName, "  ") // blank forwarded-for is ignored
			ctx := withPeer(metadata.NewIncomingContext(context.Background(), md), tc.addr)
			entry := interceptAndLog(t, ctx)
			assert.Equal(t, tc.want, entry[clientIPKey])
			assert.Equal(t, tc.want, entry[peerAddressKey])
		})
	}
}

func TestInterceptorWithoutMetadataOrPeer(t *testing.T) {
	entry := interceptAndLog(t, context.Background())

	assert.Equal(t, "", entry[clientIPKey])
	require.Contains(t, entry, peerAddressKey)
	assert.Equal(t, "", entry[peerAddressKey])
	for _, key := range []string{userAgentKey, httpClientIDKey} {
		require.Contains(t, entry, key, "attribute should always be present, null when absent")
		assert.Nil(t, entry[key])
	}
	assert.Equal(t, testFullMethod, entry[httpURLKey])
}

type loggingHealthServer struct {
	health.UnimplementedHealthServiceServer
}

func (loggingHealthServer) APIStatus(ctx context.Context, _ *health.APIStatusRequest) (*health.APIStatusResponse, error) {
	logger, _ := NewLogger(ctx, "Status")
	logger.Info("status")
	return &health.APIStatusResponse{}, nil
}

// End to end over an in-memory connection: proves what grpc-go actually delivers to the server
// (user-agent survives, client-id from ContextWithMetadata arrives) and that the client ID is
// written exactly once.
func TestInterceptorEndToEnd(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(GRPCLogAttributesUnaryInterceptor))
	health.RegisterHealthServiceServer(srv, loggingHealthServer{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUserAgent("skc-test/1.0"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	buf := captureDefaultLogger(t)
	ctx := metadata.AppendToOutgoingContext(
		ContextWithMetadata(context.Background(), "skc-suggestion-engine", "Test Flow"),
		forwardedForMetaName, "203.0.113.7")
	_, err = health.NewHealthServiceClient(conn).APIStatus(ctx, &health.APIStatusRequest{})
	require.NoError(t, err)

	assert.Equal(t, 1, strings.Count(buf.String(), `"`+httpClientIDKey+`"`), buf.String())
	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	assert.Equal(t, "203.0.113.7", entry[clientIPKey])
	assert.Equal(t, "skc-suggestion-engine", entry[httpClientIDKey])
	assert.Equal(t, "/health.HealthService/APIStatus", entry[httpURLKey])
	ua, _ := entry[userAgentKey].(string)
	assert.True(t, strings.HasPrefix(ua, "skc-test/1.0"), "user agent was %q", ua)
}
