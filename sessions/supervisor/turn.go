package supervisor

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const (
	causeInterrupt = "interrupt"
	causeMaxSteps  = "max_steps"
	causeExit      = "exit"
)

type turn struct {
	exchange
	// given is set once the engine has the turn's prompt: what it says before that is about a run of an earlier one.
	given   bool
	started bool
	// steps counts those of its subagents too, which run beside the loop that owns the rest of the turn.
	steps       atomic.Int64
	pending     strings.Builder
	part        strings.Builder
	lastText    string
	stopText    string
	texts       map[string]string
	cause       string
	interruptAt time.Time
	activeAt    time.Time
	endedSeq    int64
	script      *script
}

func (s *supervisor) newTurn(key string) *turn {
	return &turn{exchange: s.newExchange(s.session, key, 0), activeAt: time.Now(), texts: map[string]string{}}
}

func (s *supervisor) running() bool { return s.turn != nil && s.turn.endedSeq == 0 }

func (s *supervisor) asked() <-chan need {
	if !s.running() {
		return nil
	}
	return s.turn.pause.asked
}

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
	tool, turn, agent := orDefault(e.Tool, e.CallID), logs.TurnAttr(e.Turn), subagentAttr(e.Agent)
	switch e.Type {
	case sessions.EventTurnStarted:
		s.log.Info("turn started", turn)
	case sessions.EventToolCalled:
		s.log.Info("tool called", turn, agent, logs.ToolAttr(tool))
	case sessions.EventToolDone:
		if e.Failed {
			s.log.Warn("tool failed", turn, agent, logs.ToolAttr(tool), logs.DetailAttr(e.Text))
			return
		}
		s.log.Info("tool done", turn, agent, logs.ToolAttr(tool))
	case sessions.EventNote:
		s.log.Info("note", turn, agent, logs.DetailAttr(e.Text))
	case sessions.EventSubagentStarted:
		s.log.Info("subagent started", turn, agent)
	case sessions.EventSubagentEnded:
		s.log.Info("subagent ended", turn, agent, logs.OutcomeAttr(e.Outcome), stepsAttr(e.Steps))
	case sessions.EventTurnEnded:
		s.log.Info("turn ended", turn, logs.OutcomeAttr(e.Outcome), stepsAttr(e.Steps))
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
	t := s.newTurn(p.Key)
	s.turn = t
	s.emit(sessions.Event{Type: sessions.EventTurnStarted, Turn: t.key})
	if s.browser != nil && s.browser.login {
		s.signIn(context.Background(), t.key)
	}
	s.quieten(t)
	if p.Script != nil {
		s.startScript(t, p.Script)
		return
	}
	text := p.Text
	if note := s.subagents.open(t, p.Subagents); note != "" {
		text += "\n\n" + note
	}
	var err error
	for i := range 3 {
		if i > 0 {
			time.Sleep(300 * time.Millisecond)
		}
		if err = s.api.prompt(context.Background(), s.session, t.id, text); err == nil {
			return
		}
	}
	s.log.Error("the prompt could not be handed to the engine", logs.TurnAttr(t.key), logs.ErrAttr(err))
	s.note(t.key, "the prompt could not be handed to the engine")
	s.closeTurn(sessions.OutcomeFailed)
}

// quieten ends what a command left behind by an earlier turn has the model do, so that this turn's prompt starts a run of its own.
func (s *supervisor) quieten(t *turn) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.tune.engineStop)
	defer cancel()
	if !s.idle(ctx, s.session) {
		s.log.Warn("the engine did not stop what it ran before this turn", logs.TurnAttr(t.key))
	}
}

func (s *supervisor) idle(ctx context.Context, session string) bool {
	for {
		if active, err := s.api.active(ctx, session); err == nil && !active {
			return true
		}
		_ = s.api.interrupt(ctx, session)
		select {
		case <-s.proc.Done():
			return false
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *supervisor) handle(e engineEvent) {
	if e.Type == streamConnected {
		if s.running() {
			s.turn.given = true
		}
		s.reconcile()
		return
	}
	d := e.Data
	if s.subagents.pass(e) || d.SessionID != s.session {
		return
	}
	if !s.running() || s.turn.script != nil {
		// A command left behind by an earlier turn wakes the model, and nobody asked for what it would do now.
		if e.Type == "session.execution.started" {
			s.interruptEngine()
		}
		return
	}
	t := s.turn
	if !t.given {
		t.given = d.InboxID == t.id
		return
	}
	t.activeAt = time.Now()
	switch e.Type {
	case "session.execution.started":
		t.started = true
		t.resume()
	case "session.step.started":
		t.started = true
		t.resume()
		if n := t.steps.Add(1); s.maxSteps > 0 && n > int64(s.maxSteps) {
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
	case "session.tool.called", "session.tool.success", "session.tool.failed":
		s.flushText()
		t.observe(e)
	case "session.execution.succeeded":
		s.executionEnded(t, sessions.OutcomeSucceeded, "")
	case "session.execution.failed":
		s.executionEnded(t, sessions.OutcomeFailed, d.errorText())
	case "session.execution.interrupted":
		s.executionEnded(t, t.interruptedOutcome(), "")
	default:
		t.observe(e)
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
	if outcome == sessions.OutcomeSucceeded {
		s.answered(t)
		return
	}
	s.closeTurn(outcome)
}

func (s *supervisor) answered(t *turn) {
	s.flushText()
	if t.cause != "" || t.complete(t.stopText) {
		s.closeTurn(sessions.OutcomeSucceeded)
		return
	}
	if len(t.said) > 0 {
		t.stopText, t.lastText = "", ""
		t.part.Reset()
	}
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
	t.resume()
	s.subagents.close()
	s.flushText()
	t.endedSeq = s.emit(sessions.Event{Type: sessions.EventTurnEnded, Turn: t.key, Outcome: outcome, Steps: int(t.steps.Load()), Text: s.finalText(t)})
	s.release()
}

func (s *supervisor) finalText(t *turn) string {
	if t.script != nil {
		return t.scriptText()
	}
	for _, text := range []string{t.reply(), t.stopText, t.lastText, t.part.String()} {
		if strings.TrimSpace(text) != "" {
			return t.whole(text)
		}
	}
	return t.whole("")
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
	t.stopLeftovers("because the request it was for was stopped")
	if t.paused() {
		s.closeTurn(t.interruptedOutcome())
		return
	}
	if time.Since(t.interruptAt) < 5*time.Second {
		return
	}
	if s.interruptEngine() {
		t.interruptAt = time.Now()
	}
}

func (s *supervisor) interruptEngine() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.api.interrupt(ctx, s.session); err != nil {
		s.log.Warn("the engine could not be interrupted", logs.ErrAttr(err))
		return false
	}
	return true
}

func (s *supervisor) watch() {
	if !s.running() || s.turn.script != nil {
		return
	}
	if s.turn.paused() {
		s.answered(s.turn)
		return
	}
	s.turn.lookAtLeftovers(time.Now())
	if time.Since(s.turn.activeAt) < s.cfg.tune.quiet {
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
	finish, over := t.settled(context.Background())
	switch {
	case !over:
	case t.cause != "":
		s.closeTurn(t.interruptedOutcome())
	case finish == "stop":
		s.answered(t)
	default:
		s.closeTurn(sessions.OutcomeFailed)
	}
}
