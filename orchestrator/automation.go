package orchestrator

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/internal/journal"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/resultschema"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/workflows"
)

// How long an unattended session waits without work, and how long it may last at most.
const (
	UnattendedIdle     = 10 * time.Minute
	UnattendedLifetime = 90 * time.Minute
)

type unattended struct {
	Kind sessions.Kind
	// Key, when set, is held by one session at a time, and a resumed run finds the sessions of its earlier attempts by it.
	Key     string
	Source  origin.Source
	Service string
	Title   string
	Ref     map[string]string
	Viewers []string
	Skills  []string
	Model   string
	Size    harness.Size
	Steps   []workflows.Step
	// Clocked says every prompt of Steps tells the time itself.
	Clocked bool
}

// CheckService tells whoever names a service principal the access policy lacks what to do about it.
func (rt *Runtime) CheckService(name string) error {
	if _, ok := rt.Access.Service(name); !ok {
		return fmt.Errorf("no service principal %q in the access policy: add it under services, or set run_as to one that exists", name)
	}
	return nil
}

type answer struct {
	Text     string
	Err      error
	Duration time.Duration
}

const (
	maxResultTries  = 3
	maxResultNudges = 2

	readOnlyNote = "This task is read-only: tools that change anything are refused while it runs."
	resultNudge  = "You ended this task without an accepted result. Call submit_result now with your complete result, from what you have found; say in the result what you could not check."
)

func resultNote(schema json.RawMessage) string {
	var compact bytes.Buffer
	if json.Compact(&compact, schema) != nil {
		compact.Reset()
		compact.Write(schema)
	}
	return "End this task by calling submit_result with {\"result\": <your result>}, where the result is a JSON object that matches this JSON Schema:\n```json\n" +
		compact.String() + "\n```\n" + fmt.Sprintf("A result that does not match is refused with the reasons: fix them and call again with the complete result. After %d refusals the task fails. Once a result is accepted, end the task with one short line.", maxResultTries)
}

// stepText is what the session is told for one step: why the step before it failed when the run went on anyway, and the rules of its turn.
func stepText(st workflows.Step, carried string) string {
	parts := []string{st.Prompt}
	if carried != "" {
		parts = append([]string{carried}, parts...)
	}
	if st.ReadOnly {
		parts = append(parts, readOnlyNote)
	}
	if len(st.ResultSchema) > 0 {
		parts = append(parts, resultNote(st.ResultSchema))
	}
	return strings.Join(parts, "\n\n")
}

