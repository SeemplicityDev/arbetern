// Package sensitive says which integrations' results arbetern keeps in memory only and never stores.
package sensitive

import (
	"slices"
	"strings"
)

// Classifier reports whether an integration's results must never be stored.
type Classifier interface {
	Sensitive(integration string) bool
}

// Set is a fixed list of integration ids, such as SENSITIVE_INTEGRATIONS.
type Set struct{ ids map[string]bool }

// NewSet returns the set of the non-empty ids, trimmed and lowercased.
func NewSet(ids []string) Set {
	s := Set{ids: map[string]bool{}}
	for _, id := range ids {
		if id = strings.ToLower(strings.TrimSpace(id)); id != "" {
			s.ids[id] = true
		}
	}
	return s
}

// Sensitive reports whether integration is in the set.
func (s Set) Sensitive(integration string) bool { return s.ids[strings.ToLower(integration)] }

// IDs lists the set in order.
func (s Set) IDs() []string {
	out := make([]string, 0, len(s.ids))
	for id := range s.ids {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// Union is sensitive wherever any of its classifiers is; nil members are skipped.
type Union []Classifier

// Sensitive reports whether any member marks integration sensitive.
func (u Union) Sensitive(integration string) bool {
	for _, c := range u {
		if c != nil && c.Sensitive(integration) {
			return true
		}
	}
	return false
}

// Inherit is sensitive for an integration, or for one whose family Family names, that Classifier marks.
type Inherit struct {
	Classifier
	Family func(integration string) string
}

// Sensitive reports whether integration or its family is sensitive.
func (i Inherit) Sensitive(integration string) bool {
	if i.Classifier.Sensitive(integration) {
		return true
	}
	family := i.Family(integration)
	return family != integration && i.Classifier.Sensitive(family)
}
