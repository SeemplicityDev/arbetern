// Package dashboards provides a lightweight dashboard engine for arbetern.
//
// Each dashboard is a small JSON descriptor stored in the state bucket at
//
//	<Prefix><label>/<dashboard-id>.json
//
// The label is a free-form grouping chosen by the dashboard's owner and
// carries no behaviour.
//
// It owns a list of "data sources" (pre-defined read-only integration queries)
// and a sync interval. A goroutine per dashboard periodically re-executes the
// sources and writes the latest results back to the same document, so the
// serving layer can render a fresh view without touching the integrations
// directly.
//
// Dashboards can be created, listed, and deleted by LLM tools; they can also
// be viewed in the management console at /ui/<label>/dashboard/<id>.
//
// Sync goroutines only run on the replica holding the scheduling lease; every
// replica keeps its cache in step with the bucket, and each sync takes a
// per-dashboard lease so two replicas never refresh the same dashboard at once.
package dashboards

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	// Prefix is the object prefix dashboard descriptors are stored under.
	Prefix = "dashboards/"

	// syncLeaseTTL bounds how long a crashed replica blocks a dashboard's next sync.
	syncLeaseTTL = 90 * time.Second
	// persistTimeout bounds the write of a finished sync's results.
	persistTimeout = 30 * time.Second
	sourcesAtOnce  = 4

	// MinSyncInterval is the shortest allowed sync interval.
	MinSyncInterval = 30 * time.Second
	// MaxSyncInterval caps runaway intervals at one day.
	MaxSyncInterval = 24 * time.Hour
	// DefaultSyncInterval is used when the caller omits or provides an invalid value.
	DefaultSyncInterval = 5 * time.Minute

	// KindPrompt marks a prompt-driven dashboard. Instead of a fixed list of
	// deterministic Sources, a prompt dashboard owns a natural-language Prompt
	// that a session of the dashboard's service principal answers — like a
	// workflow — and renders the model's Markdown output.
	//
	// A prompt dashboard descriptor synced from GitOps is a TEMPLATE. When its
	// Prompt contains {{VAR}} placeholders, the template is not rendered itself;
	// the UI shows a form (one field per detected input) and each submission
	// renders a per-input INSTANCE (TemplateID set, Inputs populated). A prompt
	// dashboard with NO placeholders is self-contained and renders in place. Both
	// instances and placeholder-free templates auto-refresh on their sync ticker.
	KindPrompt = "prompt"
)

// DataSource is a single read-only query executed on each sync.
// Type identifies which integration is queried; Args carries the parameters.
type DataSource struct {
	Type string         `json:"type"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

// SourceResult is the outcome of executing a DataSource on one sync cycle.
type SourceResult struct {
	FetchedAt  string `json:"fetched_at"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
	// Content is free-form — either structured data (parsed JSON-compatible)
	// or a plain string from text-returning integration helpers.
	Content any `json:"content,omitempty"`
}

// Dashboard is the stored descriptor.
type Dashboard struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Name        string `json:"name"`
	ShortName   string `json:"short_name"`
	Description string `json:"description,omitempty"`
	// Kind distinguishes a plain sources dashboard (empty / "sources") from a
	// prompt-driven dashboard (KindPrompt). The HTML viewer switches layout
	// based on this field.
	Kind         string                  `json:"kind,omitempty"`
	SyncInterval string                  `json:"sync_interval"`
	Sources      []DataSource            `json:"sources"`
	CreatedBy    string                  `json:"created_by,omitempty"`
	CreatedAt    string                  `json:"created_at"`
	LastSync     string                  `json:"last_sync,omitempty"`
	LastError    string                  `json:"last_error,omitempty"`
	Data         map[string]SourceResult `json:"data,omitempty"`
	// Prompt is the natural-language instruction for Kind==KindPrompt
	// dashboards. It may contain {{VAR}} placeholders (declared inputs)
	// substituted at render time. Ignored for sources dashboards.
	Prompt string `json:"prompt,omitempty"`
	// TemplateID is set on a rendered INSTANCE of a prompt template and points
	// back to the template's ID. Empty on the template itself.
	TemplateID string `json:"template_id,omitempty"`
	// Inputs holds the resolved {{VAR}} values for a rendered instance
	// (var name -> value). Empty on a template.
	Inputs map[string]string `json:"inputs,omitempty"`
	// Markdown holds the model's rendered report for a prompt-dashboard
	// instance (or a placeholder-free prompt dashboard). The HTML viewer
	// renders it when Kind==KindPrompt.
	Markdown string `json:"markdown,omitempty"`
	// Source identifies how the dashboard was created. "" / "ui" =
	// interactive; "gitops" = managed by the GitOps poller.
	Source string `json:"source,omitempty"`
	// SourceRef is an informational pointer to the upstream definition
	// for non-ui sources (e.g. "<owner>/<repo>@<branch>:<path>").
	SourceRef string `json:"source_ref,omitempty"`
	// RunAs names the service principal a prompt dashboard renders as; empty means the label.
	RunAs string `json:"run_as,omitempty"`
	// Skills are the ids of the skills pinned into a prompt dashboard's render session.
	Skills []string `json:"skills,omitempty"`
	// Viewers, when set, are the only ones shown the dashboard: access-policy subjects or role:<role>.
	Viewers []string `json:"viewers,omitempty"`
}

// ServiceName is the service principal a prompt dashboard renders as: RunAs, else the label.
func (d *Dashboard) ServiceName() string { return crud.EffectiveService(d.RunAs, d.Label) }

