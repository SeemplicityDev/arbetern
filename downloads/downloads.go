// Package downloads holds what a session may fetch through the gateway: the hosts it reads from and the credentials arbetern adds for them.
package downloads

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/justmike1/arbetern/internal/hostlist"
)

// Integration is the access-policy id that governs a session's downloads; read access is enough, since a download changes nothing.
const Integration = "downloads"

const defaultPort = 443

// Hosts lists where a session may download from.
type Hosts = hostlist.List

// ParseHosts reads the download hosts in the form hostlist.Parse describes.
func ParseHosts(entries []string) (Hosts, error) {
	hs, err := hostlist.Parse(entries)
	if err != nil {
		return Hosts{}, fmt.Errorf("download host %w", err)
	}
	return hs, nil
}

// Target names a host and port the way credentials and the audit log key them: the port only where it is not 443.
func Target(host string, port int) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if port == defaultPort {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// Credential yields the Authorization header arbetern sends to one host in place of whatever the pod sent.
type Credential interface {
	Authorization(ctx context.Context) (string, error)
}

type fixed string

func (f fixed) Authorization(context.Context) (string, error) { return string(f), nil }

// ParseCredentials reads one "host=username:password" per line, sent to that host as HTTP Basic authentication.
// An error names the line by its number only, since a line holds a secret.
func ParseCredentials(raw string) (map[string]Credential, error) {
	out := map[string]Credential{}
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		target, login, ok := strings.Cut(line, "=")
		user, password, hasPassword := strings.Cut(login, ":")
		hs, err := hostlist.Parse([]string{target})
		if !ok || !hasPassword || user == "" || password == "" || err != nil || hs.Empty() || strings.Contains(target, "*") {
			return nil, fmt.Errorf("download credential on line %d: write host=username:password", i+1)
		}
		name := hs.Names()[0]
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("download credential on line %d: its host already has one", i+1)
		}
		out[name] = fixed("Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password)))
	}
	return out, nil
}
