// Package sessions runs every request as an opencode session: one record in the state bucket, one mailbox, one pod.
package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/mcpserver"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/toolcall"
)

// Kind says what a session serves.
type Kind string

const (
	KindThread    Kind = "thread"
	KindConsole   Kind = "console"
	KindWorkflow  Kind = "workflow"
	KindDashboard Kind = "dashboard"
	KindProject   Kind = "project"
)

// WithheldResult stands in for an answer kept out of the store because its session read a sensitive integration.
const WithheldResult = "(Not kept: this answer used data from a sensitive integration.)"

// Ref keys naming what a session runs for; a dashboard goes by the workflow keys.
const (
	RefLabel        = "label"
	RefWorkflow     = "workflow"
	RefWorkflowName = "workflow_name"
	RefProject      = "project"
	RefProjectName  = "project_name"
	RefTask         = "task"
	RefRound        = "round"
)

// Ref keys naming the one item of a source a workflow run works on; the gateway refuses its writes to any other item of that source.
const (
	RefItemSource = "item_source"
	RefItem       = "item"
)

// State is where a session is in its life.
type State string

const (
	Starting State = "starting"
	Live     State = "live"
	Done     State = "done"
	Failed   State = "failed"
)

// Open reports whether the session can still take prompts.
func (s State) Open() bool { return s == Starting || s == Live }

// Size picks the pod a session runs in.
type Size string

const (
	SizeLight Size = "light"
	SizeCode  Size = "code"
)

// Reasons a session ends with; the Interrupted ones are infrastructure failures, not failures of the work.
const (
	ReasonStopped     = "stopped"
	ReasonIdle        = "idle"
	ReasonLifetime    = "lifetime"
	ReasonMaxTokens   = "max_tokens"
	ReasonNoRoom      = "no_room"
	ReasonCompleted   = "completed"
	ReasonError       = "error"
	ReasonNotStarted  = "interrupted:not_started"
	ReasonPodLost     = "interrupted:pod_lost"
	ReasonTerminated  = "interrupted:terminated"
	interruptedPrefix = "interrupted:"
)

var (
	ErrNotFound = errors.New("session not found")
	ErrClosed   = errors.New("session is closed")
	ErrCapacity = errors.New("no session capacity")
	ErrToken    = errors.New("invalid session token")
	// ErrUncovered refuses a request whose sender lacks access the session takes.
	ErrUncovered = errors.New("the session holds what its sender has no access to")
	// ErrInterrupted marks a run that ended for a reason outside the work itself: no pod, a lost pod, a terminated pod.
	ErrInterrupted = errors.New("session was interrupted")
)

// Skill is one skill delivered with a harness.
type Skill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
}

// Harness is what a session is given to work with; the gateway enforces Tools, Model and Effort whatever the pod does.
type Harness struct {
	Instructions string   `json:"instructions"`
	Context      string   `json:"context,omitempty"`
	Brief        string   `json:"brief,omitempty"`
	Skills       []Skill  `json:"skills,omitempty"`
	Tools        []string `json:"tools"`
	OnRequest    []string `json:"on_request,omitempty"` // tools left out of Tools; the session reaches them through FindToolsTool and CallToolTool
	Model        string   `json:"model"`
	ModelName    string   `json:"model_name,omitempty"`
	ModelSource  string   `json:"model_source,omitempty"`
	API          string   `json:"api,omitempty"`   // empty in a record from before models had one: the Messages API
	Level        int      `json:"level,omitempty"` // how hard the opening request was taken for, from 1 to 3
	Effort       string   `json:"effort,omitempty"`
	MaxContext   int      `json:"max_context,omitempty"` // with MaxOutput, the model's token limits; zero leaves the session engine its own
	MaxOutput    int      `json:"max_output,omitempty"`
	LongPrompt   int      `json:"long_prompt,omitempty"` // the prompt length above which the model's tokens cost more; zero when none does
	Size         Size     `json:"size"`
	Subagents    bool     `json:"subagents,omitempty"` // a turn of the session may run some; its Prompt says how many
	Source       string   `json:"source,omitempty"`
	Notes        []string `json:"notes,omitempty"`
	// HourCache has the gateway ask the provider to keep the instructions and tools for an hour: the same work asks for them again by then.
	HourCache bool `json:"hour_cache,omitempty"`
}