// One answer per step it ran; after a failed step only when that step lets the run go on.
func (rt *Runtime) runUnattended(ctx context.Context, job unattended) ([]answer, error) {
	if len(job.Steps) == 0 {
		return nil, errors.New("nothing to run")
	}
	principal, ok := rt.Access.Service(job.Service)
	if !ok {
		return nil, rt.CheckService(job.Service)
	}
	grant := rt.Access.Grant(ctx, principal)
	before, now := rt.runBefore(ctx, job.Key), time.Now()
	h, _ := rt.compiler.Static(harness.Request{
		Dest: job.Source, Grant: grant, Text: promptsOf(job.Steps), Now: now, Clocked: job.Clocked, Organization: rt.organization(ctx), Deployment: rt.deployment,
		Instructions: rt.catalog.Instructions(job.Source), Tools: rt.catalog.Tools(), Skills: rt.catalog.Skills(),
		Pin: &harness.Pin{Skills: job.Skills, Model: job.Model, Size: job.Size}, Previous: before,
	})
	sh := entry.SessionHarness(h)
	sh.HourCache = recurs(before, now) && llm.IsClaude(sh.Model)
	if slices.ContainsFunc(job.Steps, func(st workflows.Step) bool { return len(st.ResultSchema) > 0 }) {
		sh.Tools = append(sh.Tools, sessions.SubmitResultTool)
	}
	rt.offerSubagents(&sh, job.Steps)
	if job.Key != "" {
		if err := rt.settleEarlier(ctx, job.Key); err != nil {
			return nil, err
		}
	}
	key := func(i int) string { return "task-" + strconv.Itoa(i+1) }
	prompt := func(k, text string, st workflows.Step) sessions.Prompt {
		return sessions.Prompt{Key: k, Text: text, Original: text, Speaker: principal, ReadOnly: st.ReadOnly, Result: st.ResultSchema}
	}
	stepPrompt := func(i int, st workflows.Step, carried string) sessions.Prompt {
		if st.Script == "" {
			p := prompt(key(i), stepText(st, carried), st)
			p.Subagents = rt.subagentsOf(st)
			return p
		}
		p := prompt(key(i), "Runs the script of task "+cmp.Or(st.Name, key(i))+".", st)
		p.Script = &sessions.Script{Body: st.Script, Inputs: st.Inputs, TimeoutSeconds: int(st.Timeout / time.Second), Previous: carried}
		return p
	}
	first := stepPrompt(0, job.Steps[0], "")
	s, created, err := rt.Sessions.Open(ctx, sessions.Spec{
		Kind: job.Kind, Key: job.Key, Source: job.Source, Opener: principal, Ceiling: grant, Title: job.Title, Ref: job.Ref, Viewers: job.Viewers,
		Harness: &sh, First: &first, IdleTimeout: UnattendedIdle, MaxLifetime: UnattendedLifetime,
	})
	if err != nil {
		if errors.Is(err, sessions.ErrCapacity) {
			return nil, fmt.Errorf("%w: %w", sessions.ErrInterrupted, err)
		}
		return nil, err
	}
	if !created {
		return nil, fmt.Errorf("%w: session %s of another run still holds %s", sessions.ErrInterrupted, s.ID, job.Key)
	}
	defer func() {
		_ = rt.Sessions.Close(context.WithoutCancel(ctx), s.ID, sessions.ReasonCompleted)
	}()
	var answers []answer
	carried := ""
	for i, st := range job.Steps {
		started := time.Now()
		if i > 0 {
			if _, err := rt.Sessions.Deliver(ctx, s.ID, stepPrompt(i, st, carried)); err != nil {
				return answers, rt.runError(ctx, s.ID, err)
			}
		}
		a, err := rt.runStep(ctx, s.ID, i, key(i), st, prompt)
		if err != nil {
			return answers, err
		}
		a.Duration = time.Since(started)
		answers = append(answers, a)
		carried = ""
		if a.Err != nil {
			if !st.ContinueOnError {
				return answers, nil
			}
			name := st.Name
			if name == "" {
				name = key(i)
			}
			carried = fmt.Sprintf("The previous task, %s, did not finish: %s.", name, strings.TrimSuffix(a.Err.Error(), "."))
		}
	}
	return answers, nil
}

const (
	// Far enough back for a workflow that runs once a week.
	runBeforeDays = 8
	// An attempt that was cut short used nothing, so the ones before it are asked as well.
	runsBefore    = 3
	runBeforeWait = 5 * time.Second
	// The provider keeps what a run asks it to for an hour. Five minutes short of that leave the pod of the next run
	// the time to start before its first call.
	hourCacheReach = 55 * time.Minute
)

// runBefore carries only when the run before this one began and what it used: its tools are listed again, and nothing else follows from it.
func (rt *Runtime) runBefore(ctx context.Context, key string) *harness.Previous {
	if key == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, runBeforeWait)
	defer cancel()
	runs, err := rt.Sessions.Newest(ctx, runBeforeDays, runsBefore, func(s sessions.Summary) bool { return s.Key == key })
	if err != nil || len(runs) == 0 {
		return nil
	}
	before := &harness.Previous{}
	for _, run := range runs {
		if run.CreatedAt.After(before.Began) {
			before.Began = run.CreatedAt
		}
	}
	for _, run := range runs {
		if s, err := rt.Sessions.Get(ctx, run.ID); err == nil && len(s.Used.Read) > 0 {
			before.Integrations = s.Used.Read
			break
		}
	}
	return before
}

// A run that follows the one before it closely is taken for one of a series, in which each reads what the one before had the provider keep.
func recurs(before *harness.Previous, now time.Time) bool {
	return before != nil && !before.Began.IsZero() && now.Sub(before.Began) < hourCacheReach
}

func promptsOf(steps []workflows.Step) string {
	out := make([]string, len(steps))
	for i, st := range steps {
		out[i] = st.Prompt
	}
	return strings.Join(out, "\n\n")
}

func (rt *Runtime) subagentsOf(st workflows.Step) *sessions.Subagents {
	n := min(st.Subagents, rt.Sessions.Config().MaxSubagents)
	if n < 1 {
		return nil
	}
	return &sessions.Subagents{AtOnce: n, TimeoutSeconds: int(st.Timeout / time.Second)}
}

