package sessions

import (
	"context"
	"errors"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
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
		logger.Error("open sessions could not be listed, so none is reaped", logs.ErrAttr(err))
		return
	}
	for _, o := range open {
		s, err := c.load(ctx, o.ID)
		if errors.Is(err, ErrNotFound) {
			c.indexDone(ctx, &Session{ID: o.ID, EndedAt: c.now().UTC()})
			continue
		}
		if err != nil {
			logger.Error("a session could not be read, so it is not reaped", logs.SessionAttr(o.ID), logs.ErrAttr(err))
			continue
		}
		c.reapOne(ctx, s)
	}
}

// condition is checked again as the end of a session is written: a prompt or a check-in may have come in meanwhile.
type condition func(s *Session, now time.Time) bool

func (s *Session) unstarted(now time.Time) bool { return s.State == Starting && now.After(s.StartBy) }

func (s *Session) lost(now time.Time) bool { return s.State == Live && now.Sub(s.SeenAt) > lostAfter }

func (s *Session) idle(now time.Time) bool {
	return s.State == Live && s.unoccupied(now) && now.Sub(s.ActiveAt) > time.Duration(s.IdleSeconds)*time.Second
}

func (c *Controller) reapOne(ctx context.Context, s *Session) {
	now := c.now().UTC()
	switch {
	case !s.State.Open():
		c.indexDone(ctx, s)
	case s.unstarted(now):
		if c.stillStarting(ctx, s, now) {
			return
		}
		c.end(ctx, s, ReasonNotStarted, c.runnerDetail(ctx, s, "the pod did not check in before its start deadline"), (*Session).unstarted)
	case !s.ClosingAt.IsZero() && now.Sub(s.ClosingAt) > closingGrace:
		c.end(ctx, s, s.Reason, "", nil)
	case !s.ClosingAt.IsZero():
	case now.After(s.ExpiresAt):
		c.close(ctx, s, ReasonLifetime, nil)
	case s.lost(now):
		c.end(ctx, s, ReasonPodLost, c.runnerDetail(ctx, s, "the pod stopped calling in"), (*Session).lost)
	case s.idle(now):
		c.close(ctx, s, ReasonIdle, (*Session).idle)
	}
}

func (c *Controller) stillStarting(ctx context.Context, s *Session, now time.Time) bool {
	if now.Sub(s.StartBy) > c.cfg.StartGrace {
		return false
	}
	st, err := c.runner.Status(ctx, s)
	return err == nil && st.Present && (st.Phase == PhasePending || st.Phase == PhaseRunning)
}

func (c *Controller) close(ctx context.Context, s *Session, reason string, while condition) {
	if _, err := c.closeWhile(ctx, s.ID, reason, while); err != nil {
		logger.Error("a session could not be closed", logs.SessionAttr(s.ID), logs.ReasonAttr(reason), logs.ErrAttr(err))
	}
}

func (c *Controller) end(ctx context.Context, s *Session, reason, detail string, while condition) {
	cur, err := c.finishWhile(ctx, s.ID, reason, detail, while)
	if err != nil {
		logger.Error("a session could not be ended", logs.SessionAttr(s.ID), logs.ReasonAttr(reason), logs.ErrAttr(err))
		return
	}
	if cur.State.Open() {
		return
	}
	logger.Info("session ended", logs.SessionAttr(cur.ID), logs.SessionKindAttr(string(cur.Kind)), logs.ReasonAttr(cur.Reason), logs.DetailAttr(cur.Detail))
	if err := c.runner.Stop(ctx, s); err != nil {
		logger.Warn("the pod of an ended session could not be stopped", logs.SessionAttr(s.ID), logs.ErrAttr(err))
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
