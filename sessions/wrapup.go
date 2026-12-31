package sessions

import (
	"slices"
	"time"
)

// WrapUpShare is the part of a session's tokens, one in so many, held back for its wrap-up.
const WrapUpShare = 10

// The room the engine leaves in a conversation when it summarises it: a share in percent, but no less than the floor in any but the smallest.
const (
	compactSpare      = 15
	compactSpareFloor = 16_000
)

const wrapUpKey = "wrap-up"

// Spent reports whether a session can serve no further request: the tokens for its work are used up, or it has no room to work in.
func (c *Controller) Spent(s *Session) bool { return c.tokensSpent(s) || c.NoRoom(s) }

// NoRoom reports whether the instructions and tools of a session alone fill its conversation, so that it would be summarised after every step.
func (c *Controller) NoRoom(s *Session) bool {
	limit := int64(c.cfg.MaxContext)
	if s.Harness != nil && s.Harness.MaxContext > 0 && (limit == 0 || int64(s.Harness.MaxContext) < limit) {
		limit = int64(s.Harness.MaxContext)
	}
	return limit > 0 && s.Fixed >= compactsAt(limit)
}

func compactsAt(limit int64) int64 {
	spare := limit * compactSpare / 100
	if limit >= 2*compactSpareFloor {
		spare = max(spare, compactSpareFloor)
	}
	return limit - spare
}

func (c *Controller) tokensSpent(s *Session) bool {
	limit := c.cfg.MaxTokens
	if c.Hooks(s.Kind).WrapUp != "" {
		limit -= limit / WrapUpShare
	}
	return c.cfg.MaxTokens > 0 && s.Usage.Total() >= limit
}

// MayCallModel reports whether the turn in progress has tokens left; a wrap-up also has the ones held back for it.
func (c *Controller) MayCallModel(s *Session) bool {
	return !c.Spent(s) || s.WrappingUp() && !c.NoRoom(s) && s.Usage.Total() < c.cfg.MaxTokens
}

// WrappingUp reports whether the turn in progress is the one that saves and reports the work of a session out of tokens.
func (s *Session) WrappingUp() bool { return s.Turn != nil && s.Turn.WrapUp }

// WrapsUpNext reports whether the session's wrap-up is about to start.
func (s *Session) WrapsUpNext() bool { return len(s.Pending) > 0 && s.Pending[0].WrapUp }

// askToWrapUp runs once a session, ahead of every waiting request, for whoever the turn that spent the tokens ran for.
func (s *Session) askToWrapUp(ask string, now time.Time) {
	if ask == "" || !s.accepting() || s.knows(wrapUpKey) {
		return
	}
	s.Pending = slices.Insert(s.Pending, 0, Prompt{Key: wrapUpKey, Text: ask, Original: ask, Speaker: s.Turn.Speaker, At: now, WrapUp: true})
}
