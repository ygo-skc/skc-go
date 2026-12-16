package util

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		xff        string
		remoteAddr string
		want       string
	}{
		{"forwarded for wins over remote", "203.0.113.7", "10.0.0.1:5000", "203.0.113.7"},
		{"forwarded for chain kept as-is", "203.0.113.7, 70.41.3.18, 150.172.238.178", "10.0.0.1:5000", "203.0.113.7, 70.41.3.18, 150.172.238.178"},
		{"forwarded for ipv6 brackets removed", "[2001:db8::1]", "10.0.0.1:5000", "2001:db8::1"},
		{"blank forwarded for falls back to remote", "   ", "10.0.0.1:5000", "10.0.0.1"},
		{"remote ipv4 port stripped", "", "192.0.2.1:1234", "192.0.2.1"},
		{"remote ipv6 port and brackets stripped", "", "[2001:db8::2]:443", "2001:db8::2"},
		{"remote without port used as-is", "", "192.0.2.9", "192.0.2.9"},
		{"remote bracketed ipv6 without port", "", "[2001:db8::3]", "2001:db8::3"},
		{"nothing available", "", "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			assert.Equal(t, tc.want, logEntryFor(t, req)[clientIPKey])
		})
	}
}

// Proxies may append a new X-Forwarded-For line instead of extending the existing one. HTTP treats
// repeated lines as one comma-separated list, so every line must be kept, in order.
func TestClientIPJoinsRepeatedForwardedForLines(t *testing.T) {
	raw := "GET / HTTP/1.1\r\nHost: example.com\r\nX-Forwarded-For: 203.0.113.7, 70.41.3.18\r\nX-Forwarded-For: 150.172.238.178\r\n\r\n"
	req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(raw)))
	require.NoError(t, err)

	assert.Equal(t, "203.0.113.7, 70.41.3.18, 150.172.238.178", logEntryFor(t, req)[clientIPKey])
}

// captureDefaultLogger points slog's default logger at a buffer for the duration of the test.
// It swaps process-wide state, so tests using it must not call t.Parallel().
func captureDefaultLogger(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// logEntryFor serves req through HTTPLogAttributesMiddleware, logs once from a handler-created
// logger, and returns the decoded JSON entry.
func logEntryFor(t *testing.T, req *http.Request) map[string]any {
	t.Helper()
	buf := captureDefaultLogger(t)

	handler := HTTPLogAttributesMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		logger, _ := InitRequest(r.Context(), "test-api", "Test Flow")
		logger.Info("hello")
	}))
	handler.ServeHTTP(httptest.NewRecorder(), req)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	return entry
}

func TestMiddlewareLogsClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 70.41.3.18")

	assert.Equal(t, "203.0.113.7, 70.41.3.18", logEntryFor(t, req)[clientIPKey])
}

// network.client.ip is what the request claims (X-Forwarded-For), network.peer.address is who
// actually connected - a forged header must not replace the connection's IP.
func TestMiddlewareLogsPeerAddress(t *testing.T) {
	tests := []struct {
		name, xff, remoteAddr, wantClient, wantPeer string
	}{
		{"forged forwarded for keeps real peer", "1.2.3.4", "203.0.113.7:5000", "1.2.3.4", "203.0.113.7"},
		{"no forwarded for - both are the connection", "", "203.0.113.7:5000", "203.0.113.7", "203.0.113.7"},
		{"ipv6 peer port and brackets stripped", "", "[2001:db8::2]:443", "2001:db8::2", "2001:db8::2"},
		{"nothing available", "", "", "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}

			entry := logEntryFor(t, req)
			assert.Equal(t, tc.wantClient, entry[clientIPKey])
			require.Contains(t, entry, peerAddressKey)
			assert.Equal(t, tc.wantPeer, entry[peerAddressKey])
		})
	}
}

func TestMiddlewareLogsEmptyClientIPWhenUnavailable(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = ""

	entry := logEntryFor(t, req)
	require.Contains(t, entry, clientIPKey)
	assert.Equal(t, "", entry[clientIPKey])
}

