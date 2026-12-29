package sessions

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

var stateNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,80}$`)

const (
	// holdTTL bounds how long a call that died holding a lock keeps the others of its session waiting.
	holdTTL  = 30 * time.Second
	holdPoll = 250 * time.Millisecond
)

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
			logger.Error("session state not read", logs.SessionAttr(s.id), stateNameAttr(key), logs.ErrAttr(err))
		}
		return nil, false
	}
	return body, true
}

func (s sessionState) Put(ctx context.Context, key string, value []byte) {
	if !stateNameRe.MatchString(key) || !ValidID(s.id) {
		logger.Warn("session state refused: its name cannot be used", logs.SessionAttr(s.id), stateNameAttr(key))
		return
	}
	if _, err := s.c.b.Put(ctx, stateKey(s.id, key), value, "application/octet-stream", store.Condition{}); err != nil {
		logger.Error("session state not written", logs.SessionAttr(s.id), stateNameAttr(key), logs.ErrAttr(err))
	}
}

// Hold waits until no other call of the session, on any replica, holds the lock name, and holds it until release.
func (s sessionState) Hold(ctx context.Context, name string) (func(), error) {
	if !stateNameRe.MatchString(name) || !ValidID(s.id) {
		return nil, fmt.Errorf("sessions: lock %q of %q: invalid name", name, s.id)
	}
	call, err := store.NewID()
	if err != nil {
		return nil, err
	}
	lease := store.NewLease(s.c.b, stateKey(s.id, name), store.InstanceID()+"/"+call, holdTTL)
	for {
		_, release, ok, err := lease.Acquire(ctx)
		if ok {
			return release, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			logger.Warn("session lock not taken, trying again", logs.SessionAttr(s.id), stateNameAttr(name), logs.ErrAttr(err))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(holdPoll/2 + rand.N(holdPoll)):
		}
	}
}
