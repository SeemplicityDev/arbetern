package supervisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const (
	causeInterrupt = "interrupt"
	causeMaxSteps  = "max_steps"
	causeExit      = "exit"

	refusal = "Not permitted in this session."
)

type turn struct {
	key, id     string
	started     bool
	steps       int
	pending     strings.Builder
	part        strings.Builder
	lastText    string
	stopText    string
	texts       map[string]string
	tools       map[string]string
	called      map[string]bool
	finished    map[string]bool
	refused     map[string]bool
	cause       string
	interruptAt time.Time
	activeAt    time.Time
	endedSeq    int64
	script      *script
}

// The engine's own message ids open with a millisecond stamp and sort by it, so this id keeps that shape ahead of the part taken from the key.
func promptID(key string, at time.Time) string {
	sum := sha256.Sum256([]byte(key))
	stamp := uint64(at.UnixMilli()) << 12 & (1<<48 - 1)
	return fmt.Sprintf("msg_%012x%s", stamp, hex.EncodeToString(sum[:7]))
}

func newTurn(key string) *turn {
	now := time.Now()
	return &turn{
		key:      key,
		id:       promptID(key, now),
		activeAt: now,
		texts:    map[string]string{},
		tools:    map[string]string{},
		called:   map[string]bool{},
		finished: map[string]bool{},
		refused:  map[string]bool{},
	}
}

func (s *supervisor) running() bool { return s.turn != nil && s.turn.endedSeq == 0 }

func (s *supervisor) emit(e sessions.Event) int64 {
	e.Text = s.withoutToken(e.Text)
	for name, value := range e.Args {
		e.Args[name] = s.withoutToken(value)
	}
	s.logEvent(e)
	return s.up.add(e)
}

func (s *supervisor) withoutToken(value string) string {
	return s.cfg.withoutToken(value)
}

func (s *supervisor) logEvent(e sessions.Event) {
	// Text events stay out of the pod log: the model's words are the person's content, and the transcript keeps them.
	tool := orDefault(e.Tool, e.CallID)
	switch e.Type {
	case sessions.EventTurnStarted:
		s.log.Info("turn started", logs.TurnAttr(e.Turn))
	case sessions.EventToolCalled:
		s.log.Info("tool called", logs.TurnAttr(e.Turn), logs.ToolAttr(tool))
	case sessions.EventToolDone:
		if e.Failed {
			s.log.Warn("tool failed", logs.TurnAttr(e.Turn), logs.ToolAttr(tool), logs.DetailAttr(e.Text))
			return
		}
		s.log.Info("tool done", logs.TurnAttr(e.Turn), logs.ToolAttr(tool))
	case sessions.EventNote:
		s.log.Info("note", logs.TurnAttr(e.Turn), logs.DetailAttr(e.Text))
	case sessions.EventTurnEnded:
		s.log.Info("turn ended", logs.TurnAttr(e.Turn), logs.OutcomeAttr(e.Outcome), stepsAttr(e.Steps))
	}
}

func (s *supervisor) note(turnKey, text string) {
	s.emit(sessions.Event{Type: sessions.EventNote, Turn: turnKey, Text: clip(text, 500)})
}

func (s *supervisor) begin(p sessions.WirePrompt) {
	switch {
	case s.turn != nil:
		return
	case p.Key == s.lastDone:
		s.poll.finished(p.Key)
		return
	}
	t := newTurn(p.Key)
	s.turn = t
	s.emit(sessions.Event{Type: sessions.EventTurnStarted, Turn: t.key})
	if s.browser != nil && s.browser.login {
		s.signIn(context.Background(), t.key)
	}
	if p.Script != nil {
		s.startScript(t, p.Script)
		return
	}
	var err error
	for i := range 3 {
		if i > 0 {
			time.Sleep(300 * time.Millisecond)
		}
		if err = s.api.prompt(context.Background(), s.session, t.id, p.Text); err == nil {
			return
		}
	}
	s.log.Error("the prompt could not be handed to the engine", logs.TurnAttr(t.key), logs.ErrAttr(err))
	s.note(t.key, "the prompt could not be handed to the engine")
	s.closeTurn(sessions.OutcomeFailed)
}

func (s *supervisor) handle(e engineEvent) {
	if e.Type == streamConnected {
		s.reconcile()
		return
	}
	d := e.Data
	if !s.running() || d.SessionID != s.session {
		return
	}
	t := s.turn
	t.activeAt = time.Now()
	switch e.Type {
	case "session.execution.started":
		t.started = true
	case "session.step.started":
		t.started = true
		t.steps++
		if s.maxSteps > 0 && t.steps > s.maxSteps {
			s.interrupt(causeMaxSteps)
		}
	case "session.step.ended":
		if d.Finish == "stop" {
			t.stopText = t.texts[d.Message]
		}
	case "session.text.delta":
		t.pending.WriteString(d.Delta)
		t.part.WriteString(d.Delta)
	case "session.text.ended":
		s.textEnded(t, d)
	case "session.tool.input.started":
		t.tools[d.ID] = d.Name
	case "session.tool.called":
		if t.called[d.ID] {
			return
		}
		t.called[d.ID] = true
		s.flushText()
		s.emit(sessions.Event{Type: sessions.EventToolCalled, Turn: t.key, Tool: t.tools[d.ID], CallID: d.ID, Args: d.args()})
	case "session.tool.success", "session.tool.failed":
		if t.finished[d.ID] {
			return
		}
		t.finished[d.ID] = true
		s.flushText()
		done := sessions.Event{Type: sessions.EventToolDone, Turn: t.key, Tool: t.tools[d.ID], CallID: d.ID, Exit: d.exit()}
		if e.Type == "session.tool.failed" {
			done.Failed, done.Text = true, clip(d.errorText(), 500)
		}
		s.emit(done)
	case "session.retry.scheduled":
		s.note(t.key, fmt.Sprintf("the model call failed (%s); attempt %d is scheduled", orDefault(clip(d.errorText(), 200), "no detail"), d.Attempt))
	case "session.compaction.ended":
		s.note(t.key, "the conversation had grown long, so what came before was summarised")
	case "permission.asked":
		s.refuse(t, d)
	case "session.execution.succeeded":
		s.executionEnded(t, sessions.OutcomeSucceeded, "")
	case "session.execution.failed":
		s.executionEnded(t, sessions.OutcomeFailed, d.errorText())
	case "session.execution.interrupted":
		s.executionEnded(t, t.interruptedOutcome(), "")
	}
}

