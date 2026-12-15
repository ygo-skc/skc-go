package util

import (
	"context"

	"google.golang.org/grpc/metadata"
)

const (
	clientIDMetaName = "client-id"
	flowMetaName     = "flow"
	traceMetaName    = "trace-id"
)

type traceKeyType struct{}

var traceCtxKey = traceKeyType{}

func traceFromContext(ctx context.Context) string {
	t := ctx.Value(traceCtxKey)
	if t == nil {
		return newTraceID()
	}
	return t.(string)
}

func ContextWithMetadata(ctx context.Context, clientID, flow string) context.Context {
	traceID := traceFromContext(ctx)

	md := metadata.New(map[string]string{
		clientIDMetaName: clientID,
		flowMetaName:     flow,
		traceMetaName:    traceID,
	})
	return context.WithValue(metadata.NewOutgoingContext(ctx, md), traceCtxKey, traceID)
}
