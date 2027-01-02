// Package workflows provides a lightweight scheduled-prompt engine for arbetern.
//
// Each workflow is a small JSON descriptor stored in the state bucket at
//
//	<Prefix><label>/<workflow-id>.json
//
// The label is a free-form grouping chosen by the workflow's owner and
// carries no behaviour. A workflow owns a natural-language prompt (or an
// ordered list of task prompts) and a trigger (schedule, on_success of another
// workflow, on_failure of another workflow, or manual-only). A goroutine per
// scheduled workflow periodically hands the prompts of one tick to the
// Executor, which runs them in one session as the workflow's service
// principal: run_as, or the label when run_as is empty.
//
// Three execution patterns are supported (loosely modelled on Prefect flows):
//
//   - Monoflow: a single Prompt on a schedule.
//   - Flow of subflows (Tasks): an ordered list of sub-prompts run one after
//     another in the same session, so each task sees the answers before it.
//   - Event-triggered: a workflow with Trigger.Type = "on_success" or
//     "on_failure" and Trigger.Ref = "<label>/<id>" runs reactively whenever
//     the referenced workflow finishes.
//
// Each run's outcome is appended to the descriptor so the serving layer can
// render an HTML history without touching the integrations directly.
//
// Runners only tick on the replica holding the scheduling lease; every
// replica keeps its cache in step with the bucket and reconciles runners
// from the changes it sees, and each run takes a per-workflow lease so two
// replicas never execute the same workflow at once.
package workflows

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"

	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/journal"
	"github.com/justmike1/arbetern/internal/queue"
	"github.com/justmike1/arbetern/internal/safego"
)

const (
	// Prefix is the object prefix workflow descriptors are stored under.
	Prefix = "workflows/"

	// runLeaseTTL bounds how long a crashed replica blocks a workflow's next run. It must end before the journal counts
	// the run as interrupted, or the resumed run finds the workflow still locked and is dropped.
	runLeaseTTL = 90 * time.Second
	// persistTimeout bounds the write of a finished run's outcome.
	persistTimeout = 30 * time.Second

	// DefaultCron is the cron expression used when the descriptor of a scheduled
	// workflow names none (every 5 minutes from runner start).
	DefaultCron = "@every 5m"

	// defaultMaxRunHistory is the fallback used when WORKFLOW_RUN_HISTORY
	// is unset or invalid. See MaxRunHistory.
	defaultMaxRunHistory = 20

	// MaxResultChars bounds a single stored run's result text.
	MaxResultChars = 8000
	// MaxConsecutiveFailures is how many failed runs in a row disable a workflow until a person re-enables it.
	MaxConsecutiveFailures = 3

	// TriggerSchedule runs the workflow on its Cron expression.
	TriggerSchedule = "schedule"
	// TriggerOnSuccess runs the workflow right after Trigger.Ref succeeds.
	TriggerOnSuccess = "on_success"
	// TriggerOnFailure runs the workflow right after Trigger.Ref fails.
	TriggerOnFailure = "on_failure"
	// TriggerManual disables automatic ticks; only the manual /run endpoint
	// fires the workflow.
	TriggerManual = "manual"

	triggerCatchUp = TriggerSchedule + ":catchup"
	// cutOffWait is how long a run that is cut off at shutdown has to record that it was.
	cutOffWait = 10 * time.Second
)

// Pod sizes a workflow's runs can take.
const (
	SizeLight = "light"
	SizeCode  = "code"
)

// MaxRunHistory bounds the per-workflow on-disk run log. Default is 20;
// override via the WORKFLOW_RUN_HISTORY environment variable (positive
// integer). The bound is applied on every persist, so shrinking it takes
// effect on the next tick — older entries are dropped, never resurrected.
// The cap exists so a busy hourly workflow doesn't grow its stored descriptor
// unbounded. It's a package-level var (rather than a const) so the env
// override can take effect at process start.
var MaxRunHistory = resolveMaxRunHistory()

func resolveMaxRunHistory() int {
	if s := strings.TrimSpace(os.Getenv("WORKFLOW_RUN_HISTORY")); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n
		}
		logger.Warn("WORKFLOW_RUN_HISTORY cannot be used, so the default is kept", valueAttr(s), logs.LimitAttr(defaultMaxRunHistory))
	}
	return defaultMaxRunHistory
}

// Task is one step of a multi-step workflow; the steps run in order in one session.
type Task struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
	// Run is a script the session's pod runs in place of a prompt, with no model involved; its exit status decides the task.
	Run string `json:"run,omitempty"`
	// Timeout bounds the task, as a Go duration: empty is DefaultRunTimeout for a Run script and no bound for a prompt.
	Timeout string `json:"timeout,omitempty"`
	// When names an input; the task runs only in a run whose value for it is true.
	When string `json:"when,omitempty"`
	// ReadOnly refuses every tool that writes while the task runs.
	ReadOnly bool `json:"read_only,omitempty"`
	// ResultSchema makes the task end with a result, submitted through the session and checked against this JSON Schema.
	ResultSchema json.RawMessage `json:"result_schema,omitempty"`
	// ContinueOnError runs the next task even when this one fails, and tells it why.
	ContinueOnError bool `json:"continue_on_error,omitempty"`
	// Subagents is how many subagents the task may run at once for parts of its work; zero gives it none.
	Subagents int `json:"subagents,omitempty"`
}

// Input is a value a run takes; {{name}} in the prompt and in every task prompt stands for it.
type Input struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Default     string `json:"default,omitempty"`
}

// Item sources a workflow can draw its work from.
const (
	ItemsJira      = "jira"
	ItemsFreshdesk = "freshdesk"
	ItemsSlack     = "slack"
)

// Items lets a run that has no value for Input find one: the oldest item of a source that is due.
type Items struct {
	Source string `json:"source"`
	Query  string `json:"query"`
	Input  string `json:"input"`
	// Match, a regular expression, leaves out items whose text it does not match.
	Match string `json:"match,omitempty"`
	// Once runs each item at most once; the item is remembered when its run starts.
	Once bool `json:"once,omitempty"`
	// Within, a Go duration, leaves out items created longer ago.
	Within string `json:"within,omitempty"`
}

// Item is one piece of work an item source holds.
type Item struct {
	ID      string
	Created time.Time
	// Text is what Items.Match is matched against: a Jira summary, a Freshdesk subject, a Slack message.
	Text string
}

// ItemSource reads the items a query finds, oldest first; since, when set, bounds how far back they were created.
type ItemSource interface {
	Items(ctx context.Context, source, query string, since time.Time) ([]Item, error)
}

// Step is one prompt of a run with the rules its turn runs under.
type Step struct {
	Name   string
	Prompt string
	// Script, when set, runs in the session's pod instead of Prompt; Inputs reach it as environment variables, never as text.
	Script          string
	Inputs          map[string]string
	Timeout         time.Duration
	ReadOnly        bool
	ResultSchema    json.RawMessage
	ContinueOnError bool
	Subagents       int
}

// Trigger describes how a workflow is fired.
type Trigger struct {
	// Type is one of TriggerSchedule, TriggerOnSuccess, TriggerOnFailure,
	// TriggerManual. Empty == TriggerSchedule.
	Type string `json:"type,omitempty"`
	// Ref is "<label>/<id>" for on_success / on_failure triggers.
	Ref string `json:"ref,omitempty"`
}

// TaskResult records the outcome of a single task within a workflow tick.
type TaskResult struct {
	Name       string `json:"name"`
	DurationMS int64  `json:"duration_ms"`
	Result     string `json:"result,omitempty"`
	Error      string `json:"error,omitempty"`
}

// RunLog records the outcome of a single workflow tick.
type RunLog struct {
	StartedAt   string       `json:"started_at"`
	DurationMS  int64        `json:"duration_ms"`
	Result      string       `json:"result,omitempty"`
	Error       string       `json:"error,omitempty"`
	Tasks       []TaskResult `json:"tasks,omitempty"`
	TriggeredBy string       `json:"triggered_by,omitempty"` // empty, "manual", "schedule", "on_success:<ref>", etc.
	// Inputs are the values the run was given or found, without the defaults.
	Inputs map[string]string `json:"inputs,omitempty"`
}

// RunOutcome says how a run ended.
type RunOutcome string

const (
	RunDone   RunOutcome = "done"
	RunFailed RunOutcome = "failed"
)

// RecentRuns is how many of its newest runs a workflow's summary tells the outcome of.
const RecentRuns = 14

