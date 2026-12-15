package access

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const rolePrefix = "role:"

// NormalizeAudience checks an audience of policy subjects and role:<role> entries, lower-cases its addresses and sorts it.
func NormalizeAudience(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		kind, value, _ := strings.Cut(v, ":")
		switch kind + ":" {
		case rolePrefix:
			if !slices.Contains(roleNames, value) {
				return nil, fmt.Errorf("%q names no role (use one of %s)", v, strings.Join(roleNames, ", "))
			}
		case emailPrefix, domainPrefix:
			v = kind + ":" + asciiLower(value)
			fallthrough
		default:
			if !validSubject(v) {
				return nil, fmt.Errorf("%q is not a subject (use *, group:<id>, user:<id>, email:<address>, domain:<domain> or role:<role>)", v)
			}
		}
		out = append(out, v)
	}
	return normalize(out), nil
}

// InAudience reports whether p is in the audience: a person through the subjects it matches, a person or an API key through the roles it holds.
func (e *Engine) InAudience(ctx context.Context, p Principal, audience []string) bool {
	if e == nil || p.IsZero() {
		return false
	}
	var roles, subjects []string
	for _, a := range audience {
		if role, ok := strings.CutPrefix(a, rolePrefix); ok {
			roles = append(roles, role)
		} else {
			subjects = append(subjects, a)
		}
	}
	if p.Kind == Person && len(subjects) > 0 {
		if cur, err := e.current(ctx, p); err == nil && e.matches(ctx, cur, subjects) {
			return true
		}
	}
	return slices.ContainsFunc(roles, func(role string) bool { return e.HasRole(ctx, p, role) })
}
