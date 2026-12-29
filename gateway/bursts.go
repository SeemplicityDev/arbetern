package gateway

import (
	"fmt"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
)

const (
	// A burst of requests for the same thing is one audit entry, written once it has been quiet for this long.
	defaultBurstQuiet = 10 * time.Second
	maxBurst          = 2 * time.Minute
)

type burst struct {
	session, principal string
	tool, integration  string
	action             access.Action
	target             string
	reason             string
	detailPrefix       string
}

type burstTally struct {
	requests    int
	bytes       int64
	first, last time.Time
}

type burstLog struct {
	mu   sync.Mutex
	open map[burst]*burstTally
}

func newBurstLog() *burstLog { return &burstLog{open: map[burst]*burstTally{}} }

func (l *burstLog) add(g *gateway, b burst, bytes int64) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.open[b]
	if t == nil {
		if len(l.open) == 0 {
			go l.flush(g)
		}
		t = &burstTally{first: now}
		l.open[b] = t
	}
	t.requests++
	t.bytes += bytes
	t.last = now
}

func (l *burstLog) flush(g *gateway) {
	quiet := g.o.burstQuiet
	tick := time.NewTicker(quiet / 2)
	defer tick.Stop()
	for now := range tick.C {
		var due []access.Entry
		l.mu.Lock()
		for b, t := range l.open {
			if now.Sub(t.last) >= quiet || now.Sub(t.first) >= maxBurst {
				due = append(due, b.entry(t))
				delete(l.open, b)
			}
		}
		done := len(l.open) == 0
		l.mu.Unlock()
		for _, e := range due {
			g.audit(e)
		}
		if done {
			return
		}
	}
}

func (b burst) entry(t *burstTally) access.Entry {
	e := access.Entry{
		At: t.first, Session: b.session, Principal: b.principal, Tool: b.tool, Integration: b.integration,
		Action: b.action, Args: b.target, TookMS: t.last.Sub(t.first).Milliseconds(),
	}
	if b.reason != "" {
		e.Kind, e.Reason, e.Detail = access.AuditDeny, b.reason, b.detailPrefix+fmt.Sprintf("%d requests refused", t.requests)
		return e
	}
	e.Kind, e.Allowed, e.Detail = access.AuditTool, true, b.detailPrefix+fmt.Sprintf("%d requests, %d bytes received", t.requests, t.bytes)
	return e
}
