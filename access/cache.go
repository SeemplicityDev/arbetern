package access

import (
	"sync"
	"time"
)

const (
	failCooldown  = 15 * time.Second
	maxPrincipals = 4096
	maxMembers    = 16384
	// An answer read in the last 1/renewShare of its lifetime is renewed in the background.
	renewShare = 5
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

type principalEntry struct {
	principal Principal
	deleted   bool
	err       error
}

type slot[V any] struct {
	val     V
	expires time.Time
	renew   time.Time
}

func liveSlot[V any](v V, now time.Time, ttl time.Duration) slot[V] {
	return slot[V]{val: v, expires: now.Add(ttl), renew: now.Add(ttl - ttl/renewShare)}
}

func failedSlot[V any](v V, now time.Time) slot[V] {
	return slot[V]{val: v, expires: now.Add(failCooldown)}
}

type table[K comparable, V any] map[K]slot[V]

// get reports renew to one reader at a time, and again after failCooldown when that renewal did not replace the answer.
func (t table[K, V]) get(k K, now time.Time) (val V, ok, renew bool) {
	s, found := t[k]
	if !found || !now.Before(s.expires) {
		return val, false, false
	}
	if s.renew.IsZero() || now.Before(s.renew) {
		return s.val, true, false
	}
	s.renew = now.Add(failCooldown)
	t[k] = s
	return s.val, true, true
}

func (t table[K, V]) put(k K, s slot[V], now time.Time, max int) {
	if len(t) >= max {
		t.evict(now)
	}
	t[k] = s
}

func (t table[K, V]) evict(now time.Time) {
	target := len(t) - len(t)/4
	for k, s := range t {
		if !now.Before(s.expires) {
			delete(t, k)
		}
	}
	for k := range t {
		if len(t) <= target {
			return
		}
		delete(t, k)
	}
}

type lookups struct {
	mu         sync.Mutex
	generation uint64
	principals table[string, principalEntry]
	emails     table[string, string]
	members    table[memberKey, bool]
}

func newLookups() *lookups {
	return &lookups{
		principals: table[string, principalEntry]{},
		emails:     table[string, string]{},
		members:    table[memberKey, bool]{},
	}
}

func (l *lookups) gen() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

func (l *lookups) principal(id string, now time.Time) (principalEntry, bool, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.principals.get(id, now)
}

func (l *lookups) putPrincipal(gen uint64, id string, s slot[principalEntry], now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// An answer fetched before an invalidation is dropped, so a stale lookup cannot outlive it.
	if gen == l.generation {
		l.principals.put(id, s, now, maxPrincipals)
	}
}

func (l *lookups) email(addr string, now time.Time) (string, bool, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.emails.get(addr, now)
}

func (l *lookups) putEmail(gen uint64, addr string, s slot[string], now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if gen == l.generation {
		l.emails.put(addr, s, now, maxPrincipals)
	}
}

func (l *lookups) dropEmail(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.emails, addr)
}

func (l *lookups) member(k memberKey, now time.Time) (bool, bool, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.members.get(k, now)
}

func (l *lookups) putMember(gen uint64, k memberKey, s slot[bool], now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if gen == l.generation {
		l.members.put(k, s, now, maxMembers)
	}
}

func (l *lookups) dropPrincipals() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	clear(l.principals)
	clear(l.emails)
}
