package util

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
)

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