func (rt *Runtime) offerSubagents(h *sessions.Harness, steps []workflows.Step) {
	most := rt.Sessions.Config().MaxSubagents
	for _, st := range steps {
		h.Subagents = h.Subagents || rt.subagentsOf(st) != nil
		switch {
		case st.Subagents <= most:
		case most == 0:
			h.Notes = append(h.Notes, fmt.Sprintf("The task %s runs without subagents: they are off in this deployment.", st.Name))
		default:
			h.Notes = append(h.Notes, fmt.Sprintf("The task %s runs %d subagents at once in place of %d: this deployment allows no more.", st.Name, most, st.Subagents))
		}
	}
}

// runStep waits for one step's turn and, for a step that ends with a result, reminds the session until a result is accepted or the reminders run out.
func (rt *Runtime) runStep(ctx context.Context, id string, i int, k string, st workflows.Step, prompt func(string, string, workflows.Step) sessions.Prompt) (answer, error) {
	wait := ctx
	if st.Script == "" && st.Timeout > 0 {
		var cancel context.CancelFunc
		wait, cancel = context.WithTimeoutCause(ctx, st.Timeout, errStepTimeout)
		defer cancel()
	}
	overdue := answer{Err: fmt.Errorf("task %d ran past its timeout of %s and was stopped", i+1, st.Timeout)}
	timedOut := func() bool { return ctx.Err() == nil && errors.Is(context.Cause(wait), errStepTimeout) }
	turns := []string{k}
	for {
		turn := turns[len(turns)-1]
		ev, err := rt.Sessions.Wait(wait, id, turn)
		if err != nil && timedOut() {
			if err := rt.stopTurn(ctx, id, turn); err != nil {
				return answer{}, rt.runError(ctx, id, err)
			}
			return overdue, nil
		}
		if err != nil {
			return answer{}, rt.runError(ctx, id, err)
		}
		if ev.Outcome != sessions.OutcomeSucceeded {
			reason := rt.lastNote(ctx, id, turn)
			if reason == "" {
				reason = strings.TrimSpace(ev.Text)
			}
			return answer{Err: fmt.Errorf("task %d ended as %s: %s", i+1, ev.Outcome, text.Truncate(reason, 500))}, nil
		}
		result := ev.Text
		if ev.Withheld {
			result = sessions.WithheldResult
		}
		if len(st.ResultSchema) == 0 {
			return answer{Text: result}, nil
		}
		switch rt.resultState(ctx, id, turns) {
		case sessions.ResultAccepted:
			return answer{Text: result}, nil
		case sessions.ResultRefused:
			return answer{Err: fmt.Errorf("task %d: its result was refused %d times", i+1, maxResultTries)}, nil
		}
		if len(turns) > maxResultNudges {
			return answer{Err: fmt.Errorf("task %d ended without an accepted result", i+1)}, nil
		}
		if timedOut() {
			return overdue, nil
		}
		next := k + "-again-" + strconv.Itoa(len(turns))
		if _, err := rt.Sessions.Deliver(ctx, id, prompt(next, resultNudge, st)); err != nil {
			return answer{}, rt.runError(ctx, id, err)
		}
		turns = append(turns, next)
	}
}

var errStepTimeout = errors.New("the task ran past its timeout")

const (
	stopGrace = 2 * time.Minute
	stopRetry = 10 * time.Second
)

// stopTurn asks the session to stop a turn until the turn has ended: one still queued at the deadline is stopped once it starts.
func (rt *Runtime) stopTurn(ctx context.Context, id, turn string) error {
	ctx, cancel := context.WithTimeout(ctx, stopGrace)
	defer cancel()
	for {
		if _, err := rt.Sessions.Stop(ctx, id); err != nil {
			return err
		}
		wctx, wcancel := context.WithTimeout(ctx, stopRetry)
		_, err := rt.Sessions.Wait(wctx, id, turn)
		wcancel()
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return fmt.Errorf("task turn %s did not stop within %s of its timeout", turn, stopGrace)
		case !errors.Is(err, context.DeadlineExceeded):
			return err
		}
	}
}

// resultState is how the result submissions of a step's turns went: accepted, refused, or "" when none was accepted yet.
func (rt *Runtime) resultState(ctx context.Context, id string, turns []string) string {
	s, err := rt.Sessions.Get(context.WithoutCancel(ctx), id)
	if err != nil {
		return ""
	}
	for _, t := range turns {
		if s.Marks[sessions.ResultMark(t)] == sessions.ResultAccepted {
			return sessions.ResultAccepted
		}
	}
	return s.Marks[sessions.ResultMark(turns[len(turns)-1])]
}

