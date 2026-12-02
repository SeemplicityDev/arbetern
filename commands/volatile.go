package commands

import (
	"context"
	"slices"
	"sync"
	"time"
)

const (
	volatileTTL = 6 * time.Hour
	volatileMax = 2000
)

// volatileStore keeps what sensitive calls cache for later calls in this process only: another replica misses it and a restart loses it.
type volatileStore struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[volatileKey]volatileEntry
}

type volatileKey struct{ session, key string }

type volatileEntry struct {
	value []byte
	at    time.Time
}

func newVolatileStore() *volatileStore {
	return &volatileStore{now: time.Now, entries: map[volatileKey]volatileEntry{}}
}

func (v *volatileStore) scope(session string) StateStore {
	return volatileScope{v: v, session: session}
}

type volatileScope struct {
	v       *volatileStore
	session string
}

// A nil store keeps nothing, so a sensitive call never falls back to stored state.
func (s volatileScope) Get(_ context.Context, key string) ([]byte, bool) {
	if s.v == nil {
		return nil, false
	}
	s.v.mu.Lock()
	defer s.v.mu.Unlock()
	e, ok := s.v.entries[volatileKey{s.session, key}]
	if !ok || s.v.now().Sub(e.at) > volatileTTL {
		return nil, false
	}
	return e.value, true
}

func (s volatileScope) Put(_ context.Context, key string, value []byte) {
	if s.v == nil {
		return
	}
	s.v.mu.Lock()
	defer s.v.mu.Unlock()
	now := s.v.now()
	s.v.entries[volatileKey{s.session, key}] = volatileEntry{value: slices.Clone(value), at: now}
	if len(s.v.entries) > volatileMax {
		s.v.evict(now)
	}
}

func (v *volatileStore) evict(now time.Time) {
	for k, e := range v.entries {
		if now.Sub(e.at) > volatileTTL {
			delete(v.entries, k)
		}
	}
	if len(v.entries) <= volatileMax {
		return
	}
	keys := make([]volatileKey, 0, len(v.entries))
	for k := range v.entries {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b volatileKey) int { return v.entries[a].at.Compare(v.entries[b].at) })
	for _, k := range keys[:len(keys)-volatileMax] {
		delete(v.entries, k)
	}
}