// An interrupted part ends with empty text, and a part can end without any delta having arrived.
func (s *supervisor) textEnded(t *turn, d eventData) {
	text := d.Text
	if text == "" {
		text = t.part.String()
	}
	if t.part.Len() == 0 {
		t.pending.WriteString(text)
	}
	t.part.Reset()
	if strings.TrimSpace(text) == "" {
		return
	}
	t.lastText = text
	if prev := t.texts[d.Message]; prev != "" {
		text = prev + "\n\n" + text
	}
	t.texts[d.Message] = text
}

// An end that arrives before this turn's execution began belongs to the turn before it.
func (s *supervisor) executionEnded(t *turn, outcome, detail string) {
	if !t.started {
		return
	}
	if detail != "" {
		s.note(t.key, "the turn failed: "+detail)
	}
	s.closeTurn(outcome)
}

func (t *turn) interruptedOutcome() string {
	if t.cause == causeMaxSteps {
		return sessions.OutcomeMaxSteps
	}
	return sessions.OutcomeInterrupted
}

func (s *supervisor) flushText() bool {
	t := s.turn
	if !s.running() {
		return false
	}
	if t.script != nil {
		t.pending.WriteString(t.script.out.take())
	}
	if t.pending.Len() == 0 {
		return false
	}
	s.emit(sessions.Event{Type: sessions.EventText, Turn: t.key, Text: t.pending.String()})
	t.pending.Reset()
	return true
}

func (s *supervisor) closeTurn(outcome string) {
	t := s.turn
	s.flushText()
	t.endedSeq = s.emit(sessions.Event{Type: sessions.EventTurnEnded, Turn: t.key, Outcome: outcome, Steps: t.steps, Text: s.finalText(t)})
	s.release()
}

func (s *supervisor) finalText(t *turn) string {
	if t.script != nil {
		return t.scriptText()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if msgs, err := s.api.recent(ctx, s.session); err == nil {
		replies, _ := repliesTo(msgs, t.id)
		for _, m := range replies {
			if text := m.text(); m.Finish == "stop" && text != "" {
				return text
			}
		}
	}
	for _, text := range []string{t.stopText, t.lastText, t.part.String()} {
		if strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func repliesTo(msgs []engineMessage, promptID string) (replies []engineMessage, found bool) {
	for _, m := range msgs {
		if m.ID == promptID {
			return replies, true
		}
		if m.Type == "assistant" {
			replies = append(replies, m)
		}
	}
	return nil, false
}

// release lets the gateway hand out the next prompt, once it holds this turn's closing event.
func (s *supervisor) release() {
	t := s.turn
	if t == nil || t.endedSeq == 0 || s.up.accepted() < t.endedSeq || s.poll == nil {
		return
	}
	s.lastDone, s.turn = t.key, nil
	s.poll.finished(t.key)
}

func (s *supervisor) interrupt(cause string) {
	if !s.running() {
		return
	}
	t := s.turn
	if t.cause == "" {
		t.cause = cause
	}
	if t.script != nil {
		t.script.stop()
		return
	}
	if time.Since(t.interruptAt) < 5*time.Second {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.api.interrupt(ctx, s.session); err != nil {
		s.log.Warn("the engine could not be interrupted", logs.ErrAttr(err))
		return
	}
	t.interruptAt = time.Now()
}

func (s *supervisor) refuse(t *turn, d eventData) {
	if t.refused[d.ID] {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.api.reject(ctx, s.session, d.ID, refusal); err != nil {
		s.log.Warn("a permission request could not be refused", permissionAttr(d.ID), logs.ErrAttr(err))
		return
	}
	t.refused[d.ID] = true
	s.note(t.key, fmt.Sprintf("refused a request to %s %s", orDefault(d.Action, "act on"), clip(strings.Join(d.Resources, ", "), 200)))
}

func (s *supervisor) watch() {
	if !s.running() || s.turn.script != nil || time.Since(s.turn.activeAt) < s.cfg.tune.quiet {
		return
	}
	s.turn.activeAt = time.Now()
	s.reconcile()
}

func (s *supervisor) reconcile() {
	if !s.running() {
		return
	}
	t := s.turn
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if asked, err := s.api.pendingPermissions(ctx, s.session); err == nil {
		for _, d := range asked {
			s.refuse(t, d)
		}
	}
	active, err := s.api.active(ctx, s.session)
	if err != nil || active {
		return
	}
	msgs, err := s.api.recent(ctx, s.session)
	if err != nil {
		return
	}
	replies, found := repliesTo(msgs, t.id)
	if !found || len(replies) == 0 {
		return
	}
	switch {
	case t.cause != "":
		s.closeTurn(t.interruptedOutcome())
	case replies[0].Finish == "stop":
		s.closeTurn(sessions.OutcomeSucceeded)
	default:
		s.closeTurn(sessions.OutcomeFailed)
	}
}
