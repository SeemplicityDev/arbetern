package llm

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
)

// A breaker stops calling a dependency that is failing, so one sick endpoint
// costs a bounded amount of wall clock instead of its full timeout on every
// call. It guards the embeddings backend, whose result is optional.
//
// Failures are weighted by what they cost to discover. A refused connection or
// an error status comes back immediately, so a couple of them are tolerated; a
// timeout has already burned the whole budget, so one is enough to open.
const (
	breakerFailureThreshold = 3
	breakerCooldownMin      = 30 * time.Second
	breakerCooldownMax      = 10 * time.Minute
)

type breaker struct {
	// key identifies the endpoint and may carry its URL; label is what the
	// console shows. They are separate so a configured internal address stays
	// in this process and out of an API response.
	key   string
	label string

	mu        sync.Mutex
	failures  int
	cooldown  time.Duration
	openUntil time.Time
	probing   bool
}

var (
	breakersMu sync.Mutex
	breakers   = map[string]*breaker{}
)

func breakerFor(key, label string) *breaker {
	breakersMu.Lock()
	defer breakersMu.Unlock()
	b := breakers[key]
	if b == nil {
		b = &breaker{key: key, label: label, cooldown: breakerCooldownMin}
		breakers[key] = b
	}
	return b
}

// allow reports whether a call may go out. While open it lets exactly one
// probe through per cooldown, so recovery is detected without paying the
// timeout on every concurrent caller.
func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return true
	}
	if time.Now().Before(b.openUntil) || b.probing {
		return false
	}
	b.probing = true
	return true
}

func (b *breaker) ok() {
	b.mu.Lock()
	defer b.mu.Unlock()
	reopened := !b.openUntil.IsZero()
	b.failures, b.probing, b.cooldown = 0, false, breakerCooldownMin
	b.openUntil = time.Time{}
	if reopened {
		logger.Info("a backend recovered", logs.NameAttr(b.label))
	}
}

func (b *breaker) abandon() {
	b.mu.Lock()
	b.probing = false
	b.mu.Unlock()
}

// fail records a failed call and opens the breaker once the endpoint has cost
// enough. A deadline hit opens it on its own.
func (b *breaker) fail(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if errors.Is(err, context.DeadlineExceeded) {
		b.failures = breakerFailureThreshold
	} else {
		b.failures++
	}
	if b.failures < breakerFailureThreshold {
		b.probing = false
		return
	}
	if b.probing {
		// The probe failed: wait longer before the next one.
		b.cooldown *= 2
		if b.cooldown > breakerCooldownMax {
			b.cooldown = breakerCooldownMax
		}
	}
	b.probing = false
	b.openUntil = time.Now().Add(b.cooldown)
	logger.Warn("a backend is unhealthy and is skipped for a while", logs.NameAttr(b.label), logs.DelayAttr(b.cooldown), logs.ErrAttr(err))
}

// ErrDependencyDown is returned instead of calling an endpoint whose breaker is
// open. Callers treat it like any other failure of that endpoint.
var ErrDependencyDown = errors.New("dependency is unhealthy and is being skipped")

// Health describes one guarded endpoint by its service name, never its address, since the console API serves it.
type Health struct {
	Service  string `json:"service"`
	Healthy  bool   `json:"healthy"`
	Failures int    `json:"failures,omitempty"`
	RetryIn  string `json:"retry_in,omitempty"`
}

// Dependencies reports the state of every optional endpoint a breaker guards.
func Dependencies() []Health {
	breakersMu.Lock()
	all := make([]*breaker, 0, len(breakers))
	for _, b := range breakers {
		all = append(all, b)
	}
	breakersMu.Unlock()

	out := make([]Health, 0, len(all))
	for _, b := range all {
		b.mu.Lock()
		h := Health{Service: b.label, Healthy: b.openUntil.IsZero(), Failures: b.failures}
		if !h.Healthy {
			if d := time.Until(b.openUntil); d > 0 {
				h.RetryIn = d.Round(time.Second).String()
			} else {
				h.RetryIn = "now"
			}
		}
		b.mu.Unlock()
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Service < out[j].Service })
	return out
}
