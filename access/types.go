// Package access decides what a person, a service principal or an API key may do through arbetern.
package access

import (
	"slices"
	"sort"
	"strings"
)

// Kind tells a person from a service principal and from an API key.
type Kind string

const (
	Person  Kind = "person"
	Service Kind = "service"
	Key     Kind = "key"
)

// ServicePrefix starts the id of every service principal.
const ServicePrefix = "svc:"

// KeyPrefix starts the id of every API key principal.
const KeyPrefix = "key:"

func unattendedID(id string) bool {
	return strings.HasPrefix(id, ServicePrefix) || strings.HasPrefix(id, KeyPrefix)
}

// Principal is who a request acts for.
type Principal struct {
	Kind     Kind     `json:"kind"`
	ID       string   `json:"id"`
	Email    string   `json:"email,omitempty"`
	Name     string   `json:"name,omitempty"`
	Groups   []string `json:"groups,omitempty"`
	External bool     `json:"external,omitempty"`
}

// IsZero reports whether the principal names nobody.
func (p Principal) IsZero() bool { return p.ID == "" }

// Subjects lists the policy subjects a person matches, as far as the principal says.
func (p Principal) Subjects() []string {
	if p.Kind != Person {
		return nil
	}
	out := []string{userPrefix + p.ID}
	if p.Email != "" {
		email := strings.ToLower(p.Email)
		out = append(out, emailPrefix+email)
		if _, domain, ok := strings.Cut(email, "@"); ok {
			out = append(out, domainPrefix+domain)
		}
	}
	for _, g := range p.Groups {
		out = append(out, groupPrefix+g)
	}
	if !p.External {
		out = append(out, SubjectAll)
	}
	return out
}

// Action is the kind of access a call needs.
type Action string

const (
	Read  Action = "read"
	Write Action = "write"
)

// Resource keys a Request may carry.
const (
	ResourceChannel = "channel"
	ResourceRepo    = "repo"
)

// Request is one access question: may the principal do this on that integration.
type Request struct {
	Integration string
	Action      Action
	Tool        string
	Resource    map[string]string
}

// Decision answers a Request; Reason is written for the person who asked.
type Decision struct {
	Allow   bool
	Confirm bool
	Reason  string
}

// Grant is a set of integration permissions: what a principal holds, what a session has used, or a session's ceiling.
type Grant struct {
	Read  []string `json:"read,omitempty"`
	Write []string `json:"write,omitempty"`
}

// NewGrant returns a grant with both lists sorted and free of duplicates; write access includes read.
func NewGrant(read, write []string) Grant {
	return Grant{Read: normalize(append(slices.Clone(read), write...)), Write: normalize(write)}
}

func normalize(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	sort.Strings(out)
	return slices.Compact(out)
}

// Empty reports whether the grant allows nothing.
func (g Grant) Empty() bool { return len(g.Read) == 0 && len(g.Write) == 0 }

// Allows reports whether the grant covers the action on the integration.
func (g Grant) Allows(integration string, a Action) bool {
	if a == Write {
		return slices.Contains(g.Write, integration)
	}
	return slices.Contains(g.Read, integration) || slices.Contains(g.Write, integration)
}

// Covers reports whether the grant allows everything o allows.
func (g Grant) Covers(o Grant) bool {
	for _, v := range o.Write {
		if !g.Allows(v, Write) {
			return false
		}
	}
	for _, v := range o.Read {
		if !g.Allows(v, Read) {
			return false
		}
	}
	return true
}

// Lacks returns what o allows and the grant does not; a missing write is not listed as a missing read as well.
func (g Grant) Lacks(o Grant) Grant {
	var out Grant
	for _, v := range o.Write {
		if !g.Allows(v, Write) {
			out.Write = append(out.Write, v)
		}
	}
	for _, v := range o.Read {
		if !g.Allows(v, Read) && !slices.Contains(out.Write, v) {
			out.Read = append(out.Read, v)
		}
	}
	return out
}

// Plus returns everything either grant allows.
func (g Grant) Plus(o Grant) Grant {
	return NewGrant(slices.Concat(g.Read, o.Read), slices.Concat(g.Write, o.Write))
}

// With returns the grant extended by one permission.
func (g Grant) With(integration string, a Action) Grant {
	if a == Write {
		return NewGrant(g.Read, append(slices.Clone(g.Write), integration))
	}
	return NewGrant(append(slices.Clone(g.Read), integration), g.Write)
}

// ReadOnly returns the grant without its write permissions.
func (g Grant) ReadOnly() Grant { return NewGrant(append(slices.Clone(g.Read), g.Write...), nil) }
