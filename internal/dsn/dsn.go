// Package dsn reads comma-separated lists of connection URLs and names what each one points at.
package dsn

import (
	"fmt"
	"regexp"
	"strings"
)

var nextURL = regexp.MustCompile(`^[ \t\r\n,]*[A-Za-z][A-Za-z0-9+.-]*://`)

// Split cuts raw at each comma that starts another URL, so commas inside a URL stay in it, and requires one of schemes.
func Split(raw string, schemes ...string) ([]string, error) {
	var items []string
	start := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] == ',' && nextURL.MatchString(raw[i+1:]) {
			items = appendItem(items, raw[start:i])
			start = i + 1
		}
	}
	items = appendItem(items, raw[start:])
	for i, item := range items {
		if !hasScheme(item, schemes) {
			return nil, fmt.Errorf("connection %d does not start with %s", i+1, strings.Join(schemes, " or "))
		}
	}
	return items, nil
}

func appendItem(items []string, s string) []string {
	if s = strings.Trim(s, " \t\r\n,"); s != "" {
		items = append(items, s)
	}
	return items
}

func hasScheme(s string, schemes []string) bool {
	for _, scheme := range schemes {
		if len(s) >= len(scheme) && strings.EqualFold(s[:len(scheme)], scheme) {
			return true
		}
	}
	return false
}

// Target is what one connection points at: a host, with any non-default port, and an optional database.
type Target struct {
	Host     string
	Database string
}

// Names labels each target by its database, else its host, and by host/database where labels collide.
func Names(targets []Target) ([]string, error) {
	short := func(t Target) string {
		if t.Database != "" {
			return t.Database
		}
		return t.Host
	}
	shared := map[string]int{}
	for _, t := range targets {
		shared[short(t)]++
	}
	names := make([]string, len(targets))
	seen := map[string]int{}
	for i, t := range targets {
		name := short(t)
		if shared[name] > 1 && t.Database != "" {
			name = t.Host + "/" + t.Database
		}
		if j, dup := seen[name]; dup {
			return nil, fmt.Errorf("connections %d and %d point at the same database", j+1, i+1)
		}
		seen[name] = i
		names[i] = name
	}
	return names, nil
}

// Index finds the connection a tool call names; an empty name picks the only one.
func Index(names []string, name string) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		if len(names) == 1 {
			return 0, nil
		}
		return 0, fmt.Errorf("name the connection to use: one of %s", strings.Join(names, ", "))
	}
	for i, n := range names {
		if n == name {
			return i, nil
		}
	}
	for i, n := range names {
		if strings.EqualFold(n, name) {
			return i, nil
		}
	}
	return 0, fmt.Errorf("no connection is named %q; use one of %s", name, strings.Join(names, ", "))
}
