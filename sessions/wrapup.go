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

// NoteSummarised is the note a pod records when its engine summarised a conversation and went on from the summary.
const NoteSummarised = "the conversation had grown long, so what came before was summarised"

// Spent reports whether a session can serve no further request: the tokens for its work are used up, or it has no room to work in.
func (c *Controller) Spent(s *Session) bool { return c.tokensSpent(s) || c.NoRoom(s) }

// MinContext is the least a limit on conversations may be: instructions and tool definitions alone take tens of thousands of
// tokens of every call, so less would leave a session summarising instead of working.
const MinContext = 200_000

// ConversationLimit is how many tokens a conversation may hold before it is summarised, by the deployment's limit and the model; zero is no limit.
func ConversationLimit(limit, window, longPrompt int) int {
	// A deployment without a limit wants the model's whole window, whatever a long prompt costs.
	if limit <= 0 {
		return window
	}
	if window > 0 && window < limit {
		limit = window
	}
	// A price that rises earlier than a conversation can be worked in is paid, not avoided.
	if longPrompt >= MinContext && longPrompt < limit {
		limit = longPrompt
	}
	return limit
}

// ConversationLimit is the limit of a session's conversation, by its model.
func (c *Controller) ConversationLimit(s *Session) int {
	if s.Harness == nil {
		return ConversationLimit(c.cfg.MaxContext, 0, 0)
	}
	return ConversationLimit(c.cfg.MaxContext, s.Harness.MaxContext, s.Harness.LongPrompt)
}

// NoRoom reports whether the instructions and tools of a session alone fill its conversation, so that it would be summarised after every step.
func (c *Controller) NoRoom(s *Session) bool {
	limit := int64(c.ConversationLimit(s))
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
