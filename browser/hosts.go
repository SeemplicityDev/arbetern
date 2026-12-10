// Package browser holds what a session's browser may do: the hosts it reaches through the gateway and how it is signed in.
package browser

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// Integration is the access-policy id that governs a session's browser; using it takes write access, since a browser can change data.
const Integration = "browser"

const defaultPort = 443

var labelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// Hosts lists where a session's browser may connect.
type Hosts struct{ list []host }

type host struct {
	name     string
	wildcard bool
	port     int
	via      string
	entry    string
}

// ParseHosts reads entries such as "app.example.com", "*.example.com" (its subdomains only) or "api.example.com:8443";
// an entry without a port allows 443. "api.example.com=api.example.com:8443" allows api.example.com:443 and dials
// the address after "=" for it, such as a private endpoint that listens on another port.
func ParseHosts(entries []string) (Hosts, error) {
	var hs Hosts
	for _, raw := range entries {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		e, via, routed := strings.Cut(e, "=")
		name, port, err := hostPort(e)
		if err != nil {
			return Hosts{}, fmt.Errorf("browser host %q: %w", raw, err)
		}
		wildcard := strings.HasPrefix(name, "*.")
		name = strings.TrimPrefix(name, "*.")
		if !hostName(name) {
			return Hosts{}, fmt.Errorf("browser host %q: use a host name such as app.example.com or *.example.com", raw)
		}
		if routed {
			viaHost, viaPort, err := hostPort(via)
			if err != nil || !hostName(viaHost) || wildcard {
				return Hosts{}, fmt.Errorf("browser host %q: after = name one host and port, such as api.example.com:8443, for a host without *", raw)
			}
			via = net.JoinHostPort(viaHost, strconv.Itoa(viaPort))
		}
		hs.list = append(hs.list, host{name: name, wildcard: wildcard, port: port, via: via, entry: strings.TrimSpace(raw)})
	}
	return hs, nil
}

func hostPort(s string) (string, int, error) {
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return s, defaultPort, nil
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return "", 0, fmt.Errorf("the port must be a number from 1 to 65535")
	}
	return h, n, nil
}

func hostName(name string) bool {
	if net.ParseIP(name) != nil || !strings.Contains(name, ".") || len(name) > 253 {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !labelRe.MatchString(label) {
			return false
		}
	}
	return true
}

// Empty reports whether no host is allowed, which turns the browser off.
func (hs Hosts) Empty() bool { return len(hs.list) == 0 }

// Route returns the address to dial for host and port, and false when the browser may not reach it.
func (hs Hosts) Route(host string, port int) (string, bool) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, h := range hs.list {
		if h.port != port {
			continue
		}
		if host == h.name && !h.wildcard || h.wildcard && strings.HasSuffix(host, "."+h.name) {
			if h.via != "" {
				return h.via, true
			}
			return net.JoinHostPort(host, strconv.Itoa(port)), true
		}
	}
	return "", false
}

// Names returns the hosts the browser may reach, as a page sees them: a port only where it is not 443.
func (hs Hosts) Names() []string {
	out := make([]string, len(hs.list))
	for i, h := range hs.list {
		name := h.name
		if h.wildcard {
			name = "*." + name
		}
		if h.port != defaultPort {
			name = net.JoinHostPort(name, strconv.Itoa(h.port))
		}
		out[i] = name
	}
	return out
}
