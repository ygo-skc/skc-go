package util

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
)

func TestNewLoggerReadsFlowAndTraceFromMetadata(t *testing.T) {
	tests := []struct {
		name       string
		md         metadata.MD
		wantOrigin any // nil means the key is omitted
		wantTrace  string
	}{
		{"both present", metadata.Pairs(flowMetaName, "Card Suggestions", traceMetaName, "trace-123"), "Card Suggestions", "trace-123"},
		{"blank values ignored", metadata.Pairs(flowMetaName, "", traceMetaName, ""), nil, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureDefaultLogger(t)

			logger, _ := NewLogger(metadata.NewIncomingContext(context.Background(), tc.md), "Test Flow")
			logger.Info("hello")

			var entry map[string]any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
			assert.Equal(t, tc.wantOrigin, entry[originatingFlowKey])
			if tc.wantTrace != "" {
				assert.Equal(t, tc.wantTrace, entry[traceIDKey])
			} else {
				assert.NotEmpty(t, entry[traceIDKey], "a generated trace id is used when metadata is blank")
			}
		})
	}
}

// http.client_id is opt-in like the other request attributes: it comes only from
// HTTPLogAttributesMiddleware or GRPCLogAttributesUnaryInterceptor, never from NewLogger reading
// client-id metadata itself - and the legacy client_id key is gone.
func TestNewLoggerIgnoresClientIDMetadataWithoutInterceptor(t *testing.T) {
	buf := captureDefaultLogger(t)
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(clientIDMetaName, "skc-suggestion-engine"))

	logger, _ := NewLogger(ctx, "Test Flow")
	logger.Info("hello")

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	assert.NotContains(t, entry, httpClientIDKey)
	assert.NotContains(t, entry, "client_id")
}

// span_id follows the OpenTelemetry format: 16 lowercase hex chars (8 bytes), new per logger.
func TestNewLoggerSpanIDIsOTelFormat(t *testing.T) {
	buf := captureDefaultLogger(t)
	otelSpanID := regexp.MustCompile(`^[0-9a-f]{16}$`)

	for range 2 {
		logger, _ := NewLogger(context.Background(), "Test Flow")
		logger.Info("hello")
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 2)
	ids := make([]string, 0, len(lines))
	for _, line := range lines {
		var entry map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		id, _ := entry[spanIDKey].(string)
		assert.Regexp(t, otelSpanID, id)
		ids = append(ids, id)
	}
	assert.NotEqual(t, ids[0], ids[1], "each logger gets its own span")
}

// trace_id follows the OpenTelemetry format: 32 lowercase hex chars (16 bytes). The ID generated
// for a new flow must be the same one logged locally and sent downstream as trace-id metadata,
// so logs from both services line up.
func TestInitRequestTraceIDIsOTelFormatAndPropagated(t *testing.T) {
	buf := captureDefaultLogger(t)
	otelTraceID := regexp.MustCompile(`^[0-9a-f]{32}$`)

	logger, ctx := InitRequest(context.Background(), "test-api", "Test Flow")
	logger.Info("hello")

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	logged, _ := entry[traceIDKey].(string)
	assert.Regexp(t, otelTraceID, logged)

	md, ok := metadata.FromOutgoingContext(ctx)
	require.True(t, ok)
	assert.Equal(t, []string{logged}, md.Get(traceMetaName), "downstream must receive the logged trace id")
}
