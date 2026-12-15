package util

import (
	"context"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
)

// grpc metadata keys are always lowercase, so they index metadata.MD directly
const (
	forwardedForMetaName = "x-forwarded-for"
	userAgentMetaName    = "user-agent"
)

// GRPCLogAttributesUnaryInterceptor is the gRPC analogue of HTTPLogAttributesMiddleware. It
// resolves request-derived log attributes once per call and stores them on the context, so
// loggers created downstream via NewLogger carry:
//
//   - network.client.ip: the x-forwarded-for metadata when present and not blank, used as-is
//     (repeated values joined with ", " in order); otherwise the peer's IP. IPv6 brackets are
//     removed, and the value is empty if neither source is available.
//   - http.useragent: the first user-agent metadata value, or null when absent.
//   - http.client_id: the first client-id metadata value (as sent by ContextWithMetadata), or
//     null when absent.
//   - http.url: the full method, e.g. /ygo.CardService/GetCardByID - the HTTP/2 path of the call.
//
// Install it with grpc.ChainUnaryInterceptor so it composes with any other interceptors.
func GRPCLogAttributesUnaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	md, _ := metadata.FromIncomingContext(ctx) // indexing a nil MD is safe and yields no values

	var remoteAddr string
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		remoteAddr = p.Addr.String()
	}

	attrs := &requestLogAttrs{
		clientIP:  slog.String(clientIPKey, resolveClientIP(md[forwardedForMetaName], remoteAddr)),
		userAgent: firstValueAttr(md[userAgentMetaName], userAgentKey),
		clientID:  firstValueAttr(md[clientIDMetaName], httpClientIDKey),
		url:       slog.String(httpURLKey, info.FullMethod),
	}
	return handler(context.WithValue(ctx, requestLogAttrsCtxKey, attrs), req)
}
