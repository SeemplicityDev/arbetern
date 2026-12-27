package sessions

import (
	"slices"
	"time"
)

// WrapUpShare is the part of a session's tokens, one in so many, held back for its wrap-up.
const WrapUpShare = 10

const wrapUpKey = "wrap-up"

// Spent reports whether a session has used up the tokens for its work, so that it can serve no further request.
func (c *Controller) Spent(s *Session) bool {
	limit := c.cfg.MaxTokens
	if c.Hooks(s.Kind).WrapUp != "" {
		limit -= limit / WrapUpShare
	}
	return c.cfg.MaxTokens > 0 && s.Usage.Total() >= limit
}

// MayCallModel reports whether the turn in progress has tokens left; a wrap-up also has the ones held back for it.
func (c *Controller) MayCallModel(s *Session) bool {
	return !c.Spent(s) || s.WrappingUp() && s.Usage.Total() < c.cfg.MaxTokens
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