// ViewURL returns the management-console page for this dashboard.
func (d *Dashboard) ViewURL() string {
	return crud.ViewPath("dashboard", d.Label, d.ID)
}

// Summary returns a copy without the fetched data and rendered report, for lists.
func (d *Dashboard) Summary() *Dashboard {
	cp := *d
	cp.Data = nil
	cp.Markdown = ""
	return &cp
}

// interval parses SyncInterval, returning DefaultSyncInterval on failure.
func (d *Dashboard) interval() time.Duration {
	dur, err := time.ParseDuration(d.SyncInterval)
	if err != nil || dur < MinSyncInterval {
		return DefaultSyncInterval
	}
	if dur > MaxSyncInterval {
		return MaxSyncInterval
	}
	return dur
}

// Executor runs a single DataSource and returns its content (or an error).
// Implementations live in executor.go and talk to integration clients directly.
type Executor interface {
	Execute(ctx context.Context, src DataSource) (any, error)
}

// PromptRenderer answers a prompt dashboard's substituted prompt as d's service with d's skills pinned and returns the Markdown report.
type PromptRenderer interface {
	RenderPrompt(ctx context.Context, d *Dashboard, prompt string) (string, error)
}

// runner owns the goroutine driving one dashboard's sync loop.
type runner struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Registry is the cached view of the stored dashboards plus their goroutines.
type Registry struct {
	docs *store.Documents[Dashboard]
	b    *store.Backend

	mu       sync.RWMutex
	executor Executor
	renderer PromptRenderer
	// serviceCheck, when set, vets the service name of a prompt dashboard saved by a person.
	serviceCheck func(name string) error
	runners      map[string]*runner // key: label/id
	// syncing counts the syncs in progress on this replica; no sync starts on a label/id that is syncing or in moving.
	syncing map[string]int
	moving  map[string]bool
	// baseCtx is the long-lived registry context, set by StartAll. Runner
	// goroutines derive their context from it rather than from the request
	// that created the dashboard.
	baseCtx context.Context
	// active is true between StartAll and StopAll, i.e. while this replica
	// holds the scheduling lease. Runners are only started while active.
	active bool
}

// New creates a Registry over b. Call LoadAll before serving.
func New(b *store.Backend, exec Executor) *Registry {
	return &Registry{
		docs: store.NewDocuments(b, Prefix, store.LabelKeyRe, func(d *Dashboard) error {
			if d.ID == "" || d.Label == "" || !idValidRe.MatchString(d.ID) || !labelValidRe.MatchString(d.Label) {
				return fmt.Errorf("invalid dashboard descriptor")
			}
			return nil
		}),
		b:        b,
		executor: exec,
		runners:  make(map[string]*runner),
		syncing:  make(map[string]int),
		moving:   make(map[string]bool),
	}
}

// Count is the number of stored dashboards.
func (r *Registry) Count() int { return r.docs.Len() }

// SetPromptRenderer installs the renderer prompt dashboards wait for.
func (r *Registry) SetPromptRenderer(pr PromptRenderer) {
	r.mu.Lock()
	r.renderer = pr
	r.mu.Unlock()
}

// SetServiceCheck installs the check a prompt dashboard's service name must pass when a person saves it.
func (r *Registry) SetServiceCheck(check func(name string) error) {
	r.mu.Lock()
	r.serviceCheck = check
	r.mu.Unlock()
}

// CheckService reports why name cannot be used as a dashboard's service, or nil.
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

func syncLock(k string) string { return "locks/dashboards/" + k }

func (r *Registry) begin(k string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.moving[k] || r.syncing[k] > 0 {
		return false
	}
	r.syncing[k]++
	return true
}

func (r *Registry) end(k string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.syncing[k]--; r.syncing[k] <= 0 {
		delete(r.syncing, k)
	}
}

// Re-exported so the http layer (in this same package) can keep the short
// names. The actual rules live in internal/store.
var (
	labelValidRe = store.LabelRe
	idValidRe    = store.IDRe
)

// LoadAll loads every stored dashboard into the cache. It does NOT start
// sync goroutines — call StartAll afterwards to launch them. Invalid
// documents are logged and skipped; they do not prevent startup.
func (r *Registry) LoadAll(ctx context.Context) error {
	if err := r.docs.Load(ctx); err != nil {
		return fmt.Errorf("load dashboards: %w", err)
	}
	r.docs.Range(func(_ string, d *Dashboard) {
		logger.Info("dashboard loaded", logs.DashboardAttr(d.Label, d.ID), logs.NameAttr(d.Name), logs.IntervalAttr(d.interval()))
	})
	return nil
}

// StartRefresh keeps the cache in step with dashboards written by other
// replicas every interval, and reconciles runners on the replica holding the
// scheduling lease.
func (r *Registry) StartRefresh(ctx context.Context, interval time.Duration) {
	r.docs.StartRefresh(ctx, interval, r.applyChanges)
}

// CatchUp takes over what other replicas stored before the call.
func (r *Registry) CatchUp(ctx context.Context) error { return r.docs.CatchUp(ctx) }

func (r *Registry) applyChanges(changes []store.Change[Dashboard]) {
	r.mu.RLock()
	active := r.active
	r.mu.RUnlock()
	gone := map[string]bool{}
	for _, c := range changes {
		if c.New == nil && c.Old != nil {
			gone[c.Old.ID+"@"+c.Old.CreatedAt] = true
		}
	}
	for _, c := range changes {
		switch {
		case c.New == nil:
			if c.Old != nil {
				r.stopRunner(c.Old.Label, c.Old.ID)
			}
		case !active:
		case c.Old == nil:
			r.startRunner(c.New, r.arrival(c.New, gone))
		case c.Old.SyncInterval != c.New.SyncInterval || c.Old.Kind != c.New.Kind:
			r.startRunner(c.New, startQuiet)
		}
	}
}