func TestMiddlewareLogsFirstHeaderValueOrNull(t *testing.T) {
	tests := []struct {
		name   string
		header string
		key    string
		values []string
		want   any // nil means JSON null
	}{
		{"user agent present", "User-Agent", userAgentKey, []string{"skc-site/1.0"}, "skc-site/1.0"},
		{"user agent first of many", "User-Agent", userAgentKey, []string{"first/1.0", "second/2.0"}, "first/1.0"},
		{"user agent present but empty", "User-Agent", userAgentKey, []string{""}, ""},
		{"user agent absent", "User-Agent", userAgentKey, nil, nil},
		{"client id present", "CLIENT_ID", httpClientIDKey, []string{"skc-site"}, "skc-site"},
		{"client id first of many", "CLIENT_ID", httpClientIDKey, []string{"skc-site", "other"}, "skc-site"},
		{"client id absent", "CLIENT_ID", httpClientIDKey, nil, nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Del("User-Agent") // httptest sets none, but be explicit about the absent case
			for _, v := range tc.values {
				req.Header.Add(tc.header, v)
			}

			entry := logEntryFor(t, req)
			require.Contains(t, entry, tc.key, "attribute should always be present, null when absent")
			assert.Equal(t, tc.want, entry[tc.key])
		})
	}
}

// The CLIENT_ID header is all caps with an underscore - make sure it survives Go's real wire parser.
func TestMiddlewareReadsClientIDFromWireRequest(t *testing.T) {
	raw := "GET / HTTP/1.1\r\nHost: example.com\r\nCLIENT_ID: skc-site\r\nUser-Agent: curl/8.0\r\n\r\n"
	req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(raw)))
	require.NoError(t, err)

	entry := logEntryFor(t, req)
	assert.Equal(t, "skc-site", entry[httpClientIDKey])
	assert.Equal(t, "curl/8.0", entry[userAgentKey])
}

func TestRequestURL(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   string
	}{
		{"path only", "/api/v1/suggestions/card/12345678", "/api/v1/suggestions/card/12345678"},
		{"path with query", "/api/v1/suggestions/card/search?q=dark+magician&limit=5", "/api/v1/suggestions/card/search?q=dark+magician&limit=5"},
		{"trailing question mark with blank query dropped", "/api/v1/suggestions/status?", "/api/v1/suggestions/status"},
		{"escaped path kept escaped", "/api/v1/suggestions/archetype/Dark%20Magician", "/api/v1/suggestions/archetype/Dark%20Magician"},
		{"absolute form drops scheme and host", "https://example.com/api/v1/suggestions/status?x=1", "/api/v1/suggestions/status?x=1"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, requestURL(httptest.NewRequest(http.MethodGet, tc.target, nil)))
		})
	}
}

func TestRequestURLWhitespaceQueryIsBlank(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/suggestions/status", nil)
	req.URL.RawQuery = "  "
	assert.Equal(t, "/api/v1/suggestions/status", requestURL(req))
}

// Routers that strip a base path (http.StripPrefix, mounted sub-routers) run after the middleware,
// so the logged URL must still carry the full /api/v1 path.
func TestMiddlewareLogsURLBeforeBasePathIsStripped(t *testing.T) {
	buf := captureDefaultLogger(t)

	var handlerPath string
	inner := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		handlerPath = r.URL.Path
		logger, _ := InitRequest(r.Context(), "test-api", "Test Flow")
		logger.Info("hello")
	})
	handler := HTTPLogAttributesMiddleware(http.StripPrefix("/api/v1", inner))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/suggestions/card/12345678?x=1", nil))

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	require.Equal(t, "/suggestions/card/12345678", handlerPath, "sanity: prefix was stripped for the handler")
	assert.Equal(t, "/api/v1/suggestions/card/12345678?x=1", entry[httpURLKey])
}

