// Package preferences keeps what a person picked for their console, so the pick follows them to every browser.
package preferences

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/justmike1/arbetern/internal/store"
)

// Prefix is the state prefix holding one object per person.
const Prefix = "preferences/"

// ErrPerson is returned for a person id that cannot name a stored object.
var ErrPerson = errors.New("preferences: invalid person")

// InvalidError says which pick was refused and what it may be.
type InvalidError struct{ Field, Want string }

func (e *InvalidError) Error() string { return e.Field + ": " + e.Want }

var (
	personRe = regexp.MustCompile(`^[A-Z0-9]{2,24}$`)
	themeRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	modes    = []string{"light", "dark", "system"}
)

// Console is a person's pick of theme and mode; an empty field was never picked.
type Console struct {
	Theme string `json:"theme,omitempty"`
	Mode  string `json:"mode,omitempty"`
}

// Change sets the fields it names and leaves the others as they are.
type Change struct {
	Theme *string `json:"theme,omitempty"`
	Mode  *string `json:"mode,omitempty"`
}

func (c Change) check() error {
	if c.Theme != nil && !themeRe.MatchString(*c.Theme) {
		return &InvalidError{Field: "theme", Want: "a theme's name in lowercase letters, digits and hyphens, at most 32 characters"}
	}
	if c.Mode != nil && !slices.Contains(modes, *c.Mode) {
		return &InvalidError{Field: "mode", Want: "light, dark or system"}
	}
	return nil
}

// Store reads and writes preferences in the state bucket.
type Store struct{ b *store.Backend }

// New returns the preferences store over a state backend.
func New(b *store.Backend) *Store { return &Store{b: b} }

func key(person string) (string, error) {
	if !personRe.MatchString(person) {
		return "", ErrPerson
	}
	return Prefix + person + ".json", nil
}

// Console returns what a person picked; someone who never picked has the zero value.
func (s *Store) Console(ctx context.Context, person string) (Console, error) {
	k, err := key(person)
	if err != nil {
		return Console{}, err
	}
	doc, _, err := store.GetJSON[Console](ctx, s.b, k)
	if errors.Is(err, store.ErrNotFound) {
		return Console{}, nil
	}
	if err != nil {
		return Console{}, fmt.Errorf("preferences of %s: %w", person, err)
	}
	return *doc, nil
}

// SetConsole applies a change to a person's pick and returns the pick as stored.
func (s *Store) SetConsole(ctx context.Context, person string, change Change) (Console, error) {
	k, err := key(person)
	if err != nil {
		return Console{}, err
	}
	if err := change.check(); err != nil {
		return Console{}, err
	}
	doc, err := store.Merge(ctx, s.b, k, 0, func(doc *Console) {
		if change.Theme != nil {
			doc.Theme = *change.Theme
		}
		if change.Mode != nil {
			doc.Mode = *change.Mode
		}
	})
	if err != nil {
		return Console{}, fmt.Errorf("preferences of %s: %w", person, err)
	}
	return *doc, nil
}