// Block is one named piece of text.
type Block struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Inference is one model call made for a session outside its pod, such as planning its harness or rewriting a prompt.
type Inference struct {
	ID      string    `json:"id,omitempty"`
	At      time.Time `json:"at"`
	Task    string    `json:"task"`
	Prompt  string    `json:"prompt,omitempty"`
	Outcome string    `json:"outcome"`
	Detail  string    `json:"detail,omitempty"`
	// Applied is false when the session went ahead before the call's result reached it.
	Applied      bool    `json:"applied"`
	Sent         bool    `json:"sent"`
	Rewritten    bool    `json:"rewritten,omitempty"`
	Model        string  `json:"model,omitempty"`
	TookMS       int64   `json:"took_ms"`
	Read         int     `json:"read,omitempty"`
	Cached       int     `json:"cached,omitempty"`
	Wrote        int     `json:"wrote,omitempty"`
	Instructions string  `json:"instructions,omitempty"`
	Input        []Block `json:"input,omitempty"`
	Answer       string  `json:"answer,omitempty"`
	Delivered    string  `json:"delivered,omitempty"`
	Withheld     bool    `json:"withheld,omitempty"`
}

func (in Inference) withheld() Inference {
	in.Input = slices.Clone(in.Input)
	for i := range in.Input {
		in.Input[i].Text = ""
	}
	in.Answer, in.Delivered, in.Withheld = "", "", true
	return in
}

// Prompt is one message waiting for, or given to, a session. Key is unique within the session.
type Prompt struct {
	Key       string           `json:"key"`
	Text      string           `json:"text"`
	Original  string           `json:"original,omitempty"`
	Speaker   access.Principal `json:"speaker"`
	MessageTS string           `json:"message_ts,omitempty"`
	At        time.Time        `json:"at"`
	// ReadOnly refuses every tool that writes while this prompt is the turn in progress.
	ReadOnly bool `json:"read_only,omitempty"`
	// Result is the JSON Schema of the result this turn submits; see SubmitResultTool.
	Result json.RawMessage `json:"result,omitempty"`
	// Script, when set, is what the pod runs for this turn instead of giving Text to the model.
	Script *Script `json:"script,omitempty"`
	// Subagents, when set, lets this turn run parts of its work side by side.
	Subagents *Subagents `json:"subagents,omitempty"`
	// WrapUp marks the turn arbetern asks for itself once a session is out of tokens, so its work is saved and reported.
	WrapUp bool `json:"wrap_up,omitempty"`
	// Tally is kept only while the prompt is the turn in progress.
	Tally *Tally `json:"tally,omitempty"`
}

// SubmitResultTool is the tool a turn with a Result schema ends with.
const SubmitResultTool = "submit_result"

// The tools a session with tools on request has for them: one describes them, the other calls one.
const (
	FindToolsTool = toolcall.FindTool
	CallToolTool  = toolcall.CallTool
)

// ResultMark names the session mark that records how a turn's result submissions went.
func ResultMark(turn string) string { return "result:" + turn }

// Values of a turn's ResultMark: accepted, or refused after the given number of tries.
const (
	ResultAccepted = "accepted"
	ResultRefused  = "refused"
)

// Usage is what a session has spent at the model.
type Usage struct {
	Requests   int64 `json:"requests,omitempty"`
	Input      int64 `json:"input,omitempty"`
	Output     int64 `json:"output,omitempty"`
	CacheRead  int64 `json:"cache_read,omitempty"`
	CacheWrite int64 `json:"cache_write,omitempty"`
	// CacheWriteHour is the part of CacheWrite the provider keeps for an hour.
	CacheWriteHour int64 `json:"cache_write_hour,omitempty"`
	ModelMS        int64 `json:"model_ms,omitempty"`
	// CostUSD is priced as each request is made; Unpriced counts the requests whose model had no price, which it leaves out.
	CostUSD  float64 `json:"cost_usd,omitempty"`
	Unpriced int64   `json:"unpriced,omitempty"`
}

// Total is every token counted.
func (u Usage) Total() int64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }

const maxRunningTools = 32

// Tally is what the turn in progress adds up for the performance series; its times come from the pod, so they feed nothing else.
type Tally struct {
	Usage     Usage     `json:"usage"`
	StartedAt time.Time `json:"started_at,omitzero"`
	FirstAt   time.Time `json:"first_at,omitzero"`
	ToolCalls int       `json:"tool_calls,omitempty"`
	ToolMS    int64     `json:"tool_ms,omitempty"`
	// Running are the calls still open; tool time runs while any is, so calls that overlap are not counted twice.
	Running   []string  `json:"running,omitempty"`
	RunningAt time.Time `json:"running_at,omitzero"`
	Ended     int64     `json:"ended,omitempty"`
}

