package util

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

const (
	clientIPKey     = "network.client.ip"
	userAgentKey    = "http.useragent"
	httpClientIDKey = "http.client_id"
	httpURLKey      = "http.url"
	peerAddressKey  = "network.peer.address"
)

// requestLogAttrs holds the request-derived log attributes resolved once per request by
// HTTPLogAttributesMiddleware or GRPCLogAttributesUnaryInterceptor.
type requestLogAttrs struct {
	clientIP, peerAddress, userAgent, clientID, url slog.Attr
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

	// User-Agent substrings of crawlers rejected by BlockCrawlerMiddleware. Matched case-sensitively -
	// these tokens are published by their operators and are stable.
	blockedUserAgents = []string{
		"facebookexternalhit",  // Meta link-preview crawler
		"facebookcatalog",      // Meta catalog crawler
		"meta-externalagent",   // Meta AI training crawler
		"meta-externalfetcher", // Meta AI user-initiated fetcher
	}

	// Source ranges of aggressive crawlers rejected by BlockCrawlerMiddleware, matched against the
	// connection IP. Parsed once here so a typo panics at startup instead of silently never matching.
	blockedIPRanges = []netip.Prefix{
		netip.MustParsePrefix("1.92.0.0/16"),
		netip.MustParsePrefix("43.128.0.0/10"),
		netip.MustParsePrefix("46.250.160.0/20"),
		netip.MustParsePrefix("49.232.0.0/16"),
		netip.MustParsePrefix("62.234.0.0/16"),
		netip.MustParsePrefix("81.70.0.0/16"),
		netip.MustParsePrefix("82.156.0.0/15"),
		netip.MustParsePrefix("101.32.0.0/16"),
		netip.MustParsePrefix("101.33.0.0/16"),
		netip.MustParsePrefix("113.44.0.0/16"),
		netip.MustParsePrefix("116.204.0.0/16"),
		netip.MustParsePrefix("119.28.0.0/16"),
		netip.MustParsePrefix("121.37.0.0/16"),
		netip.MustParsePrefix("129.226.0.0/16"),
		netip.MustParsePrefix("152.136.0.0/16"),
	}
)

// BlockCrawlerMiddleware rejects crawlers with 403 and no body when either:
//
//   - the connection IP is in a blocklisted range. Only the connection IP is checked, never
//     X-Forwarded-For - the header is client-controlled, so a crawler could set it to slip past.
//   - the User-Agent contains a blocklisted crawler token (Meta's facebookexternalhit,
//     facebookcatalog, meta-externalagent, meta-externalfetcher). Browsers - including Facebook's
//     in-app browser - pass through.
//
// Install it first on the root router, ahead of HTTPLogAttributesMiddleware, so rejected crawlers
// cost no further work.
func BlockCrawlerMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isBlockedCrawler(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isBlockedCrawler reports whether the connection IP is in a blocked range or the User-Agent
// contains a blocked crawler token. An unparseable RemoteAddr skips the IP check.
func isBlockedCrawler(r *http.Request) bool {
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		ip := ap.Addr().Unmap() // IPv4-mapped IPv6 (::ffff:a.b.c.d) must match the IPv4 ranges
		for _, p := range blockedIPRanges {
			if p.Contains(ip) {
				return true
			}
		}
	}

	ua := r.UserAgent()
	return slices.ContainsFunc(blockedUserAgents, func(blocked string) bool { return strings.Contains(ua, blocked) })
}

// HTTPLogAttributesMiddleware resolves request-derived log attributes once per request and stores
// them on the request context. Loggers created downstream via NewLogger or InitRequest carry:
//
//   - network.client.ip: the X-Forwarded-For header when present and not blank, used as-is so a
//     multi-proxy chain is kept as the full comma-separated list (repeated header lines are joined
//     with ", " in order); otherwise the connection's remote IP. IPv6 brackets are removed, and
//     the value is empty if neither source is available.
//   - network.peer.address: the connection's remote IP, regardless of X-Forwarded-For - the
//     caller, or a proxy in front of it. Unlike the header it can't be forged. Empty if unavailable.
//   - http.useragent: the first User-Agent header value, or null when absent.
//   - http.client_id: the first CLIENT_ID header value, or null when absent.
//   - http.url: the escaped request path plus "?" and the raw query when the query is not blank;
//     no scheme or host.
//
// Install it at the root router, ahead of anything that strips a base path, so http.url keeps
// the full path (e.g. /api/v1/...).
func HTTPLogAttributesMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connIP := connectionIP(r.RemoteAddr)
		attrs := &requestLogAttrs{
			clientIP:    slog.String(clientIPKey, resolveClientIP(r.Header[forwardedForHeader], connIP)),
			peerAddress: slog.String(peerAddressKey, connIP),
			userAgent:   firstValueAttr(r.Header[userAgentHeader], userAgentKey),
			clientID:    firstValueAttr(r.Header[clientIDHeader], httpClientIDKey),
			url:         slog.String(httpURLKey, requestURL(r)),
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestLogAttrsCtxKey, attrs)))
	})
}

// resolveClientIP returns X-Forwarded-For if present (not blank), else the connection's IP.
// Shared by the HTTP middleware and the gRPC interceptor.
func resolveClientIP(forwardedFor []string, connIP string) string {
	// repeated header lines are one comma-separated list per RFC 9110; Join doesn't allocate for one line
	if xff := strings.Join(forwardedFor, ", "); strings.TrimSpace(xff) != "" {
		return ipv6BracketStripper.Replace(xff)
	}
	return connIP
}

// connectionIP returns the remote address without its port or IPv6 brackets.
func connectionIP(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host // SplitHostPort already drops the brackets
	}
	return ipv6BracketStripper.Replace(remoteAddr)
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
