package sessions

import (
	"context"
	"errors"
	"time"

	"github.com/justmike1/arbetern/internal/safego"
)

// StartReaper sweeps the open sessions on a ticker until ctx ends; run it on the leader only.
func (c *Controller) StartReaper(ctx context.Context, every time.Duration) {
	safego.Tick(ctx, "sessions: reaper", every, func() { c.Reap(ctx) })
}

// Reap ends sessions that never started, sat idle, outlived their limit or lost their pod.
func (c *Controller) Reap(ctx context.Context) {
	open, err := c.ListOpen(ctx)
	if err != nil {
		c.logf("reaper: %v", err)
		return
	}
	for _, o := range open {
		s, err := c.load(ctx, o.ID)
		if errors.Is(err, ErrNotFound) {
			c.indexDone(ctx, &Session{ID: o.ID, EndedAt: c.now().UTC()})
			continue
		}
		if err != nil {
			c.logf("reaper: %s: %v", o.ID, err)
			continue
		}
		c.reapOne(ctx, s)
	}
}

func (c *Controller) reapOne(ctx context.Context, s *Session) {
	now := c.now().UTC()
	switch {
	case !s.State.Open():
		c.indexDone(ctx, s)
	case s.State == Starting && now.After(s.StartBy):
		if c.stillStarting(ctx, s, now) {
			return
		}
		c.end(ctx, s, ReasonNotStarted, c.runnerDetail(ctx, s, "the pod did not check in before its start deadline"))
	case !s.ClosingAt.IsZero() && now.Sub(s.ClosingAt) > closingGrace:
		c.end(ctx, s, s.Reason, "")
	case !s.ClosingAt.IsZero():
	case now.After(s.ExpiresAt):
		c.close(ctx, s, ReasonLifetime)
	case s.State == Live && now.Sub(s.SeenAt) > lostAfter:
		c.end(ctx, s, ReasonPodLost, c.runnerDetail(ctx, s, "the pod stopped calling in"))
	case s.State == Live && s.Turn == nil && len(s.Pending) == 0 && now.Sub(s.ActiveAt) > time.Duration(s.IdleSeconds)*time.Second:
		c.close(ctx, s, ReasonIdle)
	}
}

func (c *Controller) stillStarting(ctx context.Context, s *Session, now time.Time) bool {
	if now.Sub(s.StartBy) > c.cfg.StartGrace {
		return false
	}
	st, err := c.runner.Status(ctx, s)
	return err == nil && st.Present && (st.Phase == PhasePending || st.Phase == PhaseRunning)
}

func (c *Controller) close(ctx context.Context, s *Session, reason string) {
	if err := c.Close(ctx, s.ID, reason); err != nil {
		c.logf("reaper: close %s: %v", s.ID, err)
	}
}

func (c *Controller) end(ctx context.Context, s *Session, reason, detail string) {
	if _, err := c.finish(ctx, s.ID, reason, detail); err != nil {
		c.logf("reaper: end %s: %v", s.ID, err)
		return
	}
	if err := c.runner.Stop(ctx, s); err != nil {
		c.logf("reaper: stop the pod of %s: %v", s.ID, err)
	}
}

func (c *Controller) runnerDetail(ctx context.Context, s *Session, fallback string) string {
	st, err := c.runner.Status(ctx, s)
	switch {
	case err != nil:
		return fallback
	case !st.Present:
		return "no pod exists for the session: " + orDefault(st.Detail, "it may have been blocked by quota or admission")
	case st.Detail != "":
		return st.Detail
	}
	return fallback
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
