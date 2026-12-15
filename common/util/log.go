package util

import (
	"context"
	"log/slog"
	"os"

	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"
)

func init() {
	slogOpts := &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, slogOpts)))
}

type loggerKeyType struct{}

var loggerKey = loggerKeyType{}

const (
	traceIDKey         = "trace_id"
	spanIDKey          = "span_id"
	flowKey            = "app.flow"
	originatingFlowKey = "app.origin"
)

func RetrieveLogger(ctx context.Context) *slog.Logger {
	l := ctx.Value(loggerKey)
	if l == nil {
		slog.Warn("Using default slog as context does not have logger info")
		return slog.Default()
	}
	return l.(*slog.Logger)
}

func NewLogger(ctx context.Context, flow string, customAttributes ...slog.Attr) (*slog.Logger, context.Context) {
	traceID := traceFromContext(ctx)
	var originatingFlow string

	// per-key reads avoid FromIncomingContext's copy of the whole metadata map on every call
	if v := metadata.ValueFromIncomingContext(ctx, flowMetaName); len(v) > 0 && v[0] != "" {
		originatingFlow = v[0]
	}
	if v := metadata.ValueFromIncomingContext(ctx, traceMetaName); len(v) > 0 && v[0] != "" {
		traceID = v[0] // override trace if present
	}

	// 9 is the max defaults size: 3 below + origin + 5 request attributes
	defaults := make([]any, 0, 9+len(customAttributes))
	defaults = append(defaults,
		slog.String(traceIDKey, traceID),
		slog.String(spanIDKey, uuid.New().String()),
		slog.String(flowKey, flow),
	)
	if originatingFlow != "" {
		defaults = append(defaults, slog.String(originatingFlowKey, originatingFlow))
	}
	// values set by HTTPLogAttributesMiddleware or GRPCLogAttributesUnaryInterceptor - omitted if neither ran
	if a, ok := ctx.Value(requestLogAttrsCtxKey).(*requestLogAttrs); ok {
		defaults = append(defaults, a.clientIP, a.peerAddress, a.userAgent, a.clientID, a.url)
	}
	for _, customAttribute := range customAttributes {
		defaults = append(defaults, customAttribute)
	}

	l := slog.With(defaults...)
	return l, context.WithValue(ctx, loggerKey, l)
}

func AddLoggerAttribute(ctx context.Context, customAttributes ...slog.Attr) (*slog.Logger, context.Context) {
	newAttributes := make([]any, len(customAttributes))
	for i, customAttribute := range customAttributes {
		newAttributes[i] = customAttribute
	}

	l := RetrieveLogger(ctx).With(newAttributes...)
	return l, context.WithValue(ctx, loggerKey, l)
}
