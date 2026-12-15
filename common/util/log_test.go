package util

import (
	"context"
	"encoding/json"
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
