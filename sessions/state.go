package sessions

import (
	"context"
	"errors"
	"regexp"

	"github.com/justmike1/arbetern/internal/store"
)

var stateNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,80}$`)

type sessionState struct {
	c  *Controller
	id string
}

// State returns the store of values the tool calls of one session share.
func (c *Controller) State(id string) StateStore { return sessionState{c: c, id: id} }

func (s sessionState) Get(ctx context.Context, key string) ([]byte, bool) {
	if !stateNameRe.MatchString(key) || !ValidID(s.id) {
		return nil, false
	}
	body, _, err := s.c.b.Get(ctx, stateKey(s.id, key))
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.c.logf("state %s of %s: %v", key, s.id, err)
		}
		return nil, false
	}
	return body, true
}

func (s sessionState) Put(ctx context.Context, key string, value []byte) {
	if !stateNameRe.MatchString(key) || !ValidID(s.id) {
		s.c.logf("state of %s: refused name %q", s.id, key)
		return
	}
	if _, err := s.c.b.Put(ctx, stateKey(s.id, key), value, "application/octet-stream", store.Condition{}); err != nil {
		s.c.logf("state %s of %s: %v", key, s.id, err)
	}
}
