package mcpgateway

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
	"golang.org/x/time/rate"
)

// Every call is an audit entry, and the audit log holds a few thousand of them between two writes: without a pace, one
// client in a loop would push everybody else's out.
const (
	callsAtOnce    = 8
	callsPerSecond = 10
	callsInARow    = 30
)

type turn struct {
	running *semaphore.Weighted
	pace    *rate.Limiter
}

type turns struct {
	mu sync.Mutex
	of map[string]turn
}

func newTurns() *turns { return &turns{of: map[string]turn{}} }

func (t *turns) wait(ctx context.Context, person string) (leave func(), err error) {
	t.mu.Lock()
	mine, ok := t.of[person]
	if !ok {
		mine = turn{running: semaphore.NewWeighted(callsAtOnce), pace: rate.NewLimiter(callsPerSecond, callsInARow)}
		t.of[person] = mine
	}
	t.mu.Unlock()
	if err := mine.running.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	leave = func() { mine.running.Release(1) }
	if err := mine.pace.Wait(ctx); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}