var submitResultSpec = sessions.Tool{
	Name:        sessions.SubmitResultTool,
	Description: "End a task that asks for a structured result. The result must match the JSON Schema in the task's instructions. A result that does not is refused with the reasons, and nothing of it is kept: call again with the complete, corrected result. Only an accepted result counts.",
	Schema:      json.RawMessage(`{"type":"object","properties":{"result":{"type":"object","description":"The task's result, matching the JSON Schema in its instructions."}},"required":["result"]}`),
}

var sessionUsageSpec = sessions.Tool{
	Name:        "session_usage",
	Description: "What this session has spent so far: its model calls, tool calls and tokens, and their cost at the prices of arbetern's Usage page. Call it when a message or report says what the run cost.",
	Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
}

// WorkflowHooks give every workflow session git and the tool that reports its spend, and runs whose steps end with a result the tool that checks it.
func (rt *Runtime) WorkflowHooks() sessions.Hooks {
	return sessions.Hooks{
		Git: rt.Sessions.ConversationGit(rt.Access),
		Tools: func(s *sessions.Session) []sessions.Tool {
			tools := []sessions.Tool{sessionUsageSpec}
			if s.Harness != nil && slices.Contains(s.Harness.Tools, sessions.SubmitResultTool) {
				tools = append(tools, submitResultSpec)
			}
			return tools
		},
		Call: func(ctx context.Context, s *sessions.Session, name string, args json.RawMessage) (string, bool, bool) {
			switch name {
			case sessions.SubmitResultTool:
				return rt.submitResult(ctx, s, args)
			case sessionUsageSpec.Name:
				return usageText(s), false, true
			}
			return "", false, false
		},
	}
}

func usageText(s *sessions.Session) string {
	u := s.Usage
	cost := "$" + text.Commify(u.CostUSD) + ", at the prices of arbetern's Usage page"
	switch {
	case u.Unpriced > 0 && u.Unpriced >= u.Requests:
		cost = "unknown: no price is known for its model"
	case u.Unpriced > 0:
		cost = fmt.Sprintf("at least %s; %d of the model calls were to a model with no price", cost, u.Unpriced)
	}
	return fmt.Sprintf("This session so far:\nModel calls: %d\nTool calls: %d\nCost: %s\nTokens: %d input, %d output, %d cache reads, %d cache writes",
		u.Requests, s.ToolCalls, cost, u.Input, u.Output, u.CacheRead, u.CacheWrite)
}

func (rt *Runtime) submitResult(ctx context.Context, s *sessions.Session, args json.RawMessage) (string, bool, bool) {
	if s.Turn == nil || len(s.Turn.Result) == 0 {
		return "This task takes no result: finish it in text.", true, true
	}
	mark := sessions.ResultMark(s.Turn.Key)
	switch s.Marks[mark] {
	case sessions.ResultAccepted:
		return "A result for this task was already accepted. End the task.", false, true
	case sessions.ResultRefused:
		return fmt.Sprintf("This task has failed: its result was refused %d times. End the task.", maxResultTries), true, true
	}
	schema, err := resultschema.Compile(s.Turn.Result)
	if err != nil {
		return "This task's result schema cannot be used, so no result can be accepted: " + err.Error(), true, true
	}
	problems := []string{`send the result as {"result": {...}}`}
	var in struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(args, &in) == nil && len(in.Result) > 0 {
		problems = schema.Check(in.Result)
	}
	if len(problems) == 0 {
		if err := rt.Sessions.Mark(ctx, s.ID, mark, sessions.ResultAccepted); err != nil {
			logger.Error("an accepted result was not recorded", logs.SessionAttr(s.ID), logs.ErrAttr(err))
			return "The result passed but could not be recorded. Call submit_result again with the same result.", true, true
		}
		return "Result accepted. End the task with one short line.", false, true
	}
	tries, _ := strconv.Atoi(s.Marks[mark])
	tries++
	value, head, tail := strconv.Itoa(tries), fmt.Sprintf("Result refused (try %d of %d); nothing of it was kept:", tries, maxResultTries), "Fix every point and call submit_result again with the complete result."
	if tries >= maxResultTries {
		value, head, tail = sessions.ResultRefused, fmt.Sprintf("Result refused %d times, so this task has failed:", tries), "End the task."
	}
	if err := rt.Sessions.Mark(ctx, s.ID, mark, value); err != nil {
		logger.Error("a refused result was not recorded", logs.SessionAttr(s.ID), logs.ErrAttr(err))
	}
	return head + "\n- " + strings.Join(problems, "\n- ") + "\n" + tail, true, true
}