// Workflow is the on-disk descriptor.
type Workflow struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Name        string `json:"name"`
	ShortName   string `json:"short_name"`
	Description string `json:"description,omitempty"`
	// Cron is the standard 5-field UTC cron expression that schedules this
	// workflow (e.g. "0 5 * * *" for daily at 05:00 UTC, "*/15 * * * *"
	// for every 15 minutes, "0 18 * * 4" for Thursday 18:00,
	// "0 5 * * 0-4" for Sunday–Thursday at 05:00). Descriptors like
	// "@every 1h", "@daily", "@hourly" are also accepted. The next fire
	// time is the next match of the expression after now (in UTC); an
	// "@every" interval counts from LastRun when its runner starts.
	// On server restart, if the most recent expected fire time is after
	// LastRun, the runner fires a single catch-up tick immediately so a
	// missed daily report is delivered after a redeploy. Required for
	// schedule-triggered workflows; ignored for manual / event-triggered.
	Cron   string `json:"cron,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	Tasks  []Task `json:"tasks,omitempty"`
	// Model overrides the general model for this workflow's ticks: a
	// model name (opus, sonnet, haiku, fable) or a model ID.
	Model string `json:"model,omitempty"`
	// Size is the pod size of the workflow's runs: "code" gives each run a shell and a workspace; empty is "light".
	Size string `json:"size,omitempty"`
	// RunAs names the service principal the workflow runs as; empty means the label.
	RunAs string `json:"run_as,omitempty"`
	// Skills are the ids of the skills pinned into every tick's session.
	Skills     []string `json:"skills,omitempty"`
	Inputs     []Input  `json:"inputs,omitempty"`
	Items      *Items   `json:"items,omitempty"`
	Trigger    Trigger  `json:"trigger,omitempty"`
	CreatedBy  string   `json:"created_by,omitempty"`
	CreatedAt  string   `json:"created_at"`
	Enabled    bool     `json:"enabled"`
	LastRun    string   `json:"last_run,omitempty"`
	LastError  string   `json:"last_error,omitempty"`
	LastResult string   `json:"last_result,omitempty"`
	// ConsecutiveFailures is incremented on every failed or partially-failed
	// tick and reset to 0 on a clean run. When it reaches
	// MaxConsecutiveFailures the workflow is auto-disabled.
	ConsecutiveFailures int `json:"consecutive_failures,omitempty"`
	// DisabledReason is set when the registry auto-disables a workflow
	// (empty when the user manually toggled enabled=false). The UI surfaces
	// this to explain why a workflow stopped ticking.
	DisabledReason string `json:"disabled_reason,omitempty"`
	// Paused marks a manual pause; GitOps reconciles keep it until a manual resume.
	Paused bool `json:"paused,omitempty"`
	// Source identifies how the workflow was created. "" / "ui" =
	// interactive; "gitops" = managed by the GitOps poller.
	Source string `json:"source,omitempty"`
	// SourceRef is an informational pointer to the upstream definition
	// for non-ui sources (e.g. "<owner>/<repo>@<branch>:<path>").
	SourceRef string   `json:"source_ref,omitempty"`
	Runs      []RunLog `json:"runs,omitempty"`
	// Recent holds the outcomes of the newest runs, newest first. Only a Summary carries it; it is never stored.
	Recent []RunOutcome `json:"recent,omitempty"`
	// ItemRuns maps each item a run started on, under Items.Once, to when it started.
	ItemRuns map[string]string `json:"item_runs,omitempty"`
	// Running is a transient, never-persisted flag populated by Get/List
	// from the live runner state. True while a tick is in flight.
	Running bool `json:"running,omitempty"`
}

// ServiceName is the service principal the workflow runs as: RunAs, else the label.
func (w *Workflow) ServiceName() string { return crud.EffectiveService(w.RunAs, w.Label) }

// ViewURL returns the management-console page for this workflow.
func (w *Workflow) ViewURL() string {
	return crud.ViewPath("workflow", w.Label, w.ID)
}

// Summary returns a copy for lists: the outcomes of the newest runs stand in for the run history, and the last result is left out.
func (w *Workflow) Summary() *Workflow {
	cp := *w
	newest := w.Runs[:min(len(w.Runs), RecentRuns)]
	cp.Recent = make([]RunOutcome, len(newest))
	for i, run := range newest {
		cp.Recent[i] = RunDone
		if run.Error != "" {
			cp.Recent[i] = RunFailed
		}
	}
	cp.Runs = nil
	cp.ItemRuns = nil
	cp.LastResult = ""
	return &cp
}

// Pattern names the workflow's execution pattern for the console and logs.
func (w *Workflow) Pattern() string {
	switch w.triggerType() {
	case TriggerOnSuccess, TriggerOnFailure:
		return "event-triggered"
	case TriggerManual:
		return "manual"
	}
	if len(w.Tasks) > 0 {
		return "subflows"
	}
	return "monoflow"
}

func (w *Workflow) triggerType() string {
	if w.Trigger.Type == "" {
		return TriggerSchedule
	}
	return w.Trigger.Type
}

// ErrInterrupted marks a run that ended for a reason outside the work itself; it never counts as a failure.
var ErrInterrupted = errors.New("workflow run was interrupted")

// Outcome is what one prompt of a tick produced.
type Outcome struct {
	Result   string
	Err      error
	Duration time.Duration
}

// Executor runs the steps of one tick in order in one session: one Outcome per step it ran, none after a failure the
// step does not continue past, and an error for the run as a whole. item is the item of w.Items the run works on, or "".
type Executor interface {
	Run(ctx context.Context, w *Workflow, item string, steps []Step) ([]Outcome, error)
}

// runner owns the goroutine driving one workflow's tick loop.
type runner struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type tick struct {
	key    string
	cancel context.CancelFunc
}

// Registry is the cached view of the stored workflows plus their goroutines.
type Registry struct {
	docs *store.Documents[Workflow]
	b    *store.Backend

	mu       sync.RWMutex
	executor Executor
	// serviceCheck, when set, vets the service name of a workflow saved by a person.
	serviceCheck func(name string) error
	runners      map[string]*runner // key: label/id
	// working holds the label/id of every run or move in progress on this replica; an overlapping trigger is skipped.
	working map[string]bool
	// baseCtx is the long-lived registry context, set by StartAllEnabled.
	// Runner goroutines derive their context from this, NOT from per-request
	// contexts passed to Create/Update — otherwise the HTTP handler returning
	// would cancel the runner and any in-flight tick.
	baseCtx context.Context
	// active is true between StartAllEnabled and StopAll, i.e. while this
	// replica holds the scheduling lease. Runners are only started while active.
	active bool
	// tasks, when set, carries out-of-schedule runs so they survive the
	// replica that accepted them. See UseQueue.
	tasks *queue.Queue
	// inflight, when set, records each run while it is in progress so a run
	// cut short by a restart is found again. See UseJournal.
	inflight *journal.Journal
	items    ItemSource
	// ticks are the scheduled runs in progress. Each holds a lease of its own, so it may finish while another replica
	// already schedules; pausing or deleting its workflow still ends it.
	ticks map[*tick]bool
}

// UseItems sets where workflows with Items find their work.
func (r *Registry) UseItems(src ItemSource) {
	r.mu.Lock()
	r.items = src
	r.mu.Unlock()
}

// QueueTopic is the deferred-work topic out-of-schedule runs travel through.
const QueueTopic = "workflow-run"

// queueRunTimeout bounds one queued run as long as a scheduled one may take: the lifetime of the session it opens.
const queueRunTimeout = 90 * time.Minute

type runTask struct {
	Label   string            `json:"label"`
	ID      string            `json:"id"`
	Trigger string            `json:"trigger"`
	Inputs  map[string]string `json:"inputs,omitempty"`
}

// A run with inputs is journalled with them, so a resumed run takes the same item and values.
func journalDetail(trigger string, inputs map[string]string) string {
	if len(inputs) == 0 {
		return trigger
	}
	b, err := json.Marshal(runTask{Trigger: trigger, Inputs: inputs})
	if err != nil {
		return trigger
	}
	return string(b)
}

func parseJournalDetail(detail string) (trigger string, inputs map[string]string) {
	var t runTask
	if strings.HasPrefix(detail, "{") && json.Unmarshal([]byte(detail), &t) == nil {
		return t.Trigger, t.Inputs
	}
	return detail, nil
}

// UseQueue routes manual and event-triggered runs through the durable queue, so
// a run outlives the replica that accepted it and lands on whichever replica
// has capacity rather than always the one that took the request. The topic is
// at-most-once on purpose: a tick opens pull requests and posts to Slack, so a
// run lost to a crash is far cheaper than one replayed after it.
func (r *Registry) UseQueue(q *queue.Queue) {
	if r == nil || q == nil {
		return
	}
	r.mu.Lock()
	r.tasks = q
	r.mu.Unlock()
	q.Register(QueueTopic, queue.Options{Timeout: queueRunTimeout, MaxAttempts: 1}, r.runQueued)
}

func (r *Registry) runQueued(ctx context.Context, payload []byte) error {
	var t runTask
	if err := json.Unmarshal(payload, &t); err != nil {
		return err
	}
	_, err := r.runOnce(ctx, r.labelNow(t.Label, t.ID), t.ID, t.Trigger, t.Inputs)
	return err
}

// JournalKind is the journal kind interrupted runs are recorded under.
const JournalKind = "workflow-run"

// maxRunAttempts bounds how often one run is started across restarts. A tick
// interrupted twice is left alone: at that point the restart loop, not the
// workflow, is the thing to fix.
const maxRunAttempts = 2

// resumeWindow is how long after it first started a run may still be resumed.
// Past it the tick's own schedule has usually come round again, and a stale
// report is worth less than the calls it would cost.
const resumeWindow = time.Hour

// UseJournal records every run while it is in flight, so a run killed by a
// rollout, an OOM or a node failure is picked up after the restart instead of
// being silently dropped. A run that already wrote something is never
// replayed — it is reported on the workflow as an interrupted tick, because a
// half-applied tick has opened pull requests and posted to Slack that a second
// pass would duplicate.
func (r *Registry) UseJournal(j *journal.Journal) {
	if r == nil || j == nil {
		return
	}
	r.mu.Lock()
	r.inflight = j
	r.mu.Unlock()
	j.Register(JournalKind, journal.Handler{
		MaxAttempts: maxRunAttempts,
		MaxAge:      resumeWindow,
		Resume: func(ctx context.Context, e journal.Entry) error {
			label, id, ok := strings.Cut(e.Target, "/")
			if !ok {
				return fmt.Errorf("malformed journal target %q", e.Target)
			}
			label = r.labelNow(label, id)
			trigger, inputs := parseJournalDetail(e.Detail)
			// A paused workflow still takes runs started by hand, so one cut short is resumed too.
			byHand := strings.HasPrefix(strings.TrimPrefix(trigger, "resumed:"), "manual")
			if w, found := r.docs.Get(store.Key(label, id)); !found || (!w.Enabled && !byHand) {
				return fmt.Errorf("workflow %s is gone or disabled", e.Target)
			}
			return r.Trigger(ctx, label, id, resumedTrigger(trigger), inputs)
		},
		Abandon: func(ctx context.Context, e journal.Entry, reason string) {
			label, id, ok := strings.Cut(e.Target, "/")
			if !ok {
				return
			}
			r.recordInterrupted(ctx, r.labelNow(label, id), id, e, reason)
		},
	})
}

// resumedTrigger labels a resumed run with what first fired it, without
// stacking a prefix every time it is resumed again.
func resumedTrigger(detail string) string {
	detail = strings.TrimPrefix(detail, "resumed:")
	if detail == "" {
		return "resumed"
	}
	return "resumed:" + detail
}

// recordInterrupted writes an abandoned run into the workflow's history so the
// tick that never finished is visible next to the ones that did. It does not
// count towards the auto-disable budget: the workflow did not fail, the
// process it was running in went away.
func (r *Registry) recordInterrupted(ctx context.Context, label, id string, e journal.Entry, reason string) {
	trigger, inputs := parseJournalDetail(e.Detail)
	entry := RunLog{
		StartedAt:   e.StartedAt.UTC().Format(time.RFC3339),
		TriggeredBy: trigger,
		Inputs:      inputs,
		Error:       "interrupted before it finished and not resumed: " + reason,
	}
	r.record(ctx, label, id, entry)
}

// record adds a run to the history without counting it for or against the auto-disable budget.
func (r *Registry) record(ctx context.Context, label, id string, entry RunLog) {
	_, err := r.docs.Update(ctx, store.Key(label, id), func(w *Workflow) error {
		if entry.Error != "" {
			w.LastError = entry.Error
			w.LastRun = max(w.LastRun, entry.StartedAt)
		}
		w.Runs = append([]RunLog{entry}, w.Runs...)
		if len(w.Runs) > MaxRunHistory {
			w.Runs = w.Runs[:MaxRunHistory]
		}
		return nil
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		logger.Error("a run was not recorded", logs.WorkflowAttr(label, id), logs.ErrAttr(err))
	}
}

// Trigger schedules a run outside the workflow's cron and returns as soon as it
// is durably recorded. With no queue attached it falls back to running on this
// replica in the background. inputs are values for the workflow's declared inputs.
func (r *Registry) Trigger(ctx context.Context, label, id, trigger string, inputs map[string]string) error {
	w, ok := r.docs.Get(store.Key(label, id))
	if !ok {
		return fmt.Errorf("workflow %s/%s not found", label, id)
	}
	if err := w.checkGiven(inputs); err != nil {
		return err
	}
	r.mu.RLock()
	q := r.tasks
	r.mu.RUnlock()
	if q != nil {
		err := q.Enqueue(ctx, QueueTopic, runTask{Label: label, ID: id, Trigger: trigger, Inputs: inputs})
		if err == nil {
			return nil
		}
		logger.Warn("a run could not be queued, so it runs here", logs.WorkflowAttr(label, id), logs.ErrAttr(err))
	}
	safego.Go("workflows: run "+label+"/"+id, func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), queueRunTimeout)
		defer cancel()
		_, _ = r.runOnce(rctx, label, id, trigger, inputs)
	})
	return nil
}

// New creates a Registry over b. Call LoadAll before serving.
func New(b *store.Backend, exec Executor) *Registry {
	return &Registry{
		docs: store.NewDocuments(b, Prefix, store.LabelKeyRe, func(w *Workflow) error {
			if w.ID == "" || w.Label == "" || !idValidRe.MatchString(w.ID) || !labelValidRe.MatchString(w.Label) {
				return fmt.Errorf("invalid workflow descriptor")
			}
			return nil
		}),
		b:        b,
		executor: exec,
		runners:  make(map[string]*runner),
		working:  make(map[string]bool),
		ticks:    make(map[*tick]bool),
	}
}

// Count is the number of stored workflows.
func (r *Registry) Count() int { return r.docs.Len() }

// SetExecutor installs the executor, which is built after the registry.
func (r *Registry) SetExecutor(exec Executor) {
	r.mu.Lock()
	r.executor = exec
	r.mu.Unlock()
}

// SetServiceCheck installs the check a workflow's service name must pass when a person saves it.
func (r *Registry) SetServiceCheck(check func(name string) error) {
	r.mu.Lock()
	r.serviceCheck = check
	r.mu.Unlock()
}

// CheckService reports why name cannot be used as a workflow's service, or nil.
func (r *Registry) CheckService(name string) error {
	r.mu.RLock()
	check := r.serviceCheck
	r.mu.RUnlock()
	if check == nil {
		return nil
	}
	return check(name)
}

func key(label, id string) string { return label + "/" + id }

func runLock(label, id string) string { return "locks/workflows/" + label + "/" + id }

func (r *Registry) claim(k string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.working[k] {
		return false
	}
	r.working[k] = true
	return true
}

func (r *Registry) unclaim(k string) {
	r.mu.Lock()
	delete(r.working, k)
	r.mu.Unlock()
}

func (r *Registry) labelNow(label, id string) string {
	if _, ok := r.docs.Get(store.Key(label, id)); ok {
		return label
	}
	var labels []string
	r.docs.Range(func(_ string, w *Workflow) {
		if w.ID == id {
			labels = append(labels, w.Label)
		}
	})
	if len(labels) == 1 {
		return labels[0]
	}
	return label
}

// Re-exported so the http layer (in this same package) can keep using the
// short names without importing internal/store directly.
var (
	labelValidRe = store.LabelRe
	idValidRe    = store.IDRe
)

// LoadAll loads every stored workflow into the cache. It does NOT start tick
// goroutines — StartAllEnabled handles that once the executor has been wired
// up. Invalid documents are logged and skipped; they do not prevent startup.
func (r *Registry) LoadAll(ctx context.Context) error {
	if err := r.docs.Load(ctx); err != nil {
		return fmt.Errorf("load workflows: %w", err)
	}
	r.docs.Range(func(_ string, w *Workflow) {
		logger.Info("workflow loaded", logs.WorkflowAttr(w.Label, w.ID), logs.NameAttr(w.Name), patternAttr(w.Pattern()), logs.EnabledAttr(w.Enabled))
	})
	return nil
}

// StartRefresh keeps the cache in step with workflows written by other
// replicas every interval, and reconciles runners on the replica holding the
// scheduling lease.
func (r *Registry) StartRefresh(ctx context.Context, interval time.Duration) {
	r.docs.StartRefresh(ctx, interval, r.applyChanges)
}

// CatchUp takes over what other replicas stored before the call.
func (r *Registry) CatchUp(ctx context.Context) error { return r.docs.CatchUp(ctx) }

func (r *Registry) applyChanges(changes []store.Change[Workflow]) {
	r.mu.RLock()
	active := r.active
	r.mu.RUnlock()
	for _, c := range changes {
		switch {
		case c.New == nil:
			if c.Old != nil {
				r.stopRunner(c.Old.Label, c.Old.ID)
			}
		case !active:
			if c.Old != nil && c.Old.Enabled && !c.New.Enabled {
				r.stopRunner(c.New.Label, c.New.ID)
			}
		case c.Old == nil:
			if c.New.Enabled {
				r.startRunner(c.New, startCatchUp)
			}
		default:
			r.reconcileRunner(c.Old, c.New)
		}
	}
}

// reconcileRunner restarts or stops the runner of a workflow whose stored
// descriptor changed from orig to updated. Non-scheduling edits (name,
// description, prompt, tasks) are picked up on the next tick because runOnce
// re-reads the stored workflow, so the ticker is left alone — cancelling it
// would also kill any in-flight run.
func (r *Registry) reconcileRunner(orig, updated *Workflow) {
	scheduleChanged := orig.Cron != updated.Cron ||
		orig.Trigger.Type != updated.Trigger.Type ||
		orig.Trigger.Ref != updated.Trigger.Ref
	enabledChanged := orig.Enabled != updated.Enabled
	switch {
	case !updated.Enabled:
		if enabledChanged {
			r.stopRunner(updated.Label, updated.ID)
		}
	case scheduleChanged || enabledChanged:
		r.startRunner(updated, startQuiet)
	}
}

// Get returns a copy of the stored workflow, or (nil,false) if missing.
func (r *Registry) Get(label, id string) (*Workflow, bool) {
	w, ok := r.docs.Get(store.Key(label, id))
	if !ok {
		return nil, false
	}
	w.Running = r.isRunning(label, id)
	return w, true
}

// Find returns every workflow stored under id, one per label that holds it.
func (r *Registry) Find(id string) []*Workflow {
	var out []*Workflow
	active := r.activeRuns()
	r.docs.Range(func(_ string, w *Workflow) {
		if w.ID == id {
			w.Running = r.isRunningIn(active, w.Label, w.ID)
			out = append(out, w)
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// Locate returns the workflow with the given id. label may be empty unless several labels hold the id.
func (r *Registry) Locate(label, id string) (*Workflow, error) {
	if label != "" {
		if w, ok := r.Get(label, id); ok {
			return w, nil
		}
		return nil, fmt.Errorf("workflow %s/%s not found", label, id)
	}
	return crud.One("workflow", id, r.Find(id), func(w *Workflow) string { return w.Label })
}

// Name returns a workflow's name; an empty label searches every label and answers when exactly one holds the id.
func (r *Registry) Name(label, id string) (string, bool) {
	if label != "" {
		w, ok := r.docs.Get(store.Key(label, id))
		if !ok {
			return "", false
		}
		return w.Name, true
	}
	var names []string
	r.docs.Range(func(_ string, w *Workflow) {
		if w.ID == id {
			names = append(names, w.Name)
		}
	})
	if len(names) != 1 {
		return "", false
	}
	return names[0], true
}

// List returns all workflows, optionally filtered by label, sorted by creation time asc.
func (r *Registry) List(label string) []*Workflow {
	out := make([]*Workflow, 0)
	active := r.activeRuns()
	r.docs.Range(func(_ string, w *Workflow) {
		if label != "" && w.Label != label {
			return
		}
		w.Running = r.isRunningIn(active, w.Label, w.ID)
		out = append(out, w)
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// ListSummaries is List with each workflow as its Summary.
func (r *Registry) ListSummaries(label string) []*Workflow {
	list := r.List(label)
	for i, w := range list {
		list[i] = w.Summary()
	}
	return list
}

// isRunning reports whether a tick of the workflow is in flight anywhere in
// the fleet.
func (r *Registry) isRunning(label, id string) bool {
	return r.isRunningIn(r.activeRuns(), label, id)
}

// activeRuns is the set of runs in flight across the fleet, keyed label/id.
// Callers ranging over the documents fetch it first: Range holds their lock
// for the whole walk, and the listing behind this must not happen under it.
func (r *Registry) activeRuns() map[string]bool {
	r.mu.RLock()
	jr := r.inflight
	r.mu.RUnlock()
	return jr.Active(context.Background(), JournalKind)
}

// isRunningIn answers for one workflow against an already-fetched active set.
// What this replica runs is not enough: a manual or queued run is claimed by
// whichever replica drains the queue, and a run on another pod would read as
// finished, showing the previous run's status while the workflow was still
// going. The journal is written and heartbeated by whoever runs the tick, so
// it answers for every replica.
func (r *Registry) isRunningIn(active map[string]bool, label, id string) bool {
	r.mu.RLock()
	busy := r.working[key(label, id)]
	r.mu.RUnlock()
	return busy || active[label+"/"+id]
}

// UpdateOpts carries the editable fields of a workflow. Any field left at
// its zero value is preserved from the existing workflow, with the exception
// of Tasks (pass a non-nil slice — possibly empty — to replace tasks), Enabled
// (always applied), and the explicit Clear* flags for fields whose zero value
// is ambiguous with "don't change" (e.g. clearing a prompt when switching to
// tasks-only mode).
type UpdateOpts struct {
	Name        *string
	Description *string
	Cron        *string
	Prompt      *string
	Tasks       *[]Task  // nil = unchanged; non-nil (even empty) = replace
	Trigger     *Trigger // nil = unchanged
	Enabled     *bool
	Model       *string
	Size        *string
	RunAs       *string
	Skills      *[]string // nil = unchanged; non-nil (even empty) = replace
	Inputs      *[]Input  // nil = unchanged; non-nil (even empty) = replace
	Items       *Items    // nil = unchanged; the zero value removes them
}

// Update applies a partial edit to an existing workflow. The tick goroutine
// is restarted so the new prompt / cron / trigger take effect on the next
// scheduled run. Run history, last-run timestamp, and created metadata are
// preserved. Fields left as nil pointers are untouched.
func (r *Registry) Update(ctx context.Context, label, id string, opts UpdateOpts) (*Workflow, error) {
	var orig Workflow
	updated, err := r.docs.Update(ctx, store.Key(label, id), func(w *Workflow) error {
		orig = *w
		if err := applyUpdate(w, opts); err != nil {
			return err
		}
		// A disabled workflow never runs, so it can always be saved, which keeps
		// one whose service has gone away pausable.
		if !w.Enabled {
			return nil
		}
		return r.CheckService(w.ServiceName())
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("workflow %s/%s not found", label, id)
	}
	if err != nil {
		return nil, err
	}
	// Pass runInitial=false so the edit does NOT fire an immediate tick
	// (previous behaviour caused every save to trigger a new run, which
	// also got killed by the HTTP request context).
	r.reconcileRunner(&orig, updated)
	logger.Info("workflow updated", logs.WorkflowAttr(label, id), logs.NameAttr(updated.Name), patternAttr(updated.Pattern()), cronAttr(updated.Cron), logs.EnabledAttr(updated.Enabled))
	return updated, nil
}

func applyUpdate(updated *Workflow, opts UpdateOpts) error {
	if opts.Name != nil {
		if strings.TrimSpace(*opts.Name) == "" {
			return fmt.Errorf("workflow name cannot be empty")
		}
		updated.Name = *opts.Name
	}
	if opts.Description != nil {
		updated.Description = *opts.Description
	}
	if opts.Cron != nil {
		v := strings.TrimSpace(*opts.Cron)
		if v == "" {
			return fmt.Errorf("cron expression cannot be empty")
		}
		if _, err := cron.ParseStandard(v); err != nil {
			return fmt.Errorf("invalid cron %q: %w", v, err)
		}
		updated.Cron = v
	}
	if opts.Prompt != nil {
		updated.Prompt = *opts.Prompt
	}
	if opts.Model != nil {
		updated.Model = strings.TrimSpace(*opts.Model)
	}
	if opts.Size != nil {
		updated.Size = *opts.Size
	}
	if opts.Inputs != nil {
		updated.Inputs = *opts.Inputs
	}
	if opts.Items != nil {
		updated.Items = opts.Items
		if *opts.Items == (Items{}) {
			updated.Items = nil
		}
	}
	if opts.Tasks != nil {
		updated.Tasks = *opts.Tasks
	}
	if opts.Size != nil || opts.Inputs != nil || opts.Items != nil || opts.Tasks != nil {
		if err := validateRun(updated.Size, updated.Inputs, updated.Items, updated.Tasks); err != nil {
			return err
		}
	}
	if strings.TrimSpace(updated.Prompt) == "" && len(updated.Tasks) == 0 {
		return fmt.Errorf("workflow requires either prompt or at least one task after update")
	}
	if opts.Trigger != nil {
		trig, err := normalizeTrigger(*opts.Trigger)
		if err != nil {
			return err
		}
		if trig.Type == TriggerSchedule && updated.Cron == "" {
			return errNoCron
		}
		updated.Trigger = trig
	}
	if opts.RunAs != nil || opts.Skills != nil {
		runAs, skills := updated.RunAs, updated.Skills
		if opts.RunAs != nil {
			runAs = *opts.RunAs
		}
		if opts.Skills != nil {
			skills = *opts.Skills
		}
		var err error
		if updated.RunAs, updated.Skills, err = crud.NormalizeRun(runAs, skills); err != nil {
			return err
		}
	}
	if opts.Enabled != nil {
		updated.Enabled = *opts.Enabled
		updated.Paused = !*opts.Enabled
		// Manually re-enabling a workflow clears the auto-disable state so
		// the runner gets a fresh failure budget and the UI banner goes away.
		if *opts.Enabled {
			updated.ConsecutiveFailures = 0
			updated.DisabledReason = ""
		}
	}
	return nil
}

// UpsertSpec is the declarative shape used by id-stable callers (e.g.
// the GitOps syncer). All fields replace the stored value; runtime
// bookkeeping (run history, LastRun, ConsecutiveFailures) is preserved.
type UpsertSpec struct {
	ID          string
	Label       string
	Name        string
	ShortName   string // slugified from Name when empty
	Description string
	Cron        string
	Prompt      string
	Tasks       []Task
	Model       string
	Size        string
	Trigger     Trigger
	RunAs       string
	Skills      []string
	Inputs      []Input
	Items       *Items
	CreatedBy   string // applied only on first create
	Enabled     bool
	Source      string
	SourceRef   string
}

func normalizeTrigger(t Trigger) (Trigger, error) {
	switch t.Type {
	case "", TriggerSchedule:
		return Trigger{Type: TriggerSchedule}, nil
	case TriggerManual:
		return Trigger{Type: TriggerManual}, nil
	case TriggerOnSuccess, TriggerOnFailure:
		if !strings.Contains(t.Ref, "/") {
			return t, fmt.Errorf("trigger ref must be '<label>/<id>' for %s trigger", t.Type)
		}
		return t, nil
	}
	return t, fmt.Errorf("unknown trigger type %q", t.Type)
}

func (s *UpsertSpec) normalize() (err error) {
	if !labelValidRe.MatchString(s.Label) {
		return fmt.Errorf("invalid label %q", s.Label)
	}
	if s.RunAs, s.Skills, err = crud.NormalizeRun(s.RunAs, s.Skills); err != nil {
		return err
	}
	if !idValidRe.MatchString(s.ID) {
		return fmt.Errorf("invalid workflow id %q", s.ID)
	}
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("workflow name is required")
	}
	if strings.TrimSpace(s.Prompt) == "" && len(s.Tasks) == 0 {
		return fmt.Errorf("workflow requires either prompt or at least one task")
	}
	if err := validateRun(s.Size, s.Inputs, s.Items, s.Tasks); err != nil {
		return err
	}
	if s.Cron = strings.TrimSpace(s.Cron); s.Cron == "" {
		s.Cron = DefaultCron
	}
	if _, err := cron.ParseStandard(s.Cron); err != nil {
		return fmt.Errorf("invalid cron %q: %w", s.Cron, err)
	}
	if s.Trigger, err = normalizeTrigger(s.Trigger); err != nil {
		return err
	}
	if s.ShortName == "" {
		s.ShortName = slugify(s.Name)
	}
	return nil
}

func (s UpsertSpec) workflow() *Workflow {
	return &Workflow{
		ID:          s.ID,
		Label:       s.Label,
		Name:        s.Name,
		ShortName:   s.ShortName,
		Description: s.Description,
		Cron:        s.Cron,
		Prompt:      s.Prompt,
		Tasks:       s.Tasks,
		Model:       s.Model,
		Size:        s.Size,
		Trigger:     s.Trigger,
		RunAs:       s.RunAs,
		Skills:      s.Skills,
		Inputs:      s.Inputs,
		Items:       s.Items,
		CreatedBy:   s.CreatedBy,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		Enabled:     s.Enabled,
		Source:      s.Source,
		SourceRef:   s.SourceRef,
	}
}

func (r *Registry) insert(ctx context.Context, w *Workflow) error {
	if err := r.docs.Create(ctx, store.Key(w.Label, w.ID), w); err != nil {
		return err
	}
	if w.Enabled {
		r.startRunner(w, startQuiet)
	}
	return nil
}

// Create stores a workflow made by hand, under an id of its own; it runs when its trigger next fires.
func (r *Registry) Create(ctx context.Context, spec UpsertSpec) (*Workflow, error) {
	if err := crud.CheckLabel(spec.Label); err != nil {
		return nil, err
	}
	id, err := store.NewID()
	if err != nil {
		return nil, err
	}
	spec.ID = id
	noCron := strings.TrimSpace(spec.Cron) == ""
	if err := spec.normalize(); err != nil {
		return nil, err
	}
	// A descriptor without a cron runs every 5 minutes; made by hand, a missing one is a forgotten field.
	if noCron {
		if spec.Trigger.Type == TriggerSchedule {
			return nil, errNoCron
		}
		spec.Cron = ""
	}
	if spec.Enabled {
		if err := r.CheckService(crud.EffectiveService(spec.RunAs, spec.Label)); err != nil {
			return nil, err
		}
	}
	w := spec.workflow()
	w.Paused = !w.Enabled
	if err := r.insert(ctx, w); err != nil {
		return nil, err
	}
	logger.Info("workflow created", logs.WorkflowAttr(w.Label, w.ID), logs.NameAttr(w.Name), patternAttr(w.Pattern()), cronAttr(w.Cron), logs.EnabledAttr(w.Enabled))
	return w, nil
}

// Upsert creates a workflow at spec.ID or replaces the existing one in
// place. Returns changed=false when the spec matches the stored copy.
func (r *Registry) Upsert(ctx context.Context, spec UpsertSpec) (w *Workflow, changed bool, err error) {
	if err := spec.normalize(); err != nil {
		return nil, false, err
	}

	k := store.Key(spec.Label, spec.ID)
	if _, exists := r.docs.Get(k); !exists {
		w := spec.workflow()
		err := r.insert(ctx, w)
		if err == nil {
			logger.Info("workflow created by a sync", logs.WorkflowAttr(spec.Label, spec.ID), logs.NameAttr(spec.Name), logs.ManagedByAttr(spec.Source))
			return w, true, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return nil, false, err
		}
	}

	var orig Workflow
	updated, err := r.docs.Update(ctx, k, func(w *Workflow) error {
		orig = *w
		spec := spec
		spec.Enabled = spec.Enabled && !w.Paused
		if upsertFingerprint(specFromWorkflow(w)) == upsertFingerprint(spec) {
			return errUnchanged
		}
		w.Name = spec.Name
		w.ShortName = spec.ShortName
		w.Description = spec.Description
		w.Cron = spec.Cron
		w.Prompt = spec.Prompt
		w.Tasks = append([]Task(nil), spec.Tasks...)
		w.Model = spec.Model
		w.Size = spec.Size
		w.Trigger = spec.Trigger
		w.RunAs = spec.RunAs
		w.Skills = spec.Skills
		w.Inputs = spec.Inputs
		w.Items = spec.Items
		w.Enabled = spec.Enabled
		w.Source = spec.Source
		w.SourceRef = spec.SourceRef
		if spec.Enabled {
			// Re-enable clears any auto-disable banner.
			w.ConsecutiveFailures = 0
			w.DisabledReason = ""
		}
		return nil
	})
	if errors.Is(err, errUnchanged) {
		return &orig, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	r.reconcileRunner(&orig, updated)
	logger.Info("workflow updated by a sync", logs.WorkflowAttr(spec.Label, spec.ID), logs.NameAttr(spec.Name), logs.ManagedByAttr(spec.Source))
	return updated, true, nil
}

var (
	errUnchanged = errors.New("unchanged")
	errNoCron    = errors.New("a scheduled workflow needs a cron expression, such as 0 5 * * *")
)

// ListBySource returns copies of workflows whose Source equals src.
func (r *Registry) ListBySource(src string) []*Workflow {
	out := make([]*Workflow, 0)
	active := r.activeRuns()
	r.docs.Range(func(_ string, w *Workflow) {
		if w.Source != src {
			return
		}
		w.Running = r.isRunningIn(active, w.Label, w.ID)
		out = append(out, w)
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// upsertFingerprint hashes the fields that should trigger a write so
// no-op reconciles do not bounce the runner or rewrite the descriptor.
func upsertFingerprint(spec UpsertSpec) string {
	type fp struct {
		Name, ShortName, Description, Cron, Prompt, Model, Size, Source, SourceRef string
		TriggerType, TriggerRef                                                    string
		Tasks                                                                      []Task
		Enabled                                                                    bool
		RunAs                                                                      string
		Skills                                                                     []string
		Inputs                                                                     []Input
		Items                                                                      *Items
	}
	body, _ := json.Marshal(fp{
		Name:        spec.Name,
		ShortName:   spec.ShortName,
		Description: spec.Description,
		Cron:        spec.Cron,
		Prompt:      spec.Prompt,
		Model:       spec.Model,
		Size:        spec.Size,
		Source:      spec.Source,
		SourceRef:   spec.SourceRef,
		TriggerType: spec.Trigger.Type,
		TriggerRef:  spec.Trigger.Ref,
		Tasks:       spec.Tasks,
		Enabled:     spec.Enabled,
		RunAs:       spec.RunAs,
		Skills:      spec.Skills,
		Inputs:      spec.Inputs,
		Items:       spec.Items,
	})
	return string(body)
}

func specFromWorkflow(w *Workflow) UpsertSpec {
	return UpsertSpec{
		ID:          w.ID,
		Label:       w.Label,
		Name:        w.Name,
		ShortName:   w.ShortName,
		Description: w.Description,
		Cron:        w.Cron,
		Prompt:      w.Prompt,
		Tasks:       w.Tasks,
		Model:       w.Model,
		Size:        w.Size,
		Trigger:     w.Trigger,
		RunAs:       w.RunAs,
		Skills:      w.Skills,
		Inputs:      w.Inputs,
		Items:       w.Items,
		CreatedBy:   w.CreatedBy,
		Enabled:     w.Enabled,
		Source:      w.Source,
		SourceRef:   w.SourceRef,
	}
}

// Delete stops the tick goroutine and removes the stored descriptor.
func (r *Registry) Delete(label, id string) error {
	k := store.Key(label, id)
	if _, ok := r.docs.Get(k); !ok {
		return fmt.Errorf("workflow %s/%s not found", label, id)
	}
	r.mu.Lock()
	run := r.runners[key(label, id)]
	delete(r.runners, key(label, id))
	r.mu.Unlock()

	r.endTicks(func(t *tick) bool { return t.key == key(label, id) })
	if run != nil {
		run.cancel()
		select {
		case <-run.done:
		case <-time.After(2 * time.Second):
		}
	}
	if err := r.docs.Delete(context.Background(), k); err != nil {
		return fmt.Errorf("remove workflow: %w", err)
	}
	logger.Info("workflow deleted", logs.WorkflowAttr(label, id))
	return nil
}

// Move stores the workflow under newLabel with everything else kept, unless it is running, and repoints the triggers naming it.
func (r *Registry) Move(ctx context.Context, label, id, newLabel string) (*Workflow, error) {
	if err := crud.CheckLabel(newLabel); err != nil {
		return nil, err
	}
	cur, ok := r.Get(label, id)
	if !ok {
		return nil, fmt.Errorf("workflow %s/%s %w", label, id, crud.ErrNotFound)
	}
	if newLabel == label {
		return cur, nil
	}
	moved, err := r.relocate(ctx, label, id, newLabel)
	if err != nil {
		return nil, err
	}
	r.stopRunner(label, id)
	if moved.Enabled {
		r.startRunner(moved, startCatchUp)
	}
	r.retarget(ctx, key(label, id), key(newLabel, id))
	logger.Info("workflow moved to another label", logs.WorkflowAttr(label, id), logs.LabelAttr(newLabel), logs.NameAttr(moved.Name), runsKeptAttr(len(moved.Runs)))
	return moved, nil
}

func (r *Registry) relocate(ctx context.Context, label, id, newLabel string) (*Workflow, error) {
	busy := fmt.Errorf("workflow %s/%s cannot move while %w: try again once the run has finished", label, id, crud.ErrBusy)
	for _, k := range []string{key(label, id), key(newLabel, id)} {
		if !r.claim(k) {
			return nil, busy
		}
		defer r.unclaim(k)
	}
	if r.activeRuns()[key(label, id)] {
		return nil, busy
	}
	for _, lock := range []string{runLock(label, id), runLock(newLabel, id)} {
		_, release, ok, err := store.NewLease(r.b, lock, store.InstanceID(), runLeaseTTL).Acquire(ctx)
		if err != nil {
			return nil, fmt.Errorf("workflow %s/%s cannot move: %w", label, id, err)
		}
		if !ok {
			return nil, busy
		}
		defer release()
	}
	moved, err := crud.Relocate(ctx, r.b, r.docs, store.Key(label, id), store.Key(newLabel, id), func(w *Workflow) { w.Label = newLabel })
	switch {
	case errors.Is(err, crud.ErrTaken):
		return nil, fmt.Errorf("workflow %s/%s cannot move: %s/%s %w", label, id, newLabel, id, err)
	case err != nil:
		return nil, fmt.Errorf("move workflow %s/%s to %s: %w", label, id, newLabel, err)
	}
	return moved, nil
}

func (r *Registry) retarget(ctx context.Context, from, to string) {
	var listeners []string
	r.docs.Range(func(k string, w *Workflow) {
		if w.Trigger.Ref == from {
			listeners = append(listeners, k)
		}
	})
	for _, k := range listeners {
		_, err := r.docs.Update(ctx, k, func(w *Workflow) error {
			if w.Trigger.Ref == from {
				w.Trigger.Ref = to
			}
			return nil
		})
		if err != nil {
			logger.Warn("a workflow still triggers on one that moved", logs.WorkflowAttr("", k), logs.MovedFromAttr(from), movedToAttr(to), logs.ErrAttr(err))
		}
	}
}

// Drain waits for the scheduled runs in progress and cuts off what is not done when ctx ends, for another replica to resume.
func (r *Registry) Drain(ctx context.Context) {
	if !r.finished(ctx) {
		r.endTicks(func(*tick) bool { return true })
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), cutOffWait)
		defer cancel()
		r.finished(last)
	}
}

func (r *Registry) finished(ctx context.Context) bool {
	for {
		r.mu.RLock()
		left := len(r.ticks)
		r.mu.RUnlock()
		if left == 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (r *Registry) startTick(label, id string) {
	ctx, cancel := context.WithCancel(context.Background())
	t := &tick{key: key(label, id), cancel: cancel}
	r.mu.Lock()
	r.ticks[t] = true
	r.mu.Unlock()
	safego.Go("workflows: tick "+t.key, func() {
		defer func() {
			cancel()
			r.mu.Lock()
			delete(r.ticks, t)
			r.mu.Unlock()
		}()
		_, _ = r.runOnce(ctx, label, id, TriggerSchedule, nil)
	})
}

func (r *Registry) endTicks(which func(t *tick) bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for t := range r.ticks {
		if which(t) {
			t.cancel()
		}
	}
}

// StopAll ends every schedule loop and stops new ones from starting until
// StartAllEnabled runs again; runs in progress go on. Safe to call at shutdown.
func (r *Registry) StopAll() {
	r.mu.Lock()
	r.active = false
	runs := r.runners
	r.runners = make(map[string]*runner)
	r.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
}

func (r *Registry) stopRunner(label, id string) {
	r.mu.Lock()
	run, ok := r.runners[key(label, id)]
	if ok {
		delete(r.runners, key(label, id))
	}
	r.mu.Unlock()
	if ok {
		run.cancel()
	}
	r.endTicks(func(t *tick) bool { return t.key == key(label, id) })
}

// StartAllEnabled launches runners for every enabled workflow already loaded
// and marks this replica as the one that ticks. This is the server-boot (and
// lease-acquired) entry point, so we pass runInitial=false — loading
// workflows on startup should NOT fire an immediate tick. Ticks will fire on
// their normal schedule (or via manual "run now" from the UI).
func (r *Registry) StartAllEnabled(ctx context.Context) {
	r.mu.Lock()
	r.baseCtx = ctx
	r.active = true
	r.mu.Unlock()
	r.docs.Range(func(_ string, w *Workflow) {
		if w.Enabled {
			r.startRunner(w, startCatchUp)
		}
	})
}

// overdue reports why a workflow should fire a catch-up tick, or "" when it is
// on schedule. The baseline is the last run, falling back to creation for a
// workflow that has never completed one, so a workflow whose fire was missed
// while nothing was scheduling is caught up exactly once rather than on every
// boot. Only the most recent missed fire is made up: a week of outage owes one
// daily report, not seven.
func overdue(w *Workflow, schedule cron.Schedule, now time.Time) string {
	from, label := w.countedFrom()
	if from.IsZero() || schedule.Next(from).After(now) {
		return ""
	}
	return "missed expected fire (" + label + ")"
}

func (w *Workflow) countedFrom() (time.Time, string) {
	if ran, err := time.Parse(time.RFC3339, w.LastRun); err == nil && !ran.IsZero() {
		return ran.UTC(), "last_run=" + w.LastRun
	}
	if created, err := time.Parse(time.RFC3339, w.CreatedAt); err == nil {
		return created.UTC(), "never ran, created_at=" + w.CreatedAt
	}
	return time.Time{}, ""
}

// An interval ("@every 15m") fires one interval after the moment it is asked about. Asked about its runner's
// start, it would begin again whenever scheduling moves to another replica, so it is asked about the last run.
func firstFire(w *Workflow, schedule cron.Schedule, now time.Time) time.Time {
	if from, _ := w.countedFrom(); !from.IsZero() && !from.After(now) {
		if due := schedule.Next(from); due.After(now) {
			return due
		}
	}
	return schedule.Next(now)
}

func (w *Workflow) schedule() (cron.Schedule, error) {
	return cron.ParseStandard(cmp.Or(strings.TrimSpace(w.Cron), DefaultCron))
}

func (w *Workflow) behind(now time.Time) bool {
	schedule, err := w.schedule()
	return err != nil || overdue(w, schedule, now) != ""
}

// startMode says what a newly launched runner does before it settles onto the
// cron schedule.
type startMode int

const (
	// startQuiet waits for the next scheduled fire.
	startQuiet startMode = iota
	// startCatchUp fires once when a fire was missed while nothing was
	// scheduling — a restart, a rollout, a lease that moved, or a workflow
	// another replica stored.
	startCatchUp
)

func (r *Registry) startRunner(w *Workflow, mode startMode) {
	r.mu.Lock()
	if !r.active {
		r.mu.Unlock()
		return
	}
	old := r.runners[key(w.Label, w.ID)]
	parent := r.baseCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	run := &runner{cancel: cancel, done: make(chan struct{})}
	r.runners[key(w.Label, w.ID)] = run
	r.mu.Unlock()

	label := w.Label
	id := w.ID
	if old != nil {
		old.cancel()
		r.endTicks(func(t *tick) bool { return t.key == key(label, id) })
	}
	tType := w.triggerType()

	// Only TriggerSchedule drives a ticker goroutine. Manual + event-triggered
	// workflows sit idle until Trigger is called by the API or a listener.
	if tType != TriggerSchedule {
		// Close done so StopAll / Delete don't wait.
		close(run.done)
		return
	}

	schedule, err := w.schedule()
	if err != nil {
		// Persisted descriptor was already validated on Create/Update,
		// but guard against a tampered file or a future incompatible
		// expression. Log and bail so a bad expression cannot crash the
		// runner; the workflow simply won't tick until the user fixes it.
		logger.Error("the cron of a workflow cannot be used, so its runner does not start", logs.WorkflowAttr(label, id), cronAttr(w.Cron), logs.ErrAttr(err))
		close(run.done)
		return
	}

	go func() {
		defer close(run.done)
		defer safego.Recover("workflows: runner " + label + "/" + id)

		if mode == startCatchUp {
			if reason := overdue(w, schedule, time.Now().UTC()); reason != "" {
				logger.Info("a run is overdue, so it starts now", logs.WorkflowAttr(label, id), logs.ReasonAttr(reason))
				// Through the queue rather than inline: a restart makes every
				// overdue workflow catch up at once, and the queue spreads
				// them over the fleet instead of starting them all here.
				if err := r.Trigger(ctx, label, id, triggerCatchUp, nil); err != nil {
					logger.Warn("an overdue run could not be started", logs.WorkflowAttr(label, id), logs.ErrAttr(err))
				}
			}
		}

		next := firstFire(w, schedule, time.Now().UTC())
		for {
			delay := max(time.Until(next), 0)
			logger.Info("next run scheduled", logs.WorkflowAttr(label, id), nextRunAttr(next), logs.DelayAttr(delay))
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			// Each scheduled tick runs in its own goroutine so a tick
			// that takes longer than the inter-fire delta does not block
			// later ticks of THIS workflow from starting on time, and
			// does not block any other workflow's runner (each workflow
			// has its own startRunner goroutine). runOnce claims the
			// workflow so an overlapping tick is skipped rather than run
			// concurrently.
			r.startTick(label, id)
			next = schedule.Next(time.Now().UTC())
		}
	}()
}

// runOnce performs the actual execution: one executor call per tick, carrying
// the prompt of a monoflow or the prompts of every task.
//
// A per-workflow claim on this replica plus a per-workflow lease in the bucket
// prevent the same workflow from running concurrently with itself, or while
// it moves, here or on another replica. Overlapping triggers are skipped with
// a logged warning — this protects against double-posts, double-PRs, and
// write races that would otherwise happen if a slow tick (or manual /run)
// overlapped another trigger.
func (r *Registry) runOnce(ctx context.Context, label, id, triggeredBy string, given map[string]string) (string, error) {
	orig, err := r.docs.Find(ctx, store.Key(label, id))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", fmt.Errorf("workflow %s/%s not found", label, id)
		}
		return "", fmt.Errorf("read workflow %s/%s: %w", label, id, err)
	}
	r.mu.RLock()
	exec := r.executor
	r.mu.RUnlock()
	if exec == nil {
		return "", fmt.Errorf("workflow executor not configured")
	}
	if !r.claim(key(label, id)) {
		logger.Info("run skipped: the workflow is already running or moving", logs.WorkflowAttr(label, id), logs.TriggerAttr(triggeredBy))
		return "", fmt.Errorf("workflow %s/%s is already running", label, id)
	}
	defer r.unclaim(key(label, id))
	lease := store.NewLease(r.b, runLock(label, id), store.InstanceID(), runLeaseTTL)
	held, release, acquired, err := lease.Acquire(ctx)
	switch {
	case err != nil:
		logger.Warn("no lease for a run, continuing without it", logs.WorkflowAttr(label, id), logs.ErrAttr(err))
	case !acquired:
		logger.Info("run skipped: it is running on another replica", logs.WorkflowAttr(label, id), logs.TriggerAttr(triggeredBy))
		return "", fmt.Errorf("workflow %s/%s is already running", label, id)
	default:
		defer release()
		ctx = held
	}
	// The cache can lag a move or a delete made on another replica by one refresh.
	stored, _, err := store.GetJSON[Workflow](ctx, r.b, Prefix+store.Key(label, id))
	switch {
	case errors.Is(err, store.ErrNotFound):
		logger.Info("run skipped: the workflow was moved or deleted", logs.WorkflowAttr(label, id), logs.TriggerAttr(triggeredBy))
		return "", fmt.Errorf("workflow %s/%s not found", label, id)
	case err != nil:
		logger.Warn("the workflow could not be read again, so the cached copy runs", logs.WorkflowAttr(label, id), logs.ErrAttr(err))
		stored = orig
	}
	w := *stored
	if triggeredBy == "" {
		triggeredBy = w.triggerType()
	}
	r.mu.RLock()
	jr := r.inflight
	r.mu.RUnlock()
	if strings.HasPrefix(triggeredBy, TriggerSchedule) {
		skip := ""
		switch {
		case !w.Enabled:
			skip = "it is paused"
		case jr.Waiting(ctx, JournalKind, label+"/"+id):
			skip = "an interrupted run is resumed first"
		case triggeredBy == triggerCatchUp && !w.behind(time.Now().UTC()):
			skip = "another replica finished the run that was due"
		}
		if skip != "" {
			logger.Info("run skipped", logs.WorkflowAttr(label, id), logs.TriggerAttr(triggeredBy), logs.ReasonAttr(skip))
			return "", nil
		}
	}
	given = maps.Clone(given)
	values := w.inputValues(given)
	if w.Items != nil && values[w.Items.Input] == "" {
		item, err := r.nextItem(ctx, &w)
		switch {
		case err != nil:
			r.noteItemsError(label, id, err)
			return "", err
		case strings.HasPrefix(w.LastError, itemsErrorPrefix):
			r.setItemsError(label, id, "")
		}
		if item == "" {
			logger.Info("run skipped: no new items", logs.WorkflowAttr(label, id), logs.TriggerAttr(triggeredBy))
			if strings.HasPrefix(triggeredBy, "manual") {
				r.record(ctx, label, id, RunLog{StartedAt: time.Now().UTC().Format(time.RFC3339), TriggeredBy: triggeredBy, Result: noItemsResult})
			}
			return "", nil
		}
		if given == nil {
			given = map[string]string{}
		}
		given[w.Items.Input], values[w.Items.Input] = item, item
		if w.Items.Once {
			if err := r.noteItemRun(ctx, label, id, item); err != nil {
				return "", fmt.Errorf("workflow %s/%s: recording item %s: %w", label, id, item, err)
			}
		}
	}

	ctx, inflight := jr.Begin(ctx, JournalKind, label+"/"+id, journalDetail(triggeredBy, given))

	start := time.Now()
	logger.Info("run started", logs.WorkflowAttr(label, id), logs.NameAttr(w.Name), patternAttr(w.Pattern()), logs.TriggerAttr(triggeredBy))

	entry := RunLog{
		StartedAt:   start.UTC().Format(time.RFC3339),
		TriggeredBy: triggeredBy,
		Inputs:      given,
	}

	var (
		finalResult string
		firstError  error
	)

	var item string
	if w.Items != nil {
		item = values[w.Items.Input]
	}
	steps := runSteps(&w, values)
	outcomes, runErr := exec.Run(ctx, &w, item, steps)
	ran := 0
	for _, o := range outcomes {
		if ran == len(steps) {
			break
		}
		if len(w.Tasks) > 0 {
			tr := TaskResult{Name: steps[ran].Name, DurationMS: o.Duration.Milliseconds(), Result: o.Result}
			if o.Err != nil {
				tr.Error = o.Err.Error()
			}
			entry.Tasks = append(entry.Tasks, tr)
		} else {
			finalResult = o.Result
		}
		ran++
		if o.Err != nil {
			if steps[ran-1].ContinueOnError {
				continue
			}
			// A failed task ends the chain: whatever the executor reports
			// after it is not part of this tick.
			firstError = o.Err
			break
		}
		finalResult = o.Result
	}
	switch {
	case firstError != nil:
	case runErr != nil:
		firstError = runErr
		if len(w.Tasks) > 0 && ran < len(steps) {
			entry.Tasks = append(entry.Tasks, TaskResult{Name: steps[ran].Name, Error: runErr.Error()})
		}
	case ran < len(steps):
		firstError = fmt.Errorf("the executor answered %d of %d steps", ran, len(steps))
	}

	// A run that failed with its context cancelled (shutdown, lost lease) keeps its journal entry for the next replica; one
	// that lost its session is closed, since nothing would resume it. Neither counts as a failure, or rollouts would disable it.
	cancelled := firstError != nil && ctx.Err() != nil
	interrupted := cancelled || errors.Is(firstError, ErrInterrupted) || errors.Is(runErr, ErrInterrupted)
	if cancelled {
		inflight.Interrupted()
	} else {
		defer inflight.Done()
	}

	duration := time.Since(start)
	if len(finalResult) > MaxResultChars {
		finalResult = text.TruncatePlain(finalResult, MaxResultChars) + "\n…(truncated)"
	}
	entry.DurationMS = duration.Milliseconds()
	entry.Result = finalResult
	if firstError != nil && interrupted {
		entry.Error = "interrupted after " + duration.Round(time.Second).String() + ": " + firstError.Error()
		logger.Warn("run interrupted", logs.WorkflowAttr(label, id), logs.DurationAttr(duration), leftForRecoveryAttr(cancelled), logs.ErrAttr(firstError))
	} else if firstError != nil {
		entry.Error = firstError.Error()
		logger.Error("run failed", logs.WorkflowAttr(label, id), logs.DurationAttr(duration), logs.ErrAttr(firstError))
	} else {
		logger.Info("run completed", logs.WorkflowAttr(label, id), logs.DurationAttr(duration), logs.CharsAttr(len(finalResult)))
	}

	// Record the outcome against the latest stored descriptor so an edit made
	// while the tick was running (here or on another replica) is kept. The
	// write uses its own context: the run's may already be cancelled.
	pctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	autoDisabled := false
	_, perr := r.docs.Update(pctx, store.Key(label, id), func(w *Workflow) error {
		w.LastRun = entry.StartedAt
		w.LastResult = finalResult
		if firstError != nil {
			w.LastError = entry.Error
			if !interrupted {
				w.ConsecutiveFailures++
			}
		} else {
			w.LastError = ""
			w.ConsecutiveFailures = 0
			// A successful run clears any prior auto-disable reason. (It is
			// only actually set when Enabled=false, so a clean success after a
			// user re-enables the workflow will wipe the stale banner.)
			w.DisabledReason = ""
		}
		// Auto-disable after too many consecutive failures. Only applies to
		// workflows that are currently enabled — we don't want to clobber a
		// user's manual pause with an auto-disable reason.
		autoDisabled = false
		if w.Enabled && w.ConsecutiveFailures >= MaxConsecutiveFailures {
			w.Enabled = false
			w.DisabledReason = fmt.Sprintf(
				"auto-disabled after %d consecutive failed runs. Last error: %s. "+
					"Re-enable it in the console once the underlying issue is fixed.",
				w.ConsecutiveFailures, w.LastError)
			autoDisabled = true
		}
		w.Runs = append([]RunLog{entry}, w.Runs...)
		if len(w.Runs) > MaxRunHistory {
			w.Runs = w.Runs[:MaxRunHistory]
		}
		return nil
	})
	if perr != nil {
		logger.Error("the result of a run was not stored", logs.WorkflowAttr(label, id), logs.ErrAttr(perr))
	} else if autoDisabled {
		logger.Warn("workflow paused after consecutive failures", logs.WorkflowAttr(label, id), logs.FailuresAttr(MaxConsecutiveFailures), logs.ErrAttr(firstError))
		r.stopRunner(label, id)
	}

	// Listeners wait for the resumed run when this one was cut short.
	if !cancelled {
		r.fireListeners(ctx, label, id, firstError == nil)
	}

	return finalResult, firstError
}

// fireListeners runs any workflow whose Trigger matches the just-finished
// workflow. Listeners execute in their own goroutines so a slow listener
// cannot back up the source workflow's tick loop.
func (r *Registry) fireListeners(parent context.Context, srcLabel, srcID string, ok bool) {
	wantType := TriggerOnSuccess
	if !ok {
		wantType = TriggerOnFailure
	}
	ref := srcLabel + "/" + srcID
	var listeners []struct{ label, id string }
	r.docs.Range(func(_ string, w *Workflow) {
		if w.Enabled && w.Trigger.Type == wantType && w.Trigger.Ref == ref {
			listeners = append(listeners, struct{ label, id string }{w.Label, w.ID})
		}
	})
	// Hand each listener to the queue rather than running it here: the source
	// tick's context is already winding down, and a chain of listeners would
	// otherwise all execute on whichever replica happened to run the source.
	for _, l := range listeners {
		if err := r.Trigger(context.WithoutCancel(parent), l.label, l.id, wantType+":"+ref, nil); err != nil {
			logger.Warn("a listener could not be started", logs.WorkflowAttr(l.label, l.id), logs.ErrAttr(err))
		}
	}
}

// Tasks share a session, so a later task reads the earlier answers from the
// conversation and its prompt carries no summary of them. Every prompt opens
// with the time: a run's instructions tell none, so that they stay the same
// from one run to the next.
func runSteps(w *Workflow, values map[string]string) []Step {
	if len(w.Tasks) == 0 {
		return []Step{{Prompt: withClock(text.FillPlaceholders(w.Prompt, values))}}
	}
	out := make([]Step, 0, len(w.Tasks))
	for i, t := range w.Tasks {
		if t.When != "" && !strings.EqualFold(strings.TrimSpace(values[t.When]), "true") {
			continue
		}
		if strings.TrimSpace(t.Run) != "" {
			out = append(out, scriptStep(t, values))
			continue
		}
		p := text.FillPlaceholders(t.Prompt, values)
		if i > 0 {
			p = "Current task: " + t.Name + "\n" + p
		}
		timeout, _ := taskTimeout(t.Timeout)
		out = append(out, Step{Name: t.Name, Prompt: withClock(p), Timeout: timeout, ReadOnly: t.ReadOnly, ResultSchema: t.ResultSchema, ContinueOnError: t.ContinueOnError, Subagents: t.Subagents})
	}
	return out
}

// withClock prepends the current wall-clock time to a prompt. LLMs trained
// months or years ago otherwise default to their training cutoff when asked
// to compute "yesterday" or "2 days ago" — which is the wrong baseline for
// any workflow that queries a live API for date-bounded data (AWS cost
// reports, Slack windows, commit digests, etc.). Adding the real timestamp
// to every tick is an ~80-byte prepend that fixes this for all workflows.
func withClock(prompt string) string {
	now := time.Now().UTC()
	return fmt.Sprintf(
		"Current UTC time: %s (date: %s, weekday: %s). Use THIS as today's date — do not rely on your training cutoff.\n\n---\n%s",
		now.Format("2006-01-02 15:04:05"),
		now.Format("2006-01-02"),
		now.Weekday(),
		prompt,
	)
}

func slugify(s string) string { return store.Slugify(s, "workflow") }
