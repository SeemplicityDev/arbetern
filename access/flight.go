package access

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/internal/safego"
)

const (
	lookupTimeout      = time.Minute
	maxParallelLookups = 8
)

var errLookupPanicked = errors.New("access: a directory lookup panicked")

// shared runs fetch once for every caller asking for key at the same time, on a context none of them can cancel: a
// caller that gives up returns at once while the lookup finishes for the others and the cache.
func shared[V any](ctx context.Context, e *Engine, key string, fetch func(context.Context) V) (V, error) {
	var zero V
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	detached := context.WithoutCancel(ctx)
	// The generation is part of the key, so nobody joins a lookup started before the policy changed.
	ch := e.flights.DoChan(strconv.FormatUint(e.cache.gen(), 10)+"/"+key, func() (any, error) {
		ctx, cancel := context.WithTimeout(detached, lookupTimeout)
		defer cancel()
		var v V
		done := false
		safego.Run("access: directory lookup", func() {
			v = fetch(ctx)
			done = true
		})
		if !done {
			return v, errLookupPanicked
		}
		return v, nil
	})
	select {
	case r := <-ch:
		if r.Err != nil {
			return zero, r.Err
		}
		return r.Val.(V), nil
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// renew refreshes a live answer in the background; a renewal that fails leaves the answer to expire.
func (e *Engine) renew(fn func(ctx context.Context)) {
	safego.Go("access: renew a lookup", func() {
		ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
		defer cancel()
		fn(ctx)
	})
}

func (k memberKey) flight() string {
	return "member:" + strconv.Itoa(int(k.kind)) + "/" + k.container + "/" + k.user
}
