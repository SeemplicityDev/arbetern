package access

import (
	"sync"
	"time"
)

const (
	failCooldown  = 15 * time.Second
	maxPrincipals = 4096
	maxMembers    = 16384
)

type memberKind byte

const (
	inGroup memberKind = iota
	inChannel
)

type memberKey struct {
	kind      memberKind
	container string
	user      string
}

type memberEntry struct {
	member  bool
	expires time.Time
}

type principalEntry struct {
	principal Principal
	deleted   bool
	err       error
	expires   time.Time
}

type emailEntry struct {
	id      string
	expires time.Time
}

type lookups struct {
	mu         sync.Mutex
	generation uint64
	principals map[string]principalEntry
	emails     map[string]emailEntry
	members    map[memberKey]memberEntry
}

func newLookups() *lookups {
	return &lookups{
		principals: map[string]principalEntry{},
		emails:     map[string]emailEntry{},
		members:    map[memberKey]memberEntry{},
	}
}

func (l *lookups) gen() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

func (l *lookups) principal(id string, now time.Time) (principalEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.principals[id]
	return e, ok && now.Before(e.expires)
}

func (l *lookups) putPrincipal(gen uint64, id string, e principalEntry, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// An answer fetched before an invalidation is dropped, so a stale lookup cannot outlive it.
	if gen != l.generation {
		return
	}
	if len(l.principals) >= maxPrincipals {
		evict(l.principals, now, func(e principalEntry) time.Time { return e.expires })
	}
	l.principals[id] = e
}

func (l *lookups) email(addr string, now time.Time) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.emails[addr]
	return e.id, ok && now.Before(e.expires)
}

func (l *lookups) putEmail(gen uint64, addr, id string, expires, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if gen != l.generation {
		return
	}
	if len(l.emails) >= maxPrincipals {
		evict(l.emails, now, func(e emailEntry) time.Time { return e.expires })
	}
	l.emails[addr] = emailEntry{id: id, expires: expires}
}

func (l *lookups) dropEmail(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.emails, addr)
}

func (l *lookups) member(k memberKey, now time.Time) (bool, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.members[k]
	return e.member, ok && now.Before(e.expires)
}

func (l *lookups) putMember(gen uint64, k memberKey, e memberEntry, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if gen != l.generation {
		return
	}
	if len(l.members) >= maxMembers {
		evict(l.members, now, func(e memberEntry) time.Time { return e.expires })
	}
	l.members[k] = e
}

func (l *lookups) dropPrincipals() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	clear(l.principals)
	clear(l.emails)
}

func evict[K comparable, V any](m map[K]V, now time.Time, expires func(V) time.Time) {
	target := len(m) - len(m)/4
	for k, v := range m {
		if !now.Before(expires(v)) {
			delete(m, k)
		}
	}
	for k := range m {
		if len(m) <= target {
			return
		}
		delete(m, k)
	}
}
