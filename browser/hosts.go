// Package browser holds what a session's browser may do: the hosts it reaches through the gateway and how it is signed in.
package browser

import (
	"fmt"

	"github.com/justmike1/arbetern/internal/hostlist"
)

// Integration is the access-policy id that governs a session's browser; using it takes write access, since a browser can change data.
const Integration = "browser"

// Hosts lists where a session's browser may connect.
type Hosts = hostlist.List

// ParseHosts reads the browser's hosts in the form hostlist.Parse describes.
func ParseHosts(entries []string) (Hosts, error) {
	hs, err := hostlist.Parse(entries)
	if err != nil {
		return Hosts{}, fmt.Errorf("browser host %w", err)
	}
	return hs, nil
}
