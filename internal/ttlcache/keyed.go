package ttlcache

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"
)

var errFetchPanicked = errors.New("ttlcache: fetch panicked")

// Keyed caches one value per key for a TTL, single-flighting concurrent
// misses on the same key and evicting the least recently used key beyond its
// bound. Failures are not cached: the entry is dropped so a transient error
// does not stick for the whole TTL.
type Keyed[K comparable, V any] struct {
	ttl   time.Duration
	max   int
	fetch func(ctx context.Context, key K) (V, error)

	mu      sync.Mutex
	entries map[K]*keyedEntry[K, V]
	recency *list.List
}

type keyedEntry[K comparable, V any] struct {
	key       K
	ready     chan struct{}
	val       V
	err       error
	expiresAt time.Time
	elem      *list.Element
}

// NewKeyed returns a cache holding at most max entries, each refreshed by
// fetch once it is older than ttl. A max of 0 or less means unbounded.
func NewKeyed[K comparable, V any](ttl time.Duration, max int, fetch func(ctx context.Context, key K) (V, error)) *Keyed[K, V] {
	return &Keyed[K, V]{ttl: ttl, max: max, fetch: fetch, entries: make(map[K]*keyedEntry[K, V]), recency: list.New()}
}

// Detached wraps a fetch so the caller that starts it cannot cancel it for the
// callers waiting on the same key; timeout bounds it instead.
func Detached[K comparable, V any](timeout time.Duration, fetch func(ctx context.Context, key K) (V, error)) func(ctx context.Context, key K) (V, error) {
	return func(ctx context.Context, key K) (V, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		return fetch(ctx, key)
	}
}

// Get returns the cached value for key, fetching it when absent or stale.
// Concurrent callers for the same key share one fetch.
func (c *Keyed[K, V]) Get(ctx context.Context, key K) (V, error) {
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && time.Now().Before(e.expiresAt) {
		c.recency.MoveToFront(e.elem)
		c.mu.Unlock()
		select {
		case <-e.ready:
			return e.val, e.err
		case <-ctx.Done():
			var zero V
			return zero, ctx.Err()
		}
	}
	e := &keyedEntry[K, V]{key: key, ready: make(chan struct{}), expiresAt: time.Now().Add(c.ttl)}
	c.putLocked(e)
	c.mu.Unlock()

	// Waiters may hold a context that never ends, so a fetch that panics must
	// still release them and must not leave its entry cached.
	fetched := false
	defer func() {
		if !fetched {
			e.err = errFetchPanicked
			c.finish(e)
		}
	}()
	e.val, e.err = c.fetch(ctx, key)
	fetched = true
	c.finish(e)
	return e.val, e.err
}

func (c *Keyed[K, V]) putLocked(e *keyedEntry[K, V]) {
	if old, ok := c.entries[e.key]; ok {
		c.recency.Remove(old.elem)
	}
	e.elem = c.recency.PushFront(e)
	c.entries[e.key] = e
	for c.max > 0 && len(c.entries) > c.max {
		c.removeLocked(c.recency.Back().Value.(*keyedEntry[K, V]))
	}
}

func (c *Keyed[K, V]) removeLocked(e *keyedEntry[K, V]) {
	// Only drop e itself: a later miss may already have replaced it.
	if cur, ok := c.entries[e.key]; ok && cur == e {
		delete(c.entries, e.key)
	}
	c.recency.Remove(e.elem)
}

func (c *Keyed[K, V]) finish(e *keyedEntry[K, V]) {
	close(e.ready)
	if e.err == nil {
		return
	}
	c.mu.Lock()
	c.removeLocked(e)
	c.mu.Unlock()
}

// Cached returns the value for key when it is already cached and fresh.
func (c *Keyed[K, V]) Cached(key K) (V, bool) {
	c.mu.Lock()
	e, ok := c.entries[key]
	fresh := ok && time.Now().Before(e.expiresAt)
	if fresh {
		c.recency.MoveToFront(e.elem)
	}
	c.mu.Unlock()
	if !fresh {
		var zero V
		return zero, false
	}
	select {
	case <-e.ready:
		return e.val, e.err == nil
	default:
		var zero V
		return zero, false
	}
}

// Invalidate drops key so the next Get fetches it again. A fetch already
// running still answers its own callers but is not kept.
func (c *Keyed[K, V]) Invalidate(key K) {
	c.mu.Lock()
	if e, ok := c.entries[key]; ok {
		c.removeLocked(e)
	}
	c.mu.Unlock()
}
