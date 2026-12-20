// Package ttlcache serves one fetched value from memory for a TTL, single-
// flighting concurrent misses and keeping the last good value across a failed
// refresh.
package ttlcache

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/safego"
)

// failCooldown is how long a failed refresh is remembered. Callers queue
// behind one mutex, so retrying on every request turns one slow upstream into
// a line of full timeouts: the tenth viewer waits for ten of them.
const failCooldown = 15 * time.Second

// refreshTimeout bounds a background refresh, which no caller waits on.
const refreshTimeout = 2 * time.Minute

var errRefreshPanicked = errors.New("ttlcache: refresh panicked")

// Option configures a Cache.
type Option func(*options)

type options struct {
	refreshAfter time.Duration
}

// RefreshAfter serves a value older than d at once and starts one background
// fetch to replace it; only a value older than the TTL makes a caller wait.
func RefreshAfter(d time.Duration) Option {
	return func(o *options) { o.refreshAfter = d }
}

// Cache holds a single value refreshed by fetch once it is older than ttl.
type Cache[T any] struct {
	ttl          time.Duration
	refreshAfter time.Duration
	fetch        func(ctx context.Context) (T, error)

	mu        sync.Mutex
	data      T
	ok        bool
	fetchedAt time.Time
	failUntil time.Time
	lastErr   error
	// refreshing is held by the one background refresh in flight; gen counts
	// Set and Invalidate so a refresh started before either is not kept.
	refreshing bool
	gen        uint64
}

// New returns a cache that refreshes via fetch once the value is older than ttl.
func New[T any](ttl time.Duration, fetch func(ctx context.Context) (T, error), opts ...Option) *Cache[T] {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return &Cache[T]{ttl: ttl, refreshAfter: o.refreshAfter, fetch: fetch}
}

// Get returns the cached value, refreshing it when stale. A failed refresh
// returns the previous value when there is one.
func (c *Cache[T]) Get(ctx context.Context) (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.ok && now.Before(c.fetchedAt.Add(c.ttl)) {
		c.refreshAheadLocked(ctx, now)
		return c.data, nil
	}
	if now.Before(c.failUntil) {
		if c.ok {
			return c.data, nil
		}
		var zero T
		return zero, c.lastErr
	}
	v, err := c.fetch(ctx)
	if err != nil {
		// A caller that walked away says nothing about the upstream.
		if ctx.Err() == nil {
			c.failUntil, c.lastErr = time.Now().Add(failCooldown), err
		}
		if c.ok {
			return c.data, nil
		}
		var zero T
		return zero, err
	}
	c.storeLocked(v)
	return v, nil
}

func (c *Cache[T]) refreshAheadLocked(ctx context.Context, now time.Time) {
	if c.refreshAfter <= 0 || c.refreshing || now.Before(c.fetchedAt.Add(c.refreshAfter)) || now.Before(c.failUntil) {
		return
	}
	c.refreshing = true
	gen := c.gen
	detached := context.WithoutCancel(ctx)
	safego.Go("ttlcache: refresh", func() { c.refresh(detached, gen) })
}

func (c *Cache[T]) refresh(ctx context.Context, gen uint64) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	var v T
	err := errRefreshPanicked
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.refreshing = false
		if gen != c.gen {
			return
		}
		if err != nil {
			c.failUntil, c.lastErr = time.Now().Add(failCooldown), err
			return
		}
		c.storeLocked(v)
	}()
	v, err = c.fetch(ctx)
}

func (c *Cache[T]) storeLocked(v T) {
	c.data, c.ok, c.fetchedAt = v, true, time.Now()
	c.failUntil, c.lastErr = time.Time{}, nil
}

// Set installs v as the current value, as if it had just been fetched.
func (c *Cache[T]) Set(v T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.storeLocked(v)
}

// Invalidate drops the cached value so the next Get refetches.
func (c *Cache[T]) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	c.gen++
	c.data, c.ok, c.fetchedAt = zero, false, time.Time{}
	c.failUntil, c.lastErr = time.Time{}, nil
}
