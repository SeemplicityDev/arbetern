// Package hostlist reads a list of hosts sessions may reach through the gateway and says where to dial for each.
package hostlist

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

const defaultPort = 443

var labelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// List is a set of hosts and ports that may be reached.
type List struct{ list []host }

type host struct {
	name     string
	wildcard bool
	port     int
	via      string
}

// Parse reads entries such as "app.example.com", "*.example.com" (its subdomains only) or "api.example.com:8443";
// an entry without a port allows 443. "api.example.com=api.example.com:8443" allows api.example.com:443 and dials
// the address after "=" for it, such as a private endpoint that listens on another port.
func Parse(entries []string) (List, error) {
	var l List
	for _, raw := range entries {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		e, via, routed := strings.Cut(e, "=")
		name, port, err := hostPort(e)
		if err != nil {
			return List{}, fmt.Errorf("%q: %w", raw, err)
		}
		wildcard := strings.HasPrefix(name, "*.")
		name = strings.TrimPrefix(name, "*.")
		if !hostName(name) {
			return List{}, fmt.Errorf("%q: use a host name such as app.example.com or *.example.com", raw)
		}
		if routed {
			viaHost, viaPort, err := hostPort(via)
			if err != nil || !hostName(viaHost) || wildcard {
				return List{}, fmt.Errorf("%q: after = name one host and port, such as api.example.com:8443, for a host without *", raw)
			}
			via = net.JoinHostPort(viaHost, strconv.Itoa(viaPort))
		}
		l.list = append(l.list, host{name: name, wildcard: wildcard, port: port, via: via})
	}
	return l, nil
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

// Empty reports whether no host is listed.
func (l List) Empty() bool { return len(l.list) == 0 }

// Route returns the address to dial for host and port, and false when the list does not cover them.
func (l List) Route(host string, port int) (string, bool) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, h := range l.list {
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

// Names returns the listed hosts as a client names them: a port only where it is not 443.
func (l List) Names() []string {
	out := make([]string, len(l.list))
	for i, h := range l.list {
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
