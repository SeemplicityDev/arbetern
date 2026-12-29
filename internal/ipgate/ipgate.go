// Package ipgate decides which peers' forwarded headers are believed, which address a request came from and which addresses get in.
package ipgate

import (
	"crypto/subtle"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/internal/logs"
)

// ParseCIDRs reads a comma-separated list of ranges and bare addresses, leaving out what is neither.
func ParseCIDRs(raw string) []*net.IPNet {
	if raw == "" {
		return nil
	}
	var nets []*net.IPNet
	for s := range strings.SplitSeq(raw, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		// Allow bare IPs like "1.2.3.4" by appending /32 or /128.
		if !strings.Contains(s, "/") {
			if strings.Contains(s, ":") {
				s += "/128"
			} else {
				s += "/32"
			}
		}
		_, cidr, err := net.ParseCIDR(s)
		if err != nil {
			logger.Warn("an invalid CIDR is ignored", cidrAttr(s), logs.ErrAttr(err))
			continue
		}
		nets = append(nets, cidr)
	}
	return nets
}

// trustedProxies are the peers whose X-Forwarded-For and identity headers are
// believed. Set once at startup from TRUSTED_PROXY_CIDRS; empty means no peer
// is trusted.
var trustedProxies []*net.IPNet

var proxySecret []byte

// ProxySecretHeader carries the secret that proves a request came through the auth proxy.
const ProxySecretHeader = "X-Arbetern-Proxy-Secret"

// SetTrustedProxies installs the trusted-proxy list. Call before serving.
func SetTrustedProxies(nets []*net.IPNet) { trustedProxies = nets }

// SetProxySecret installs the secret a trusted proxy sends in ProxySecretHeader. Call before serving.
func SetProxySecret(secret string) { proxySecret = []byte(secret) }

// BehindProxy reports whether a proxy is configured; without one X-Forwarded-For is whatever the caller wrote.
func BehindProxy() bool { return len(trustedProxies) > 0 || len(proxySecret) > 0 }

func ipInAny(ip net.IP, nets []*net.IPNet) bool {
	if ip == nil {
		return false
	}
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// DirectPeer is the address the connection actually came from.
func DirectPeer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// FromTrustedProxy reports whether the immediate peer is an allowed proxy that,
// when TRUSTED_PROXY_SECRET is set, sent it exactly once. With no list
// configured nothing is trusted.
func FromTrustedProxy(r *http.Request) bool {
	if len(trustedProxies) == 0 || !ipInAny(net.ParseIP(DirectPeer(r)), trustedProxies) {
		return false
	}
	if len(proxySecret) == 0 {
		return true
	}
	vals := r.Header.Values(ProxySecretHeader)
	return len(vals) == 1 && subtle.ConstantTimeCompare([]byte(vals[0]), proxySecret) == 1
}

// ClientIP returns the address to make access decisions on.
//
// With TRUSTED_PROXY_CIDRS configured, X-Forwarded-For is read only from a
// trusted proxy and walked from the right, skipping trusted hops — a
// client-supplied prefix cannot reach the front of that walk, so the header
// cannot be spoofed past the gate.
//
// With neither TRUSTED_PROXY_CIDRS nor TRUSTED_PROXY_SECRET set the leftmost
// hop is used, which is spoofable. That is the reason TRUSTED_PROXY_CIDRS
// exists, but a load balancer in front is the normal deployment: refusing the
// header here would resolve every real client to the balancer's own address
// and deny everyone the UI_ALLOWED_CIDRS gate is meant to admit. Startup warns
// when the gate is on and no proxy is trusted.
func ClientIP(r *http.Request) string {
	peer := DirectPeer(r)
	if !BehindProxy() {
		xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
		if xff == "" {
			return peer
		}
		if before, _, ok := strings.Cut(xff, ","); ok {
			return strings.TrimSpace(before)
		}
		return xff
	}
	if !FromTrustedProxy(r) {
		return peer
	}
	hops := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for _, hop := range slices.Backward(hops) {
		h := strings.TrimSpace(hop)
		if h == "" {
			continue
		}
		ip := net.ParseIP(h)
		if ip == nil {
			break
		}
		if ipInAny(ip, trustedProxies) {
			continue
		}
		return h
	}
	return peer
}

// Gate is a middleware that denies every request by default and
// only lets through:
//   - exempt URL paths (exact match or prefix match when the exempt entry ends
//     in "/"), e.g. "/healthz",
//   - requests whose client IP falls inside one of the allowed CIDRs.
//
// When cidrs is empty the middleware is a no-op — operators who have not
// configured UI_ALLOWED_CIDRS keep the previous open-by-default behaviour.
// It is applied once at the top of the handler chain so dashboards, workflows,
// UI, and API are all covered with a single rule.
func Gate(cidrs []*net.IPNet, exempt []string, next http.Handler) http.Handler {
	if len(cidrs) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isExemptPath(r.URL.Path, exempt) {
			next.ServeHTTP(w, r)
			return
		}
		ip := net.ParseIP(ClientIP(r))
		if ip != nil {
			for _, cidr := range cidrs {
				if cidr.Contains(ip) {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		if len(proxySecret) > 0 && ipInAny(net.ParseIP(DirectPeer(r)), trustedProxies) && !FromTrustedProxy(r) {
			logger.Warn("access denied: the peer is in TRUSTED_PROXY_CIDRS but sent no valid proxy secret", clientAttr(ClientIP(r)), logs.PathAttr(r.URL.Path), logs.HeaderAttr(ProxySecretHeader))
		} else {
			logger.Warn("access denied", clientAttr(ClientIP(r)), logs.PathAttr(r.URL.Path))
		}
		http.Error(w, "Forbidden", http.StatusForbidden)
	})
}

// isExemptPath reports whether path matches any exemption rule. An exempt
// entry ending in "/" matches as a prefix; otherwise an exact match is
// required. Keeping this strict avoids accidental exposure of endpoints that
// merely share a common prefix with an exempted route.
func isExemptPath(path string, exempt []string) bool {
	for _, e := range exempt {
		if e == "" {
			continue
		}
		if strings.HasSuffix(e, "/") {
			if strings.HasPrefix(path, e) {
				return true
			}
			continue
		}
		if path == e {
			return true
		}
	}
	return false
}