func (t *Tally) add(e Event, limit time.Duration) {
	if t.Ended != 0 {
		return
	}
	switch e.Type {
	case EventTurnStarted:
		if t.StartedAt.IsZero() {
			t.StartedAt = e.At
		}
	case EventText:
		t.first(e.At)
	case EventToolCalled:
		t.first(e.At)
		t.ToolCalls++
		if e.CallID == "" || len(t.Running) >= maxRunningTools || slices.Contains(t.Running, e.CallID) {
			return
		}
		if len(t.Running) == 0 {
			t.RunningAt = e.At
		}
		t.Running = append(t.Running, e.CallID)
	case EventToolDone:
		if i := slices.Index(t.Running, e.CallID); i >= 0 {
			t.Running = slices.Delete(t.Running, i, i+1)
			if len(t.Running) == 0 {
				t.ToolMS += spanMS(t.RunningAt, e.At, limit)
			}
		}
	case EventTurnEnded:
		t.Ended = e.Seq
		if len(t.Running) > 0 {
			t.ToolMS += spanMS(t.RunningAt, e.At, limit)
			t.Running = nil
		}
	}
}

func (t *Tally) first(at time.Time) {
	if t.FirstAt.IsZero() {
		t.FirstAt = at
	}
}

func spanMS(from, to time.Time, limit time.Duration) int64 {
	d := to.Sub(from)
	if from.IsZero() || d < 0 || d > limit {
		return 0
	}
	return d.Milliseconds()
}

// TurnStats are the performance figures of the turn in progress.
type TurnStats struct {
	DurationMS, FirstResponseMS, ModelMS, ToolMS, OutputTokens int64
	ToolCalls                                                  int
}

// TurnStats measures the turn in progress at now; a turn taken before tallies were kept has its duration only.
func (s *Session) TurnStats(now time.Time) TurnStats {
	if s.Turn == nil {
		return TurnStats{}
	}
	st := TurnStats{DurationMS: max(now.Sub(s.turnStart()).Milliseconds(), 0)}
	t := s.Turn.Tally
	if t == nil {
		return st
	}
	if first := t.FirstAt.Sub(t.StartedAt).Milliseconds(); !t.StartedAt.IsZero() && !t.FirstAt.IsZero() && first > 0 && first <= st.DurationMS {
		st.FirstResponseMS = first
	}
	st.ToolMS = min(t.ToolMS, st.DurationMS)
	st.ModelMS = max(s.Usage.ModelMS-t.Usage.ModelMS, 0)
	st.OutputTokens = max(s.Usage.Output-t.Usage.Output, 0)
	st.ToolCalls = t.ToolCalls
	return st
}

func (s *Session) turnStart() time.Time {
	// The first prompt of a session opened before Open stamped it carries no time of its own.
	if s.Turn.At.IsZero() {
		return s.CreatedAt
	}
	return s.Turn.At
}

// GatewayToolPrefix opens the name an event gives a tool the gateway serves.
const GatewayToolPrefix = "arbetern_"

// Limits on the arguments an event keeps of a tool call.
const (
	MaxArgs     = 16
	MaxArgName  = 64
	MaxArgValue = 2000
)

// Event types a supervisor reports.
const (
	EventTurnStarted = "turn.started"
	EventText        = "text"
	EventToolCalled  = "tool.called"
	EventToolDone    = "tool.done"
	EventNote        = "note"
	EventTurnEnded   = "turn.ended"
	// A subagent's start carries its name as Text and its prompt in Args; its end carries its answer as Text.
	EventSubagentStarted = "subagent.started"
	EventSubagentEnded   = "subagent.ended"
)

// Outcomes of a turn.
const (
	OutcomeSucceeded   = "succeeded"
	OutcomeFailed      = "failed"
	OutcomeInterrupted = "interrupted"
	OutcomeMaxSteps    = "max_steps"
	// OutcomeMaxTokens and OutcomeNoRoom are named by the gateway: a pod only learns that the model refused it.
	OutcomeMaxTokens = "max_tokens"
	OutcomeNoRoom    = "no_room"
)

// Event is one thing that happened in a session, in arbetern's own schema.
type Event struct {
	Seq     int64     `json:"seq"`
	At      time.Time `json:"at"`
	Type    string    `json:"type"`
	Turn    string    `json:"turn,omitempty"`
	Text    string    `json:"text,omitempty"`
	Tool    string    `json:"tool,omitempty"`
	CallID  string    `json:"call_id,omitempty"`
	Failed  bool      `json:"failed,omitempty"`
	Outcome string    `json:"outcome,omitempty"`
	Steps   int       `json:"steps,omitempty"`
	// Agent numbers the subagent of the turn an event belongs to, from 1; zero is the session's own conversation.
	Agent int `json:"agent,omitempty"`
	// By and ByID name who a turn runs for, on the event that starts it.
	By   string `json:"by,omitempty"`
	ByID string `json:"by_id,omitempty"`
	// WrapUp marks the start of a wrap-up, which nobody asked for but arbetern.
	WrapUp bool `json:"wrap_up,omitempty"`
	// Args is what a tool was called with, each value as text; Exit is the exit status of a command that ran.
	Args map[string]string `json:"args,omitempty"`
	Exit *int              `json:"exit,omitempty"`
	// Withheld marks an event stored without its text or arguments because its session had read sensitive data.
	Withheld bool `json:"withheld,omitempty"`
}

