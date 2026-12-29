package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

// Lifetimes of the server-side copies behind the console's reads. The console keeps copies of its own
// (ui/js/cache.ts); these spare the bucket the same read for every viewer and every poll.
const (
	sessionListTTL     = 3 * time.Second
	auditTodayTTL      = 5 * time.Second
	pastDayTTL         = 10 * time.Minute
	maxPastDays        = 64
	sharedFetchTimeout = 20 * time.Second
	catchUpTimeout     = 5 * time.Second
)

// afterWriteHeader is what ui/js/api.ts puts on reads that follow the console's own change.
const afterWriteHeader = "X-Arbetern-After-Write"

func catchUp(next http.Handler, kinds map[string]func(context.Context) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.Header.Get(afterWriteHeader) != "" {
			kind, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
			if refresh := kinds[kind]; refresh != nil {
				ctx, cancel := context.WithTimeout(r.Context(), catchUpTimeout)
				if err := refresh(ctx); err != nil && r.Context().Err() == nil {
					logger.Warn("catching up on stored state failed", logs.KindAttr(kind), logs.ErrAttr(err))
				}
				cancel()
			}
		}
		next.ServeHTTP(w, r)
	})
}

// dayCache keeps answers per UTC day ("" for the current state): a day that has ended no longer changes, so it is
// kept far longer than today.
type dayCache[T any] struct {
	recent *ttlcache.Keyed[string, T]
	past   *ttlcache.Keyed[string, T]
}

func newDayCache[T any](recentTTL time.Duration, fetch func(ctx context.Context, day string) (T, error)) *dayCache[T] {
	shared := ttlcache.Detached(sharedFetchTimeout, fetch)
	return &dayCache[T]{recent: ttlcache.NewKeyed(recentTTL, 4, shared), past: ttlcache.NewKeyed(pastDayTTL, maxPastDays, shared)}
}

func (d *dayCache[T]) Get(ctx context.Context, day string) (T, error) {
	if day != "" && day < time.Now().UTC().Format(time.DateOnly) {
		return d.past.Get(ctx, day)
	}
	return d.recent.Get(ctx, day)
}

func (d *dayCache[T]) Invalidate(day string) { d.recent.Invalidate(day) }
