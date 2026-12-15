package util

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
)

const (
	clientIPKey     = "network.client.ip"
	userAgentKey    = "http.useragent"
	httpClientIDKey = "http.client_id"
	httpURLKey      = "http.url"
)

// requestLogAttrs holds the request-derived log attributes resolved once per request by
// HTTPLogAttributesMiddleware or GRPCLogAttributesUnaryInterceptor.
type requestLogAttrs struct {
	clientIP, userAgent, clientID, url slog.Attr
}

type requestLogAttrsKeyType struct{}

var (
	requestLogAttrsCtxKey = requestLogAttrsKeyType{}

	// canonicalized once - Header.Get would re-canonicalize (and allocate for) "CLIENT_ID" per call
	forwardedForHeader = http.CanonicalHeaderKey("X-Forwarded-For")
	userAgentHeader    = http.CanonicalHeaderKey("User-Agent")
	clientIDHeader     = http.CanonicalHeaderKey("CLIENT_ID")

	// single-byte replacer: no allocation when the input has no brackets
	ipv6BracketStripper = strings.NewReplacer("[", "", "]", "")
)

// HTTPLogAttributesMiddleware resolves request-derived log attributes once per request and stores
// them on the request context. Loggers created downstream via NewLogger or InitRequest carry:
//
//   - network.client.ip: the X-Forwarded-For header when present and not blank, used as-is so a
//     multi-proxy chain is kept as the full comma-separated list (repeated header lines are joined
//     with ", " in order); otherwise the connection's remote IP. IPv6 brackets are removed, and
//     the value is empty if neither source is available.
//   - http.useragent: the first User-Agent header value, or null when absent.
//   - http.client_id: the first CLIENT_ID header value, or null when absent.
//   - http.url: the escaped request path plus "?" and the raw query when the query is not blank;
//     no scheme or host.
//
// Install it at the root router, ahead of anything that strips a base path, so http.url keeps
// the full path (e.g. /api/v1/...).
func HTTPLogAttributesMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attrs := &requestLogAttrs{
			clientIP:  slog.String(clientIPKey, clientIP(r)),
			userAgent: firstValueAttr(r.Header[userAgentHeader], userAgentKey),
			clientID:  firstValueAttr(r.Header[clientIDHeader], httpClientIDKey),
			url:       slog.String(httpURLKey, requestURL(r)),
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestLogAttrsCtxKey, attrs)))
	})
}

func clientIP(r *http.Request) string {
	return resolveClientIP(r.Header[forwardedForHeader], r.RemoteAddr)
}

// resolveClientIP joins the forwarded-for values when not blank, else uses remoteAddr without its
// port; IPv6 brackets are removed. Shared by the HTTP middleware and the gRPC interceptor.
func resolveClientIP(forwardedFor []string, remoteAddr string) string {
	// repeated header lines are one comma-separated list per RFC 9110; Join doesn't allocate for one line
	ip := strings.Join(forwardedFor, ", ")
	if strings.TrimSpace(ip) == "" {
		ip = remoteAddr
		if host, _, err := net.SplitHostPort(ip); err == nil {
			ip = host
		}
	}
	return ipv6BracketStripper.Replace(ip)
}

// firstValueAttr returns the first value as a slog.String, else a nil slog.Any (logged as null).
func firstValueAttr(v []string, key string) slog.Attr {
	if len(v) > 0 {
		return slog.String(key, v[0])
	}
	return slog.Any(key, nil)
}

// requestURL returns the escaped request path plus "?" and the raw query when the query is not
// blank. Scheme and host are never included, even for absolute-form request targets.
func requestURL(r *http.Request) string {
	path := r.URL.EscapedPath() // returns the path as-is (no allocation) when nothing needs escaping
	if strings.TrimSpace(r.URL.RawQuery) == "" {
		return path
	}
	return path + "?" + r.URL.RawQuery
}