// Withhold returns copies of events without their text and arguments; a turn keeps the prompt it started with, which is the person's own.
func Withhold(events []Event) []Event {
	out := slices.Clone(events)
	for i := range out {
		e := &out[i]
		if e.Type != EventTurnStarted && (e.Text != "" || len(e.Args) > 0) {
			e.Text, e.Args, e.Withheld = "", nil, true
		}
	}
	return out
}

type relayClaim struct {
	Seq int64     `json:"seq"`
	By  string    `json:"by"`
	At  time.Time `json:"at"`
}

// Session is the stored record of one session.
type Session struct {
	ID      string           `json:"id"`
	Kind    Kind             `json:"kind"`
	Key     string           `json:"key,omitempty"`
	Source  origin.Source    `json:"source"`
	Opener  access.Principal `json:"opener"`
	Ceiling access.Grant     `json:"ceiling"`
	Used    access.Grant     `json:"used"`
	// Sensitive lists the sensitive integrations the session has read from; it only grows.
	Sensitive   []string          `json:"sensitive,omitempty"`
	Channel     string            `json:"channel,omitempty"`
	ThreadTS    string            `json:"thread_ts,omitempty"`
	Title       string            `json:"title,omitempty"`
	Ref         map[string]string `json:"ref,omitempty"`
	Viewers     []string          `json:"viewers,omitempty"`
	Share       []ShareEntry      `json:"share,omitempty"`
	Marks       map[string]string `json:"marks,omitempty"`
	Harness     *Harness          `json:"harness,omitempty"`
	State       State             `json:"state"`
	Reason      string            `json:"reason,omitempty"`
	Detail      string            `json:"detail,omitempty"`
	TokenHash   string            `json:"token_hash,omitempty"`
	Runner      string            `json:"runner,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	CheckedInAt time.Time         `json:"checked_in_at,omitzero"`
	ActiveAt    time.Time         `json:"active_at"`
	SeenAt      time.Time         `json:"seen_at,omitzero"`
	EndedAt     time.Time         `json:"ended_at,omitzero"`
	ClosingAt   time.Time         `json:"closing_at,omitzero"`
	StartBy     time.Time         `json:"start_by"`
	HarnessBy   time.Time         `json:"harness_by,omitzero"`
	ExpiresAt   time.Time         `json:"expires_at"`
	IdleSeconds int               `json:"idle_seconds"`
	MaxSteps    int               `json:"max_steps,omitempty"`
	Pending     []Prompt          `json:"pending,omitempty"`
	Turn        *Prompt           `json:"turn,omitempty"`
	LastSpeaker *access.Principal `json:"last_speaker,omitempty"`
	Seen        []string          `json:"seen,omitempty"`
	Stop        string            `json:"stop,omitempty"`
	Events      int64             `json:"events"`
	Relayed     int64             `json:"relayed"`
	Relaying    *relayClaim       `json:"relaying,omitempty"`
	Turns       int               `json:"turns"`
	Usage       Usage             `json:"usage"`
	// Fixed is about how many tokens of every model call are instructions and tool definitions, as the first call showed.
	Fixed int64 `json:"fixed_tokens,omitempty"`
	// Summaries is how many times a conversation of the session grew long and went on from a summary.
	Summaries  int64 `json:"summaries,omitempty"`
	ToolCalls  int64 `json:"tool_calls,omitempty"`
	Inferences int   `json:"inferences,omitempty"`
	// Attachments are the files the session handed over, in the order it did.
	Attachments []Attachment `json:"attachments,omitempty"`
	// Posts are the Slack threads the session wrote in besides the one it answers in.
	Posts []Post `json:"posts,omitempty"`
	// DrawsOn are the sessions whose work this one was shown.
	DrawsOn []string `json:"draws_on,omitempty"`
	// Shown is what the sessions whose work this one was shown had used, which anybody else who sees this one must hold as well.
	Shown access.Grant `json:"shown,omitzero"`
	// NoShare is set once the session was shown a private one that is not its opener's own, so it cannot be shared any more.
	NoShare bool `json:"no_share,omitempty"`
	// OffPlans is set once the session was shown what a session that may not use a person's own plan wrote or did.
	OffPlans bool `json:"off_plans,omitempty"`
}

// MayReadSensitive reports whether the session may call sensitive integrations: only one whose answer is not read back from the store may.
func (s *Session) MayReadSensitive() bool {
	switch s.Kind {
	case KindThread, KindWorkflow, KindProject:
		return true
	case KindConsole:
		return s.Opener.Kind == access.Key
	}
	return false
}

// Withholds reports whether the session has read sensitive data, so its events are stored without their text.
func (s *Session) Withholds() bool { return len(s.Sensitive) > 0 }

// MayUsePlans reports whether what is in the session may go to a provider of a person's own, as a call or to their client: not once sensitive data may be in it.
func (s *Session) MayUsePlans() bool { return !s.Withholds() && !s.OffPlans }

// Interrupted reports whether the session ended for a reason outside the work itself.
func (s *Session) Interrupted() bool {
	return len(s.Reason) > len(interruptedPrefix) && s.Reason[:len(interruptedPrefix)] == interruptedPrefix
}

// Speaker is who the turn in progress runs for; between turns it stays the last speaker, so a pod cannot become its opener by ending a turn.
func (s *Session) Speaker() access.Principal {
	switch {
	case s.Turn != nil && !s.Turn.Speaker.IsZero():
		return s.Turn.Speaker
	case s.LastSpeaker != nil && !s.LastSpeaker.IsZero():
		return *s.LastSpeaker
	}
	return s.Opener
}

// Serving reports whether the session's token still reaches the model, the tools and git.
func (s *Session) Serving(now time.Time) bool {
	return s.State == Live && s.ClosingAt.IsZero() && (s.ExpiresAt.IsZero() || now.Before(s.ExpiresAt))
}

// Tool is one extra tool a kind of session serves besides the integration tools.
type Tool = mcpserver.Tool

// GitScope says which repositories a session may read and where it may push.
type GitScope struct {
	Owner string
	Read  func(owner, repo string) bool
	// Push decides one branch update; created is true when the push creates the branch.
	Push func(owner, repo, branch string, created bool) error
	// UnrecordedPush keeps a push out of what the session has used, so that seeing it takes no write access.
	UnrecordedPush bool
	// Created records a branch a push created, once the git host shows it at the pushed commit; nil records nothing.
	Created  func(ctx context.Context, owner, repo, branch string) error
	Disabled bool
}

// Hooks adapt one kind of session to its owner. Every field is optional.
type Hooks struct {
	// Event runs at least once for every stored event, on the replica that received it.
	Event func(ctx context.Context, s *Session, e Event)
	// Ended runs once the session is over, with its final record.
	Ended func(ctx context.Context, s *Session)
	// Idle is asked after a turn when no prompt is waiting: more work, or is the session finished.
	Idle func(ctx context.Context, s *Session) (next *Prompt, done bool)
	// Tools and Call serve tools only this kind of session has.
	Tools func(s *Session) []Tool
	Call  func(ctx context.Context, s *Session, name string, args json.RawMessage) (text string, failed, handled bool)
	// Git scopes the session's git access; without it the session has none.
	Git func(ctx context.Context, s *Session) GitScope
	// Repos lists the checkouts a session starts with.
	Repos func(ctx context.Context, s *Session) []Repo
	// Ask shows a pending confirmation to the person who must answer it.
	Ask func(ctx context.Context, s *Session, q Confirmation)
	// Attached takes a handed-over file to where the session answers and names that place.
	Attached func(ctx context.Context, s *Session, a Attachment) (where string, err error)
	// WrapUp is what a session is asked once it is out of tokens, with some held back for it; without it the session
	// may spend them all on its work.
	WrapUp string
	// KeepUnpushed has the changes a session had not pushed kept with it as it ends.
	KeepUnpushed bool
}

// RunnerStatus is what the runner knows about a session's pod.
type RunnerStatus struct {
	Present bool
	Phase   string
	Detail  string
}

// Runner phases.
const (
	PhasePending   = "pending"
	PhaseRunning   = "running"
	PhaseSucceeded = "succeeded"
	PhaseFailed    = "failed"
)

// Runner starts and stops the process that runs a session: a Kubernetes Job, or a local process in development.
type Runner interface {
	Start(ctx context.Context, s *Session, token string) (name string, err error)
	Stop(ctx context.Context, s *Session) error
	Status(ctx context.Context, s *Session) (RunnerStatus, error)
}