func (rt *Runtime) lastNote(ctx context.Context, id, turn string) string {
	events, err := rt.Sessions.Events(context.WithoutCancel(ctx), id, 0)
	if err != nil {
		return ""
	}
	for i := len(events) - 1; i >= 0; i-- {
		if e := events[i]; e.Type == sessions.EventNote && e.Turn == turn && e.Agent == 0 {
			return strings.TrimSpace(e.Text)
		}
	}
	return ""
}

// A run cut short after it had already written is reported, not repeated; an earlier session still open is closed before
// a new one starts, so it cannot write afterwards.
func (rt *Runtime) settleEarlier(ctx context.Context, key string) error {
	since, resumed := journal.Resumed(ctx)
	changed := func(s *sessions.Session) error {
		return fmt.Errorf("%w: an earlier attempt of this run had already made changes (session %s), so it is not repeated", sessions.ErrInterrupted, s.ID)
	}
	open, err := rt.Sessions.Find(ctx, key)
	if err != nil {
		return err
	}
	if open != nil {
		if resumed && !open.CreatedAt.Before(since) && len(open.Used.Write) > 0 {
			return changed(open)
		}
		if err := rt.Sessions.Close(ctx, open.ID, sessions.ReasonStopped); err != nil {
			return err
		}
	}
	if !resumed {
		return nil
	}
	earlier, err := rt.Sessions.Held(ctx, key, since)
	if err != nil {
		return err
	}
	for _, s := range earlier {
		if len(s.Used.Write) > 0 {
			return changed(s)
		}
	}
	return nil
}

// runError marks a run that died with its pod as interrupted, so it is not counted as a failure of the work.
func (rt *Runtime) runError(ctx context.Context, id string, err error) error {
	s, gerr := rt.Sessions.Get(context.WithoutCancel(ctx), id)
	if gerr == nil && s.Interrupted() {
		return fmt.Errorf("%w: %s %s", sessions.ErrInterrupted, s.Reason, s.Detail)
	}
	return err
}

// Workflows runs the ticks of workflows as sessions.
func (rt *Runtime) Workflows() workflows.Executor { return workflowRuns{rt} }

type workflowRuns struct{ rt *Runtime }

const workflowKeyPrefix = "workflow:"

func (e workflowRuns) Run(ctx context.Context, w *workflows.Workflow, item string, steps []workflows.Step) ([]workflows.Outcome, error) {
	name := w.ShortName
	if name == "" {
		name = w.Name
	}
	ref := map[string]string{sessions.RefWorkflow: w.ID, sessions.RefWorkflowName: name, sessions.RefLabel: w.Label}
	if w.Items != nil && item != "" {
		ref[sessions.RefItemSource], ref[sessions.RefItem] = w.Items.Source, item
	}
	answers, err := e.rt.runUnattended(ctx, unattended{
		Kind: sessions.KindWorkflow, Key: workflowKeyPrefix + w.Label + "/" + w.ID, Source: origin.Workflow, Service: w.ServiceName(), Title: name,
		Model: w.Model, Size: harness.Size(w.Size), Skills: w.Skills, Steps: steps, Clocked: true, Ref: ref,
	})
	out := make([]workflows.Outcome, len(answers))
	for i, a := range answers {
		out[i] = workflows.Outcome{Result: a.Text, Err: a.Err, Duration: a.Duration}
	}
	if errors.Is(err, sessions.ErrInterrupted) {
		err = fmt.Errorf("%w: %w", workflows.ErrInterrupted, err)
	}
	return out, err
}

// Dashboards renders the prompts of dashboards in sessions.
func (rt *Runtime) Dashboards() dashboards.PromptRenderer { return dashboardRuns{rt} }

type dashboardRuns struct{ rt *Runtime }

var _ dashboards.PromptRenderer = dashboardRuns{}

func (e dashboardRuns) RenderPrompt(ctx context.Context, d *dashboards.Dashboard, prompt string) (string, error) {
	answers, err := e.rt.runUnattended(ctx, unattended{
		Kind: sessions.KindDashboard, Source: origin.Dashboard, Service: d.ServiceName(), Title: d.Name, Skills: d.Skills, Steps: []workflows.Step{{Prompt: prompt}},
		Ref: map[string]string{sessions.RefWorkflow: d.ID, sessions.RefWorkflowName: d.Name, sessions.RefLabel: d.Label}, Viewers: d.Viewers,
	})
	if err != nil {
		return "", err
	}
	return answers[0].Text, answers[0].Err
}