func TestNewLoggerWithoutMiddlewareOmitsHTTPAttributes(t *testing.T) {
	buf := captureDefaultLogger(t)

	logger, _ := NewLogger(context.Background(), "Test Flow")
	logger.Info("hello")

	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	assert.NotContains(t, entry, clientIPKey)
	assert.NotContains(t, entry, userAgentKey)
	assert.NotContains(t, entry, httpClientIDKey)
	assert.NotContains(t, entry, httpURLKey)
	assert.NotContains(t, entry, peerAddressKey)
}

func TestBlockCrawlerMiddlewareUserAgents(t *testing.T) {
	tests := []struct {
		name      string
		userAgent string
		blocked   bool
	}{
		{"facebook link preview", "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)", true},
		{"meta AI crawler", "meta-externalagent/1.1 (+https://developers.facebook.com/docs/sharing/webmasters/crawler)", true},
		{"meta AI fetcher", "meta-externalfetcher/1.1 (+https://developers.facebook.com/docs/sharing/webmasters/crawler)", true},
		{"facebook catalog", "facebookcatalog/1.0", true},
		{"browser", browserUA, false},
		{"facebook in-app browser", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148 [FBAN/FBIOS;FBAV/440.0]", false},
		{"no user agent", "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/suggestions/card-of-the-day", nil)
			req.Header.Set("User-Agent", tc.userAgent)
			assertCrawlerBlocked(t, req, tc.blocked)
		})
	}
}

func TestBlockCrawlerMiddlewareIPRanges(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		blocked    bool
	}{
		{"inside a /16", "101.32.5.5:443", "", true},
		{"first address of the /10", "43.128.0.0:443", "", true},
		{"last address of the /10", "43.191.255.255:443", "", true},
		{"just past the /10", "43.192.0.0:443", "", false},
		{"second half of the /15", "82.157.1.1:443", "", true},
		{"last address of the /20", "46.250.175.255:443", "", true},
		{"just past the /20", "46.250.176.0:443", "", false},
		{"ipv4-mapped ipv6 in range", "[::ffff:119.28.1.1]:443", "", true},
		{"low first-octet range", "1.92.10.10:443", "", true},
		{"just before a /16", "1.91.255.255:443", "", false},
		{"inside 113.44.0.0/16", "113.44.200.1:443", "", true},
		{"inside 116.204.0.0/16", "116.204.0.1:443", "", true},
		{"inside 121.37.0.0/16", "121.37.255.255:443", "", true},
		{"unlisted ipv4", "203.0.113.7:443", "", false},
		{"unlisted ipv6", "[2001:db8::1]:443", "", false},
		{"unparseable remote addr skips ip check", "not-an-addr", "", false},
		{"blocked range wins over clean forwarded for", "152.136.0.1:443", "203.0.113.7", true},
		{"forwarded for is never trusted", "203.0.113.7:443", "101.32.5.5", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/suggestions/card-of-the-day", nil)
			req.RemoteAddr = tc.remoteAddr
			req.Header.Set("User-Agent", browserUA)
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			assertCrawlerBlocked(t, req, tc.blocked)
		})
	}
}

// A non-canonical prefix (host bits set, e.g. 43.130.0.0/10) still matches its whole range, so a
// typo would go unnoticed - require every entry to be written in canonical form.
func TestBlockedIPRangesAreCanonical(t *testing.T) {
	for _, p := range blockedIPRanges {
		assert.Equal(t, p.Masked(), p, "blocked range %s has host bits set", p)
	}
}

const browserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15"

// assertCrawlerBlocked serves req through BlockCrawlerMiddleware and checks it was either rejected
// with an empty 403 or passed to the next handler.
func assertCrawlerBlocked(t *testing.T, req *http.Request, blocked bool) {
	t.Helper()
	nextCalled := false
	handler := BlockCrawlerMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { nextCalled = true }))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if blocked {
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Empty(t, rec.Body.String())
		assert.False(t, nextCalled, "next handler must not run for a blocked crawler")
	} else {
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.True(t, nextCalled, "next handler must run for an allowed request")
	}
}