func (r *Registry) arrival(d *Dashboard, gone map[string]bool) startMode {
	moved := gone[d.ID+"@"+d.CreatedAt]
	r.docs.Range(func(_ string, o *Dashboard) {
		moved = moved || (o.ID == d.ID && o.Label != d.Label && o.CreatedAt == d.CreatedAt)
	})
	switch {
	case moved, d.LastSync != "":
		return startCatchUp
	case d.Source == "gitops":
		return startQuiet
	}
	return startNow
}

// StartAll launches a sync goroutine for every loaded dashboard WITHOUT
// firing an immediate sync, and marks this replica as the one that syncs.
// Intended as the server-boot (and lease-acquired) entry point: we just want
// the scheduled ticker to begin, not to blast every upstream (Jira, Datadog,
// GitHub, Chorus, …) the moment the process comes up. Dashboards that are
// explicitly refreshed via "Refresh now" or via Create will still sync
// immediately — only the boot path is lazy.
func (r *Registry) StartAll(ctx context.Context) {
	r.mu.Lock()
	r.baseCtx = ctx
	r.active = true
	r.mu.Unlock()
	r.docs.Range(func(_ string, d *Dashboard) {
		r.startRunner(d, startCatchUp)
	})
}

// Create validates, persists, and starts a new dashboard.
// It returns the stored dashboard (with generated ID and timestamps).
func (r *Registry) Create(ctx context.Context, label, createdBy string, name, shortName, description, syncInterval string, sources []DataSource) (*Dashboard, error) {
	if !labelValidRe.MatchString(label) {
		return nil, fmt.Errorf("invalid label %q", label)
	}
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("dashboard name is required")
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("at least one source is required")
	}
	if _, err := time.ParseDuration(syncInterval); err != nil {
		syncInterval = DefaultSyncInterval.String()
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	if shortName == "" {
		shortName = slugify(name)
	}
	d := &Dashboard{
		ID:           id,
		Label:        label,
		Name:         name,
		ShortName:    shortName,
		Description:  description,
		SyncInterval: syncInterval,
		Sources:      sources,
		CreatedBy:    createdBy,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if err := r.docs.Create(ctx, store.Key(label, id), d); err != nil {
		return nil, err
	}
	r.startRunner(d, startQuiet)
	r.syncNow(ctx, label, id)
	logger.Info("dashboard created", logs.DashboardAttr(label, id), logs.NameAttr(name), logs.IntervalAttr(d.interval()))
	return d, nil
}

func (r *Registry) syncNow(ctx context.Context, label, id string) {
	if err := r.Refresh(ctx, label, id); err != nil && !errors.Is(err, crud.ErrBusy) {
		logger.Warn("the first sync of a dashboard failed", logs.DashboardAttr(label, id), logs.ErrAttr(err))
	}
}

// Get returns a copy of the stored dashboard by label+id, or (nil,false) if missing.
func (r *Registry) Get(label, id string) (*Dashboard, bool) {
	return r.docs.Get(store.Key(label, id))
}

// Find returns every dashboard stored under id, one per label that holds it.
func (r *Registry) Find(id string) []*Dashboard {
	var out []*Dashboard
	r.docs.Range(func(_ string, d *Dashboard) {
		if d.ID == id {
			out = append(out, d)
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// Locate returns the dashboard with the given id. label may be empty unless several labels hold the id.
func (r *Registry) Locate(label, id string) (*Dashboard, error) {
	if label != "" {
		if d, ok := r.Get(label, id); ok {
			return d, nil
		}
		return nil, fmt.Errorf("dashboard %s/%s not found", label, id)
	}
	return crud.One("dashboard", id, r.Find(id), func(d *Dashboard) string { return d.Label })
}

// ViewersOf is who d is shown to, empty for everyone: a rendered instance follows its template while that exists.
func (r *Registry) ViewersOf(d *Dashboard) []string {
	if d.TemplateID != "" {
		if t, ok := r.Get(d.Label, d.TemplateID); ok {
			return t.Viewers
		}
	}
	return d.Viewers
}

// UpdateOpts carries the editable fields of a prompt dashboard; nil leaves a field unchanged.
type UpdateOpts struct {
	RunAs  *string
	Skills *[]string
}

// Update sets the service and the pinned skills of a prompt dashboard that is not a rendered instance.
func (r *Registry) Update(ctx context.Context, label, id string, opts UpdateOpts) (*Dashboard, error) {
	updated, err := r.docs.Update(ctx, store.Key(label, id), func(d *Dashboard) error {
		if err := applyUpdate(d, opts); err != nil {
			return err
		}
		return r.CheckService(d.ServiceName())
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("dashboard %s/%s not found", label, id)
	}
	if err != nil {
		return nil, err
	}
	logger.Info("dashboard updated", logs.DashboardAttr(label, id), logs.RunAsAttr(updated.RunAs), logs.CountAttr(len(updated.Skills)))
	return updated, nil
}

func applyUpdate(d *Dashboard, opts UpdateOpts) error {
	if d.Kind != KindPrompt {
		return fmt.Errorf("run_as and skills apply to prompt dashboards only")
	}
	if d.TemplateID != "" {
		return fmt.Errorf("dashboard %s/%s is an instance of %s; set run_as and skills on the template", d.Label, d.ID, d.TemplateID)
	}
	runAs, skills := d.RunAs, d.Skills
	if opts.RunAs != nil {
		runAs = *opts.RunAs
	}
	if opts.Skills != nil {
		skills = *opts.Skills
	}
	var err error
	d.RunAs, d.Skills, err = crud.NormalizeRun(runAs, skills)
	return err
}

// List returns all dashboards, optionally filtered by label (empty = all),
// sorted by creation time ascending.
func (r *Registry) List(label string) []*Dashboard {
	out := make([]*Dashboard, 0)
	r.docs.Range(func(_ string, d *Dashboard) {
		if label != "" && d.Label != label {
			return
		}
		out = append(out, d)
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// ListSummaries is List without fetched data and rendered reports.
func (r *Registry) ListSummaries(label string) []*Dashboard {
	list := r.List(label)
	for i, d := range list {
		list[i] = d.Summary()
	}
	return list
}

// Delete stops the sync goroutine and removes the stored descriptor.
func (r *Registry) Delete(label, id string) error {
	k := store.Key(label, id)
	if _, ok := r.docs.Get(k); !ok {
		return fmt.Errorf("dashboard %s/%s not found", label, id)
	}
	r.mu.Lock()
	run := r.runners[key(label, id)]
	delete(r.runners, key(label, id))
	r.mu.Unlock()

	if run != nil {
		run.cancel()
		// Best-effort wait so a concurrent sync finishes before we remove the document.
		select {
		case <-run.done:
		case <-time.After(2 * time.Second):
		}
	}
	if err := r.docs.Delete(context.Background(), k); err != nil {
		return fmt.Errorf("remove dashboard: %w", err)
	}
	logger.Info("dashboard deleted", logs.DashboardAttr(label, id))
	return nil
}

// Move stores the dashboard and the instances rendered from it under newLabel with everything else kept, unless one of them is refreshing.
func (r *Registry) Move(ctx context.Context, label, id, newLabel string) (*Dashboard, error) {
	if err := crud.CheckLabel(newLabel); err != nil {
		return nil, err
	}
	d, ok := r.Get(label, id)
	if !ok {
		return nil, fmt.Errorf("dashboard %s/%s %w", label, id, crud.ErrNotFound)
	}
	if err := r.checkMovable(d); err != nil {
		return nil, err
	}
	if newLabel == label {
		return d, nil
	}
	// Instances go first, so a move cut short leaves the template behind and a retry finishes it.
	ids := append(r.instanceIDs(label, id), id)
	for _, x := range ids {
		if _, taken := r.Get(newLabel, x); taken {
			return nil, fmt.Errorf("dashboard %s/%s cannot move: %s/%s %w", label, id, newLabel, x, crud.ErrTaken)
		}
	}
	release, err := r.hold(ctx, label, newLabel, ids)
	if errors.Is(err, crud.ErrBusy) {
		return nil, fmt.Errorf("dashboard %s/%s cannot move while %w: it or one of its instances is refreshing; try again once that has finished", label, id, err)
	}
	if err != nil {
		return nil, fmt.Errorf("dashboard %s/%s cannot move: %w", label, id, err)
	}
	var moved []*Dashboard
	defer func() {
		release()
		for _, m := range moved {
			r.stopRunner(label, m.ID)
			r.startRunner(m, startCatchUp)
		}
	}()
	for _, x := range ids {
		m, err := crud.Relocate(ctx, r.b, r.docs, store.Key(label, x), store.Key(newLabel, x), func(d *Dashboard) { d.Label = newLabel })
		if errors.Is(err, crud.ErrTaken) {
			return nil, fmt.Errorf("dashboard %s/%s cannot move: %s/%s %w", label, id, newLabel, x, err)
		}
		if err != nil {
			return nil, fmt.Errorf("move dashboard %s/%s to %s: %w", label, x, newLabel, err)
		}
		moved = append(moved, m)
	}
	logger.Info("dashboard moved to another label", logs.DashboardAttr(label, id), logs.LabelAttr(newLabel), instancesAttr(len(ids)-1))
	return moved[len(moved)-1], nil
}

func (r *Registry) checkMovable(d *Dashboard) error {
	if d.TemplateID == "" {
		return nil
	}
	if _, ok := r.Get(d.Label, d.TemplateID); !ok {
		return nil
	}
	return fmt.Errorf("dashboard %s/%s is an instance of %s: move the template and its instances move with it", d.Label, d.ID, d.TemplateID)
}

func (r *Registry) instanceIDs(label, templateID string) []string {
	var ids []string
	r.docs.Range(func(_ string, d *Dashboard) {
		if d.Label == label && d.TemplateID == templateID {
			ids = append(ids, d.ID)
		}
	})
	sort.Strings(ids)
	return ids
}

func (r *Registry) hold(ctx context.Context, label, newLabel string, ids []string) (release func(), err error) {
	var keys []string
	for _, id := range ids {
		keys = append(keys, key(label, id), key(newLabel, id))
	}
	r.mu.Lock()
	for _, k := range keys {
		if r.syncing[k] > 0 || r.moving[k] {
			r.mu.Unlock()
			return nil, crud.ErrBusy
		}
	}
	for _, k := range keys {
		r.moving[k] = true
	}
	r.mu.Unlock()
	release = func() {
		r.mu.Lock()
		for _, k := range keys {
			delete(r.moving, k)
		}
		r.mu.Unlock()
	}
	for _, k := range keys {
		_, free, ok, err := store.NewLease(r.b, syncLock(k), store.InstanceID(), syncLeaseTTL).Acquire(ctx)
		if err != nil || !ok {
			release()
			if err != nil {
				return nil, fmt.Errorf("lock %s: %w", k, err)
			}
			return nil, crud.ErrBusy
		}
		prev := release
		release = func() { free(); prev() }
	}
	return release, nil
}

// StopAll cancels every sync goroutine and stops new ones from starting until
// StartAll runs again. Safe to call at shutdown.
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
}

// UpsertSpec is the declarative shape used by id-stable callers (e.g. the
// GitOps syncer). All fields replace the stored value; runtime bookkeeping
// (Data, LastSync, LastError, Account) is preserved across updates.
type UpsertSpec struct {
	ID           string
	Label        string
	Name         string
	ShortName    string // slugified from Name when empty
	Description  string
	Kind         string
	SyncInterval string
	Sources      []DataSource
	Prompt       string // required when Kind==KindPrompt
	RunAs        string // prompt dashboards only
	Skills       []string
	Viewers      []string
	CreatedBy    string // applied only on first create
	Source       string
	SourceRef    string
}

// UpsertFromSpec creates a dashboard at spec.ID or replaces the existing
// one in place. Returns changed=false when the spec matches the stored copy.
// The sync runner is restarted only when the schedule or sources actually
// change so a no-op tick does not bounce live syncs.
func (r *Registry) UpsertFromSpec(ctx context.Context, spec UpsertSpec) (d *Dashboard, changed bool, err error) {
	if !labelValidRe.MatchString(spec.Label) {
		return nil, false, fmt.Errorf("invalid label %q", spec.Label)
	}
	if spec.RunAs, spec.Skills, err = crud.NormalizeRun(spec.RunAs, spec.Skills); err != nil {
		return nil, false, err
	}
	if spec.Kind != KindPrompt && (spec.RunAs != "" || len(spec.Skills) > 0) {
		return nil, false, fmt.Errorf("run_as and skills apply to prompt dashboards only")
	}
	if spec.Viewers, err = access.NormalizeAudience(spec.Viewers); err != nil {
		return nil, false, fmt.Errorf("viewers: %w", err)
	}
	if !idValidRe.MatchString(spec.ID) {
		return nil, false, fmt.Errorf("invalid dashboard id %q", spec.ID)
	}
	if strings.TrimSpace(spec.Name) == "" {
		return nil, false, fmt.Errorf("dashboard name is required")
	}
	if spec.Kind == KindPrompt {
		if strings.TrimSpace(spec.Prompt) == "" {
			return nil, false, fmt.Errorf("prompt dashboard requires a prompt")
		}
	} else if len(spec.Sources) == 0 {
		return nil, false, fmt.Errorf("at least one source is required")
	}
	interval := strings.TrimSpace(spec.SyncInterval)
	if interval == "" {
		interval = DefaultSyncInterval.String()
	} else if _, e := time.ParseDuration(interval); e != nil {
		interval = DefaultSyncInterval.String()
	}
	shortName := spec.ShortName
	if shortName == "" {
		shortName = slugify(spec.Name)
	}

	k := store.Key(spec.Label, spec.ID)
	if _, exists := r.docs.Get(k); !exists {
		nd := &Dashboard{
			ID:           spec.ID,
			Label:        spec.Label,
			Name:         spec.Name,
			ShortName:    shortName,
			Description:  spec.Description,
			Kind:         spec.Kind,
			SyncInterval: interval,
			Sources:      spec.Sources,
			Prompt:       spec.Prompt,
			RunAs:        spec.RunAs,
			Skills:       spec.Skills,
			Viewers:      spec.Viewers,
			CreatedBy:    spec.CreatedBy,
			CreatedAt:    time.Now().UTC().Format(time.RFC3339),
			Source:       spec.Source,
			SourceRef:    spec.SourceRef,
		}
		err := r.docs.Create(ctx, k, nd)
		if err == nil {
			r.startRunner(nd, startQuiet)
			logger.Info("dashboard created by a sync", logs.DashboardAttr(spec.Label, spec.ID), logs.NameAttr(spec.Name), logs.ManagedByAttr(spec.Source))
			return nd, true, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return nil, false, err
		}
	}

	specHash := upsertFingerprint(spec, interval, shortName)
	var orig Dashboard
	updated, err := r.docs.Update(ctx, k, func(d *Dashboard) error {
		orig = *d
		if upsertFingerprint(specFromDashboard(d), d.SyncInterval, d.ShortName) == specHash {
			return errUnchanged
		}
		d.Name = spec.Name
		d.ShortName = shortName
		d.Description = spec.Description
		d.Kind = spec.Kind
		d.SyncInterval = interval
		d.Sources = append([]DataSource(nil), spec.Sources...)
		d.Prompt = spec.Prompt
		d.RunAs = spec.RunAs
		d.Skills = spec.Skills
		d.Viewers = spec.Viewers
		d.Source = spec.Source
		d.SourceRef = spec.SourceRef
		return nil
	})
	if errors.Is(err, errUnchanged) {
		return &orig, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if orig.SyncInterval != updated.SyncInterval {
		r.startRunner(updated, startQuiet)
	}
	// An instance keeps a copy of its template's viewers, which applies once the template is gone.
	if !slices.Equal(orig.Viewers, updated.Viewers) {
		for _, id := range r.instanceIDs(updated.Label, updated.ID) {
			r.record(updated.Label, id, func(d *Dashboard) { d.Viewers = updated.Viewers })
		}
	}
	logger.Info("dashboard updated by a sync", logs.DashboardAttr(spec.Label, spec.ID), logs.NameAttr(spec.Name), logs.ManagedByAttr(spec.Source))
	return updated, true, nil
}

var errUnchanged = errors.New("unchanged")

// ListBySource returns copies of dashboards whose Source equals src.
func (r *Registry) ListBySource(src string) []*Dashboard {
	out := make([]*Dashboard, 0)
	r.docs.Range(func(_ string, d *Dashboard) {
		if d.Source == src {
			out = append(out, d)
		}
	})
	return out
}

// upsertFingerprint hashes the fields that should trigger a write so
// no-op reconciles do not bounce the runner or rewrite the descriptor.
func upsertFingerprint(spec UpsertSpec, interval, shortName string) string {
	type fp struct {
		Name, ShortName, Description, Kind, SyncInterval, Source, SourceRef, Prompt string
		Sources                                                                     []DataSource
		RunAs                                                                       string
		Skills, Viewers                                                             []string
	}
	body, _ := json.Marshal(fp{
		Name:         spec.Name,
		ShortName:    shortName,
		Description:  spec.Description,
		Kind:         spec.Kind,
		SyncInterval: interval,
		Source:       spec.Source,
		SourceRef:    spec.SourceRef,
		Prompt:       spec.Prompt,
		Sources:      spec.Sources,
		RunAs:        spec.RunAs,
		Skills:       spec.Skills,
		Viewers:      spec.Viewers,
	})
	return string(body)
}

func specFromDashboard(d *Dashboard) UpsertSpec {
	return UpsertSpec{
		ID:           d.ID,
		Label:        d.Label,
		Name:         d.Name,
		ShortName:    d.ShortName,
		Description:  d.Description,
		Kind:         d.Kind,
		SyncInterval: d.SyncInterval,
		Sources:      d.Sources,
		Prompt:       d.Prompt,
		RunAs:        d.RunAs,
		Skills:       d.Skills,
		Viewers:      d.Viewers,
		CreatedBy:    d.CreatedBy,
		Source:       d.Source,
		SourceRef:    d.SourceRef,
	}
}

// overdue reports a dashboard whose stored data is already older than its own
// interval. A dashboard that has never synced counts as overdue.
func overdue(d *Dashboard, interval time.Duration, now time.Time) bool {
	if d.LastSync == "" {
		return true
	}
	last, err := time.Parse(time.RFC3339, d.LastSync)
	if err != nil {
		return true
	}
	return now.Sub(last.UTC()) >= interval
}

// stagger spreads catch-up syncs deterministically by dashboard, so the same
// dashboard lands in the same slot on every replica and the fleet does not
// converge on one instant.
func stagger(key string) time.Duration {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return time.Duration(h.Sum32()%uint32(catchUpStagger/time.Second)) * time.Second
}

// startMode says what a newly launched runner does before it settles onto its
// interval.
type startMode int

const (
	// startQuiet waits for the next tick.
	startQuiet startMode = iota
	// startNow syncs immediately, for a new dashboard another replica stored without data.
	startNow
	// startCatchUp syncs once, after a short stagger, when the dashboard's
	// data is already older than its interval — the state a restart or a
	// rollout leaves behind.
	startCatchUp
)

// catchUpStagger spreads boot catch-up syncs so a restart does not put every
// dashboard's upstream — Jira, Datadog, GitHub, Chorus — under one burst.
const catchUpStagger = 90 * time.Second

// startRunner launches the sync goroutine for d. Replaces any existing runner.
// It does nothing on a replica that does not hold the scheduling lease.
func (r *Registry) startRunner(d *Dashboard, mode startMode) {
	r.mu.Lock()
	if !r.active {
		r.mu.Unlock()
		return
	}
	if old, ok := r.runners[key(d.Label, d.ID)]; ok {
		old.cancel()
	}
	parent := r.baseCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	run := &runner{cancel: cancel, done: make(chan struct{})}
	r.runners[key(d.Label, d.ID)] = run
	r.mu.Unlock()

	label := d.Label
	id := d.ID
	interval := d.interval()

	// Guarded per sync, not per goroutine: a panicking refresh must not end the
	// ticker and leave this dashboard permanently stale.
	sync := func() {
		safego.Run("dashboards: sync "+label+"/"+id, func() { r.syncOne(ctx, label, id) })
	}

	go func() {
		defer close(run.done)
		defer safego.Recover("dashboards: runner " + label + "/" + id)
		switch mode {
		case startNow:
			sync()
		case startCatchUp:
			// Boot with data already past its interval: the tick that would
			// have refreshed it was missed while nothing was scheduling, so
			// the dashboard would otherwise serve stale data for a whole
			// further interval.
			if !overdue(d, interval, time.Now().UTC()) {
				break
			}
			logger.Info("a dashboard is catching up", logs.DashboardAttr(label, id), lastSyncAttr(d.LastSync), logs.IntervalAttr(interval))
			select {
			case <-ctx.Done():
				return
			case <-time.After(stagger(label + "/" + id)):
			}
			sync()
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sync()
			}
		}
	}()
}

// syncOne re-executes all sources for a dashboard and stores the results
// against the latest descriptor. A per-dashboard lease keeps two replicas
// from refreshing the same dashboard at once.
func (r *Registry) syncOne(ctx context.Context, label, id string) {
	k := key(label, id)
	if !r.begin(k) {
		return
	}
	defer r.end(k)
	d, ok := r.docs.Get(store.Key(label, id))
	if !ok {
		return
	}
	held, release, ok := r.lock(ctx, label, id)
	if !ok {
		logger.Info("sync skipped: the dashboard is syncing on another replica", logs.DashboardAttr(label, id))
		return
	}
	defer release()
	r.sync(held, label, id, d)
}

// Refresh syncs a dashboard now, in the background, and leaves its schedule as it is.
func (r *Registry) Refresh(ctx context.Context, label, id string) error {
	d, ok := r.Get(label, id)
	if !ok {
		return fmt.Errorf("dashboard %s/%s %w", label, id, crud.ErrNotFound)
	}
	if d.Kind == KindPrompt && d.TemplateID == "" && len(text.Placeholders(d.Prompt)) > 0 {
		return fmt.Errorf("dashboard %s/%s is a template: render it with its inputs instead", label, id)
	}
	k := key(label, id)
	busy := fmt.Errorf("dashboard %s/%s cannot refresh while %w: try again once its sync has finished", label, id, crud.ErrBusy)
	if !r.begin(k) {
		return busy
	}
	// The lease outlives the request, so it is not taken with the request's context.
	held, release, ok := r.lock(context.WithoutCancel(ctx), label, id)
	if !ok {
		r.end(k)
		return busy
	}
	logger.Info("refreshing a dashboard", logs.DashboardAttr(label, id))
	safego.Go("dashboards: refresh "+k, func() {
		defer r.end(k)
		defer release()
		r.sync(held, label, id, d)
	})
	return nil
}

// lock takes the dashboard's sync lease; when the store cannot answer, the sync goes ahead without it.
func (r *Registry) lock(ctx context.Context, label, id string) (context.Context, func(), bool) {
	held, release, acquired, err := store.NewLease(r.b, syncLock(key(label, id)), store.InstanceID(), syncLeaseTTL).Acquire(ctx)
	switch {
	case err != nil:
		logger.Warn("no lease for a sync, continuing without it", logs.DashboardAttr(label, id), logs.ErrAttr(err))
		return ctx, func() {}, true
	case !acquired:
		return nil, nil, false
	}
	return held, release, true
}

func (r *Registry) sync(ctx context.Context, label, id string, d *Dashboard) {
	// The cache can lag a move or a delete made on another replica by one refresh.
	stored, _, err := store.GetJSON[Dashboard](ctx, r.b, Prefix+store.Key(label, id))
	switch {
	case errors.Is(err, store.ErrNotFound):
		return
	case err != nil:
		logger.Warn("the dashboard could not be read again, so the cached copy syncs", logs.DashboardAttr(label, id), logs.ErrAttr(err))
	default:
		d = stored
	}

	// Prompt-driven dashboards render through the prompt renderer, not the
	// source executor.
	if d.Kind == KindPrompt {
		r.syncPrompt(ctx, label, id, d)
		return
	}

	results := make([]SourceResult, len(d.Sources))
	safego.Each("dashboards: source of "+label+"/"+id, len(d.Sources), sourcesAtOnce, func(i int) {
		results[i] = SourceResult{Error: "the source could not be read"}
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		content, err := r.executor.Execute(ctx, d.Sources[i])
		res := SourceResult{
			FetchedAt:  time.Now().UTC().Format(time.RFC3339),
			DurationMS: time.Since(start).Milliseconds(),
			Content:    content,
		}
		if err != nil {
			res.Error = err.Error()
			res.Content = nil
		}
		results[i] = res
	})
	if ctx.Err() != nil {
		return
	}
	data := make(map[string]SourceResult, len(d.Sources))
	for i, src := range d.Sources {
		title := src.Name
		if title == "" {
			title = fmt.Sprintf("%s_%d", src.Type, i)
		}
		data[title] = results[i]
	}
	syncedAt := time.Now().UTC().Format(time.RFC3339)
	r.record(label, id, func(d *Dashboard) {
		d.Data = data
		d.LastSync = syncedAt
		d.LastError = ""
	})
}

// record applies fn to the latest stored descriptor. It uses its own context
// so a sync whose context was cancelled after the work finished still lands.
func (r *Registry) record(label, id string, fn func(*Dashboard)) {
	pctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	_, err := r.docs.Update(pctx, store.Key(label, id), func(d *Dashboard) error {
		fn(d)
		return nil
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		logger.Error("the data of a dashboard was not stored", logs.DashboardAttr(label, id), logs.ErrAttr(err))
	}
}

// newID generates an 8-byte URL-safe hex identifier.
func newID() (string, error) { return store.NewID() }

func slugify(s string) string { return store.Slugify(s, "dashboard") }

// InstanceSlug builds the id suffix for a rendered instance from its input
// values (sorted by key for determinism). Falls back to "default" when there
// are no inputs.
func InstanceSlug(inputs map[string]string) string {
	if len(inputs) == 0 {
		return "default"
	}
	keys := make([]string, 0, len(inputs))
	for k := range inputs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, store.Slugify(inputs[k], "v"))
	}
	return strings.Join(parts, "-")
}

// instanceID composes a rendered instance's id from its template id and input
// slug. The slug is derived from request-supplied values, so the result is
// capped at store.MaxSegment: an over-long id is rejected by the store on
// write, and any that slipped through would be dropped as an invalid
// descriptor on the next load. Truncated ids are disambiguated with a hash of
// the full slug so distinct inputs keep distinct — and stable — instances.
func instanceID(templateID, slug string) string {
	id := templateID + "-" + slug
	if len(id) <= store.MaxSegment {
		return id
	}
	sum := sha256.Sum256([]byte(slug))
	suffix := "-" + hex.EncodeToString(sum[:4])
	head := templateID + "-"
	if len(head)+len(suffix) > store.MaxSegment {
		head = head[:store.MaxSegment-len(suffix)]
	}
	keep := store.MaxSegment - len(head) - len(suffix)
	return strings.TrimRight(head+slug[:keep], "-") + suffix
}

// buildPromptInstance builds a rendered-instance shell for a prompt template
// with the given input values. Markdown is empty — it is populated by the
// first sync. The ID is slug-derived so re-rendering the same inputs
// overwrites the same instance.
func buildPromptInstance(tmpl *Dashboard, inputs map[string]string, createdBy string) *Dashboard {
	now := time.Now().UTC().Format(time.RFC3339)
	name := tmpl.Name
	if values := instanceLabel(inputs); values != "" {
		name = tmpl.Name + " — " + values
	}
	inst := &Dashboard{
		ID:           instanceID(tmpl.ID, InstanceSlug(inputs)),
		Label:        tmpl.Label,
		Name:         name,
		ShortName:    tmpl.ShortName,
		Description:  tmpl.Description,
		Kind:         KindPrompt,
		SyncInterval: tmpl.SyncInterval,
		Prompt:       tmpl.Prompt, // snapshot; live template prompt preferred at render
		TemplateID:   tmpl.ID,
		Inputs:       inputs,
		RunAs:        tmpl.RunAs,
		Skills:       tmpl.Skills,
		Viewers:      tmpl.Viewers,
		CreatedBy:    createdBy,
		CreatedAt:    now,
	}
	if inst.SyncInterval == "" {
		inst.SyncInterval = DefaultSyncInterval.String()
	}
	return inst
}

// instanceLabel renders input values as a human label (values joined by " · ").
func instanceLabel(inputs map[string]string) string {
	if len(inputs) == 0 {
		return ""
	}
	keys := make([]string, 0, len(inputs))
	for k := range inputs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, inputs[k])
	}
	return strings.Join(parts, " · ")
}

// RenderInstance creates (or overwrites) a rendered instance of the prompt
// template templateID with the given input values, starts its refresh ticker,
// and fires an immediate render. It returns the instance shell straight away
// (Markdown still empty); the caller polls the instance through the API until
// the first render lands. This mirrors the workflow "run now" fire-and-forget flow.
//
// interval overrides the instance's auto-refresh cadence when non-empty and a
// valid Go duration; otherwise the template's sync_interval is inherited.
func (r *Registry) RenderInstance(ctx context.Context, label, templateID string, inputs map[string]string, interval string) (*Dashboard, error) {
	tmpl, ok := r.Get(label, templateID)
	if !ok {
		return nil, fmt.Errorf("prompt dashboard %s/%s not found", label, templateID)
	}
	if tmpl.Kind != KindPrompt {
		return nil, fmt.Errorf("dashboard %s/%s is not a prompt dashboard", label, templateID)
	}
	if tmpl.TemplateID != "" {
		return nil, fmt.Errorf("dashboard %s/%s is already an instance, not a template", label, templateID)
	}
	if err := r.CheckService(tmpl.ServiceName()); err != nil {
		return nil, err
	}
	required := text.Placeholders(tmpl.Prompt)
	for _, name := range required {
		found := false
		for k, v := range inputs {
			if strings.EqualFold(k, name) && strings.TrimSpace(v) != "" {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("missing value for input %q", name)
		}
	}
	inst := buildPromptInstance(tmpl, inputs, tmpl.CreatedBy)
	if s := strings.TrimSpace(interval); s != "" {
		if _, err := time.ParseDuration(s); err == nil {
			inst.SyncInterval = s
		}
	}
	k := store.Key(label, inst.ID)
	scheduled := ""
	err := r.docs.Create(ctx, k, inst)
	if errors.Is(err, store.ErrConflict) {
		_, err = r.docs.Update(ctx, k, func(d *Dashboard) error {
			scheduled = d.SyncInterval
			*d = *inst
			return nil
		})
	}
	if err != nil {
		return nil, err
	}
	// Restarting the runner would cancel a render of this instance that is already under way.
	if scheduled != inst.SyncInterval {
		r.startRunner(inst, startQuiet)
	}
	r.syncNow(ctx, label, inst.ID)
	logger.Info("rendering an instance of a template", logs.DashboardAttr(label, inst.ID), templateAttr(templateID))
	cp := *inst
	return &cp, nil
}

// Templates with unresolved {{VAR}} placeholders render only as instances; an instance follows its live template when there is one.
func (r *Registry) syncPrompt(ctx context.Context, label, id string, d *Dashboard) {
	isInstance := d.TemplateID != ""
	prompt := d.Prompt
	if isInstance {
		if tmpl, ok := r.Get(label, d.TemplateID); ok {
			if strings.TrimSpace(tmpl.Prompt) != "" {
				prompt = tmpl.Prompt
			}
			d.RunAs, d.Skills, d.Viewers = tmpl.RunAs, tmpl.Skills, tmpl.Viewers
		}
		prompt = text.FillPlaceholders(prompt, d.Inputs)
	} else if len(text.Placeholders(prompt)) > 0 {
		// Template with declared inputs — rendered per-instance, not in place.
		return
	}

	r.mu.RLock()
	renderer := r.renderer
	r.mu.RUnlock()
	if renderer == nil {
		return
	}

	md, err := renderer.RenderPrompt(ctx, d, prompt)
	if err != nil && ctx.Err() != nil {
		return
	}
	syncedAt := time.Now().UTC().Format(time.RFC3339)
	r.record(label, id, func(d *Dashboard) {
		d.LastSync = syncedAt
		if err != nil {
			d.LastError = err.Error()
			return
		}
		d.Markdown = strings.TrimSpace(md)
		d.LastError = ""
	})
}
