package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/redact"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/sessions"
)

const (
	checkInRetrySeconds = 2
	maxEvents           = 256
	maxEventText        = 64 << 10
	maxEventField       = 256
	maxEventSeq         = 999_999_999_999
	maxSessionEvents    = 500_000
	maxPromptKey        = 256
	maxEndDetail        = 200
	maxTurnRounds       = 100_000
)

var (
	eventTypes = map[string]bool{
		sessions.EventTurnStarted: true, sessions.EventText: true, sessions.EventToolCalled: true,
		sessions.EventToolDone: true, sessions.EventNote: true, sessions.EventTurnEnded: true,
		sessions.EventSubagentStarted: true, sessions.EventSubagentEnded: true,
	}
	outcomes = map[string]bool{
		sessions.OutcomeSucceeded: true, sessions.OutcomeFailed: true, sessions.OutcomeInterrupted: true, sessions.OutcomeMaxSteps: true,
	}
	endReasons = map[string]bool{
		sessions.ReasonCompleted: true, sessions.ReasonStopped: true, sessions.ReasonError: true, sessions.ReasonTerminated: true,
	}
)

func (g *gateway) handleCheckIn(w http.ResponseWriter, req *http.Request) {
	c := callerFrom(req)
	var in sessions.CheckInRequest
	if !decode(w, req, &in) {
		return
	}
	s, ready, err := g.c.CheckIn(req.Context(), c.s.ID)
	switch {
	case errors.Is(err, sessions.ErrClosed), errors.Is(err, sessions.ErrNotFound):
		writeError(w, http.StatusGone, "the session is closed")
		return
	case err != nil:
		logger.Error("check-in failed", logs.SessionAttr(c.s.ID), logs.ErrAttr(err))
		writeError(w, http.StatusServiceUnavailable, "temporarily unavailable")
		return
	}
	out := sessions.CheckInResponse{Session: s.ID, Kind: s.Kind}
	if !ready || s.Harness == nil {
		out.RetryAfter = checkInRetrySeconds
		writeJSON(w, out)
		return
	}
	cfg := g.c.Config()
	out.Ready = true
	out.Harness = s.Harness
	out.Shell = s.Harness.Size == sessions.SizeCode
	out.MaxSteps = cfg.MaxSteps
	if s.MaxSteps > 0 {
		out.MaxSteps = s.MaxSteps
	}
	out.MaxContext = g.c.ConversationLimit(s)
	out.PollSeconds = int(cfg.PollWait / time.Second)
	out.Browser = g.browserFor(s)
	out.Downloads = g.downloadsFor(s)
	out.Attachments = g.attachmentsFor(s)
	out.KeepUnpushed = g.c.KeepsUnpushed(s)
	if in.Containers && g.o.ContainersNote != "" {
		out.Containers = &sessions.Containers{Note: g.o.ContainersNote}
	}
	if repos := g.c.Hooks(s.Kind).Repos; repos != nil {
		out.Repos = repos(req.Context(), s)
	}
	if g.o.GitAuthor != nil {
		name, email, err := g.o.GitAuthor(req.Context())
		if err != nil {
			logger.Warn("the commit identity is unknown, so the session commits as its pod is set up", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		}
		out.GitName, out.GitEmail = text.OneLine(name, maxEventField), text.OneLine(email, maxEventField)
	}
	logger.Info("session checked in", logs.SessionAttr(s.ID), logs.SessionKindAttr(string(s.Kind)), supervisorAttr(text.OneLine(in.Supervisor, 64)), engineAttr(text.OneLine(in.Engine, 64)))
	writeJSON(w, out)
}

func writeJSON(w http.ResponseWriter, v any) { httpx.WriteJSON(w, http.StatusOK, v) }

func (g *gateway) handlePoll(w http.ResponseWriter, req *http.Request) {
	c := callerFrom(req)
	var in sessions.PollRequest
	if !decode(w, req, &in) {
		return
	}
	if len(in.Ack) > maxPromptKey {
		writeError(w, http.StatusBadRequest, "invalid ack")
		return
	}
	res, err := g.c.Poll(req.Context(), c.s.ID, in.Ack, in.Busy)
	switch {
	case errors.Is(err, sessions.ErrNotFound):
		writeError(w, http.StatusGone, "the session is closed")
		return
	case err != nil && req.Context().Err() != nil:
		writeJSON(w, sessions.PollResponse{})
		return
	case err != nil:
		logger.Error("poll failed", logs.SessionAttr(c.s.ID), logs.ErrAttr(err))
		writeError(w, http.StatusServiceUnavailable, "temporarily unavailable")
		return
	}
	out := sessions.PollResponse{Control: res.Control}
	if res.Prompt != nil {
		wire := c.s.Wire(*res.Prompt)
		out.Prompt = &wire
	}
	writeJSON(w, out)
}

func (g *gateway) handleEvents(w http.ResponseWriter, req *http.Request) {
	c := callerFrom(req)
	var in sessions.EventsRequest
	if !decode(w, req, &in) {
		return
	}
	if len(in.Events) > maxEvents {
		writeError(w, http.StatusRequestEntityTooLarge, "too many events in one request")
		return
	}
	// Events arrive in order with no gaps, so a request can only repeat what is stored or continue right after it.
	if len(in.Events) > 0 {
		switch first, last := in.Events[0].Seq, in.Events[len(in.Events)-1].Seq; {
		case first > c.s.Events+1:
			writeError(w, http.StatusConflict, fmt.Sprintf("events must continue at sequence number %d", c.s.Events+1))
			return
		case last > maxSessionEvents:
			writeError(w, http.StatusRequestEntityTooLarge, "this session has recorded as many events as one session may")
			return
		}
	}
	// What was asked in a turn is shown from this field, so only the gateway fills it: the person's own words for
	// the turn in progress, nothing for any other key a pod may name.
	for i := range in.Events {
		if e := &in.Events[i]; e.Type == sessions.EventTurnStarted {
			e.Text = ""
			if t := c.s.Turn; t != nil && e.Turn == t.Key {
				e.Text = t.Original
			}
		}
	}
	runs, ok := eventRuns(in.Events, time.Now().UTC())
	if !ok {
		writeError(w, http.StatusBadRequest, "events need consecutive sequence numbers")
		return
	}
	g.recordArgs(c.s, runs)
	g.nameSpentTurn(c.s, runs)
	for _, run := range runs {
		if err := g.c.Record(req.Context(), c.s.ID, run); err != nil {
			logger.Error("events not recorded", logs.SessionAttr(c.s.ID), logs.ErrAttr(err))
			writeError(w, http.StatusServiceUnavailable, "temporarily unavailable")
			return
		}
	}
	g.noteTurns(req.Context(), c.s, runs)
	w.WriteHeader(http.StatusNoContent)
}

// A script calls no model, so its failure is its own even in a session with no tokens left.
func (g *gateway) nameSpentTurn(s *sessions.Session, runs [][]sessions.Event) {
	if s.Turn == nil || s.Turn.Script != nil || g.c.MayCallModel(s) {
		return
	}
	outcome := sessions.OutcomeMaxTokens
	if g.c.NoRoom(s) {
		outcome = sessions.OutcomeNoRoom
	}
	for _, run := range runs {
		for i := range run {
			if e := &run[i]; e.Type == sessions.EventTurnEnded && e.Turn == s.Turn.Key && e.Outcome == sessions.OutcomeFailed {
				e.Outcome = outcome
			}
		}
	}
}

var turnOutcomes = map[string]string{
	sessions.OutcomeSucceeded: metrics.OutcomeCompleted,
	sessions.OutcomeMaxSteps:  metrics.OutcomeMaxRounds,
	sessions.OutcomeMaxTokens: metrics.OutcomeMaxTokens,
	sessions.OutcomeNoRoom:    metrics.OutcomeNoRoom,
}

// Repeated events and further ends of a turn are not counted; the figures come from the record re-read after an upload that ends the turn.
func (g *gateway) noteTurns(ctx context.Context, s *sessions.Session, runs [][]sessions.Event) {
	if g.o.Turns == nil || s.Turn == nil {
		return
	}
	var cur *sessions.Session
	for _, run := range runs {
		for _, e := range run {
			if e.Type != sessions.EventTurnEnded || e.Turn != s.Turn.Key || e.Seq <= s.Events {
				continue
			}
			if cur == nil {
				var err error
				if cur, err = g.c.Get(ctx, s.ID); err != nil {
					logger.Warn("the turn that just ended is measured as it stood before", logs.SessionAttr(s.ID), logs.ErrAttr(err))
					cur = s
				}
			}
			if cur.Turn == nil || cur.Turn.Key != e.Turn {
				continue
			}
			if tally := cur.Turn.Tally; tally != nil && tally.Ended != 0 && tally.Ended != e.Seq {
				continue
			}
			g.o.Turns(finishedTurn(cur, e))
		}
	}
}

func finishedTurn(s *sessions.Session, e sessions.Event) metrics.Turn {
	outcome, ok := turnOutcomes[e.Outcome]
	if !ok {
		outcome = metrics.OutcomeError
	}
	st := s.TurnStats(time.Now())
	t := metrics.Turn{
		Label: firstRef(s.Ref, sessions.RefLabel), Source: s.Source, Outcome: outcome, Failed: outcome != metrics.OutcomeCompleted,
		DurationMS: st.DurationMS, FirstResponseMS: st.FirstResponseMS, ModelMS: st.ModelMS, ToolMS: st.ToolMS,
		ToolCalls: st.ToolCalls, OutputTokens: int(st.OutputTokens),
	}
	if e.Steps <= maxTurnRounds {
		t.Rounds = e.Steps
	}
	if t.Label == "" {
		t.Label = string(s.Kind)
	}
	if s.Harness != nil {
		t.Model = s.Harness.Model
	}
	return t
}

func eventRuns(events []sessions.Event, now time.Time) ([][]sessions.Event, bool) {
	var runs [][]sessions.Event
	var run []sessions.Event
	for i, e := range events {
		if e.Seq <= 0 || e.Seq > maxEventSeq || (i > 0 && e.Seq != events[i-1].Seq+1) {
			return nil, false
		}
		if !eventTypes[e.Type] {
			if len(run) > 0 {
				runs = append(runs, run)
			}
			run = nil
			continue
		}
		run = append(run, sanitizeEvent(e, now))
	}
	if len(run) > 0 {
		runs = append(runs, run)
	}
	return runs, true
}

func sanitizeEvent(e sessions.Event, now time.Time) sessions.Event {
	if e.At.IsZero() {
		e.At = now
	}
	e.At = e.At.UTC()
	e = reachedTool(e)
	e.Text = text.Truncate(strings.ToValidUTF8(e.Text, ""), maxEventText)
	e.Turn = text.OneLine(e.Turn, maxEventField)
	e.Tool = text.OneLine(e.Tool, maxEventField)
	e.CallID = text.OneLine(e.CallID, maxEventField)
	e.Steps, e.Agent = max(e.Steps, 0), max(e.Agent, 0)
	e.Withheld, e.WrapUp = false, false
	e.Args = cleanArgs(e)
	if e.Type != sessions.EventToolDone {
		e.Exit = nil
	}
	if !outcomes[e.Outcome] {
		e.Outcome = ""
		if e.Type == sessions.EventTurnEnded || e.Type == sessions.EventSubagentEnded {
			e.Outcome = sessions.OutcomeFailed
		}
	}
	return e
}

func cleanArgs(e sessions.Event) map[string]string {
	if (e.Type != sessions.EventToolCalled && e.Type != sessions.EventSubagentStarted) || len(e.Args) == 0 {
		return nil
	}
	names := slices.Sorted(maps.Keys(e.Args))
	args := make(map[string]string, min(len(names), sessions.MaxArgs))
	for _, name := range names[:min(len(names), sessions.MaxArgs)] {
		if key := text.OneLine(name, sessions.MaxArgName); key != "" {
			args[key] = text.Truncate(strings.ToValidUTF8(e.Args[name], ""), sessions.MaxArgValue)
		}
	}
	return args
}

// What a step ran is a record of the call: a gateway tool's arguments are kept as the audit log keeps them, a sensitive
// tool's not at all, and credentials are redacted in all of them.
func (g *gateway) recordArgs(s *sessions.Session, runs [][]sessions.Event) {
	var tools *toolset
	for _, run := range runs {
		for i := range run {
			e := &run[i]
			if len(e.Args) == 0 {
				continue
			}
			if name, ours := strings.CutPrefix(e.Tool, sessions.GatewayToolPrefix); ours {
				if tools == nil {
					set := g.toolset(s)
					tools = &set
				}
				if spec, ok := tools.reachable(name); ok && spec.Sensitive {
					e.Args, e.Withheld = nil, true
					continue
				}
				e.Args = g.shapedArgs(name, e.Args)
			}
			for name, value := range e.Args {
				e.Args[name] = text.Truncate(redact.Text(value), sessions.MaxArgValue)
			}
		}
	}
}

func (g *gateway) shapedArgs(tool string, args map[string]string) map[string]string {
	recorder, ok := g.o.Toolbox.(sessions.ArgRecorder)
	if !ok {
		return args
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	var shaped map[string]string
	if json.Unmarshal([]byte(recorder.RecordArgs(tool, raw)), &shaped) != nil {
		return nil
	}
	// A shape taken of a value that arrived shortened is not the value's own: its fingerprint would differ from the audit log's.
	for name, value := range shaped {
		if was := args[name]; value != was && shortened(was) {
			shaped[name] = fmt.Sprintf("<over %d chars redacted>", sessions.MaxArgValue)
		}
	}
	return shaped
}

func shortened(value string) bool {
	return strings.HasSuffix(value, text.Ellipsis) && len(value) > sessions.MaxArgValue-len(text.Ellipsis)-utf8.UTFMax
}

func endReason(in sessions.EndedRequest) (reason, detail string) {
	reason = strings.TrimSpace(in.Reason)
	if endReasons[reason] {
		return reason, text.OneLine(redact.Text(in.Detail), maxEndDetail)
	}
	detail = text.OneLine(redact.Text(in.Reason), maxEndDetail)
	if detail == "" {
		detail = text.OneLine(redact.Text(in.Detail), maxEndDetail)
	}
	return sessions.ReasonError, detail
}

func (g *gateway) handleEnded(w http.ResponseWriter, req *http.Request) {
	c := callerFrom(req)
	var in sessions.EndedRequest
	if !decode(w, req, &in) {
		return
	}
	reason, detail := endReason(in)
	err := g.c.Finish(req.Context(), c.s.ID, reason, detail)
	if err != nil && !errors.Is(err, sessions.ErrNotFound) {
		logger.Error("end of session not recorded", logs.SessionAttr(c.s.ID), logs.ErrAttr(err))
		writeError(w, http.StatusServiceUnavailable, "temporarily unavailable")
		return
	}
	logger.Info("session ended", logs.SessionAttr(c.s.ID), logs.SessionKindAttr(string(c.s.Kind)), logs.ReasonAttr(reason))
	w.WriteHeader(http.StatusNoContent)
}

func detached(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}
