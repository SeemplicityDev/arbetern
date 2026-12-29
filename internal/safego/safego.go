// Package safego runs work under a panic guard.
//
// An unrecovered panic outside an HTTP handler kills the whole process (Go exit
// status 2). net/http recovers panics in handlers, but this app does its real
// work elsewhere — Slack events, workflow ticks and dashboard refreshes all
// run on bare goroutines — so one bad tool argument can restart the pod.
//
// Granularity matters: guarding a dispatch goroutine at its boundary is right,
// but a ticker or event loop must guard the per-iteration work with Run, or
// recovering still ends the loop and leaves the process up but silently idle.
package safego

import (
	"context"
	"runtime/debug"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
)

// Go runs fn in a new goroutine under Recover, for one-shot dispatch work.
func Go(name string, fn func()) {
	go Run(name, fn)
}

// Run invokes fn on the calling goroutine under Recover. Use it inside a loop so
// a panicking iteration is logged and skipped while the loop keeps running.
func Run(name string, fn func()) {
	defer Recover(name)
	fn()
}

// Each runs fn for every index below n, at most limit at a time and each under Recover, and returns once all are done.
func Each(name string, n, limit int, fn func(i int)) {
	sem := make(chan struct{}, max(limit, 1))
	var wg sync.WaitGroup
	for i := range n {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			Run(name, func() { fn(i) })
		})
	}
	wg.Wait()
}

// Tick runs fn every interval, each run guarded on its own, until ctx ends. Use
// it for reconcilers and sweepers, where there is nothing to drain on the way
// out; Every is the variant for buffers that must be flushed at shutdown.
func Tick(ctx context.Context, name string, interval time.Duration, fn func()) {
	Go(name, func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				Run(name, fn)
			}
		}
	})
}

// Every runs fn on each tick until stop is closed, then once more, and closes
// the returned channel when that final run is done. Each run is guarded
// separately, so a panicking iteration is logged and skipped instead of ending
// the loop and leaving the process up but silently idle.
//
// The final run is why this exists rather than a bare ticker: the callers are
// buffers that must be drained on the way out, and a shutdown that skips that
// drain loses whatever they were holding.
func Every(name string, interval time.Duration, stop <-chan struct{}, fn func()) <-chan struct{} {
	done := make(chan struct{})
	run := func() { Run(name, fn) }
	Go(name+" loop", func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				run()
				return
			case <-t.C:
				run()
			}
		}
	})
	return done
}

// Recover is the deferred guard, for goroutines that must control defer order —
// a `defer wg.Done()` or `defer close(done)` that still has to fire. Defers run
// LIFO, so declare this one last and it runs first, absorbing the panic before
// the others.
func Recover(name string) {
	if v := recover(); v != nil {
		logger.Error("recovered from a panic", logs.NameAttr(name), logs.PanicAttr(v), logs.StackAttr(debug.Stack()))
	}
}
