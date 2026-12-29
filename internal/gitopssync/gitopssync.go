// Package gitopssync is the shared core of the GitOps reconcilers. On a fixed
// interval it reads the JSON descriptors under `<basePath>` of a remote GitHub
// repository, and delegates the kind-specific parsing and upsert to a Backend
// implementation.
//
// One Syncer reconciles one Backend. Its callers (workflows/gitopssync,
// dashboards/gitopssync, projects/gitopssync and skills/gitopssync) are thin
// adapters that build a Backend from their respective registries.
package gitopssync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

// SourceMarker is the value written into the entity's Source field for
// every item upserted by a Syncer. Every kind uses the same marker so prune
// logic and UI badges can identify them.
const SourceMarker = "gitops"

// Config drives one Syncer.
type Config struct {
	Owner    string        // GitHub repo owner; empty resolves to the bot's owner.
	Repo     string        // GitHub repo name. Required.
	Branch   string        // Empty == repo default branch.
	BasePath string        // Empty falls back to arbetern/<kind>.
	Interval time.Duration // Defaults to 5m, minimum 30s.
	Prune    bool          // When true, locally-managed items missing from git are deleted.
}

// BasePath is the folder a kind is synced from: the configured one, or arbetern/<kind> when none is set.
func BasePath(configured, kind string) string {
	if strings.TrimSpace(configured) == "" {
		configured = "arbetern/" + kind
	}
	return strings.Trim(configured, "/")
}

// PollInterval is how often a sync polls: the configured interval, or five minutes when none is set, and never under 30 seconds.
func PollInterval(configured time.Duration) time.Duration {
	if configured <= 0 {
		return 5 * time.Minute
	}
	return max(configured, 30*time.Second)
}

// ManagedItem is the minimal view a Backend exposes for its currently
// gitops-managed entries. Used for prune diffs and log output.
type ManagedItem struct {
	Label string
	ID    string
	Name  string
	// Path is the repository path the item was last synced from, when it is known.
	Path string
}

// FetchFunc fetches the contents of another file referenced from a
// descriptor during Parse. `ref` is either:
//
//   - a path relative to the directory of the descriptor being parsed
//     (e.g. "./prompt.md", "prompt.md", "../shared/prompt.md"), or
//   - a repo-absolute path starting with "/", or
//   - an absolute https://github.com/<owner>/<repo>/blob/<ref>/<path> URL
//     (cross-repo / cross-branch references).
//
// The fetcher is scoped to the reconcile that produced it and is safe to
// call only from within Parse.
type FetchFunc func(ctx context.Context, ref string) (string, error)

// Backend is the kind-specific glue between the generic reconcile loop
// and a concrete registry. Implementations are expected to be small.
type Backend interface {
	// Kind names what is synced, such as "workflows"; the syncer logs as "<kind>/gitopssync".
	Kind() string
	// Parse decodes the descriptor at repoPath into its label (see
	// ResolveLabel), its id and the closure that writes it to the registry.
	// An empty id skips the file; an error comes with the id when the file names one.
	// Several descriptors are parsed at once.
	Parse(ctx context.Context, repoPath string, body []byte, fetch FetchFunc) (label, id string, upsert UpsertFunc, err error)
	// ListManaged returns the current set of items managed by this Backend
	// (Source field == SourceMarker). Used for prune diffs.
	ListManaged() []ManagedItem
	// Delete removes a managed item from the registry. Called only when
	// Config.Prune is true.
	Delete(label, id string) error
	// Move stores the managed item label/id under newLabel with its history and state, and removes it from label.
	Move(ctx context.Context, label, id, newLabel string) error
}

// UpsertFunc applies one parsed item to the registry. changed reports
// whether the on-disk descriptor actually differed from the existing copy
// (false = no-op, useful so the syncer can tally unchanged items). warning
// is a problem with an item that was applied all the same; it is shown in
// the sync status and never fails the reconcile.
type UpsertFunc func(ctx context.Context, sourceRef string) (changed bool, warning string, err error)

// ResolveLabel is the label a descriptor syncs under: its "label" field, else its "run_as".
func ResolveLabel(label, runAs string) (string, error) {
	for _, f := range [...]struct{ name, value string }{{"label", label}, {"run_as", runAs}} {
		v := strings.TrimSpace(f.value)
		if v == "" {
			continue
		}
		if !store.LabelRe.MatchString(v) {
			return "", fmt.Errorf("%s %q is not a valid label (lowercase letters, digits and hyphens, at most %d characters)", f.name, v, store.MaxSegment)
		}
		return v, nil
	}
	return "", errors.New(`no label: a descriptor needs "label" or "run_as"`)
}

// DecodeStrict reads a descriptor into v, refusing unknown fields; the id is empty when it names none.
func DecodeStrict(body []byte, v any) (id string, err error) {
	var named struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &named); err != nil {
		return "", fmt.Errorf("parse: %w", err)
	}
	if strings.TrimSpace(named.ID) == "" {
		return "", nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return named.ID, fmt.Errorf("parse: %w", err)
	}
	return named.ID, nil
}

// Syncer is the long-lived reconcile loop.
type Syncer struct {
	cfg     Config
	gh      *github.Client
	backend Backend
	log     *slog.Logger

	// runMu serialises reconcile() so a manual SyncNow can never overlap
	// with the periodic tick.
	runMu sync.Mutex
	tree  *tree // guarded by runMu

	mu       sync.Mutex
	stop     chan struct{}
	stopped  chan struct{}
	lastErr  error
	lastSync time.Time
	managed  map[string]string // label/id -> repo path from last successful sync
	warnings map[string]string // label/id -> problem with an item the last sync applied
	failed   map[string]string // repo path -> why the last sync did not apply the descriptor
	moved    map[string]string // old label/id -> new label/id, from the last sync that moved anything
	movedAt  time.Time
	owner    string // resolved repo owner (cached for SyncNow)
	running  bool   // a reconcile is currently in progress
	onStatus func(Status)
}

// Status is a UI-facing snapshot of the syncer's configuration and the
// most recent reconcile result.
type Status struct {
	Owner     string    `json:"owner"`
	Repo      string    `json:"repo"`
	Branch    string    `json:"branch"`
	BasePath  string    `json:"base_path"`
	Interval  string    `json:"interval"`
	Prune     bool      `json:"prune"`
	LastSync  time.Time `json:"last_sync"`
	LastError string    `json:"last_error,omitempty"`
	Managed   int       `json:"managed"`
	Running   bool      `json:"running"`
	// Warnings maps "<label>/<id>" to a problem with an item that was synced all the same.
	Warnings map[string]string `json:"warnings,omitempty"`
	// Failed maps the path of each descriptor the last sync did not apply to the reason; what it synced before stays stored.
	Failed map[string]string `json:"failed,omitempty"`
	// Moved maps the old "<label>/<id>" of each item the last sync that moved anything moved to its new one; MovedAt is when.
	Moved   map[string]string `json:"moved,omitempty"`
	MovedAt time.Time         `json:"moved_at,omitzero"`
}

// New validates cfg and returns a Syncer. Call Start to begin polling.
func New(cfg Config, gh *github.Client, backend Backend) (*Syncer, error) {
	if gh == nil {
		return nil, errors.New("github client is required")
	}
	if backend == nil {
		return nil, errors.New("backend is required")
	}
	if strings.TrimSpace(cfg.Repo) == "" {
		return nil, errors.New("gitopssync: Repo is required")
	}
	kind := strings.TrimSpace(backend.Kind())
	if kind == "" {
		kind = "workflows"
	}
	cfg.BasePath = BasePath(cfg.BasePath, kind)
	cfg.Interval = PollInterval(cfg.Interval)
	return &Syncer{
		cfg:     cfg,
		gh:      gh,
		backend: backend,
		log:     logs.For(kind + "/gitopssync"),
		managed: make(map[string]string),
	}, nil
}

// Start runs the first reconcile immediately, then polls on Interval until
// Stop is called or ctx is cancelled. A Syncer may be started again after its
// loop has ended.
func (s *Syncer) Start(ctx context.Context) {
	s.mu.Lock()
	s.stop = make(chan struct{})
	s.stopped = make(chan struct{})
	stop, stopped := s.stop, s.stopped
	s.mu.Unlock()
	go s.run(ctx, stop, stopped)
}

// OnStatus registers fn to receive a status snapshot whenever a reconcile
// starts or finishes, so the status can be shared with other replicas.
func (s *Syncer) OnStatus(fn func(Status)) {
	s.mu.Lock()
	s.onStatus = fn
	s.mu.Unlock()
}

func (s *Syncer) notify() {
	s.mu.Lock()
	fn := s.onStatus
	s.mu.Unlock()
	if fn != nil {
		fn(s.Status())
	}
}

func (s *Syncer) setRunning(running bool) {
	s.mu.Lock()
	s.running = running
	s.mu.Unlock()
	s.notify()
}

// Status returns a snapshot suitable for serving over HTTP.
func (s *Syncer) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{
		Owner:    s.owner,
		Repo:     s.cfg.Repo,
		Branch:   s.cfg.Branch,
		BasePath: s.cfg.BasePath,
		Interval: s.cfg.Interval.String(),
		Prune:    s.cfg.Prune,
		LastSync: s.lastSync,
		Managed:  len(s.managed),
		Running:  s.running,
	}
	if s.cfg.Owner != "" {
		st.Owner = s.cfg.Owner
	}
	if s.lastErr != nil {
		st.LastError = s.lastErr.Error()
	}
	if len(s.warnings) > 0 {
		st.Warnings = maps.Clone(s.warnings)
	}
	if len(s.failed) > 0 {
		st.Failed = maps.Clone(s.failed)
	}
	if len(s.moved) > 0 {
		st.Moved, st.MovedAt = maps.Clone(s.moved), s.movedAt
	}
	return st
}

// SyncNow triggers an out-of-band reconcile and blocks until it
// completes (or the context is cancelled). It is safe to call
// concurrently with the periodic loop — runMu serialises both paths.
func (s *Syncer) SyncNow(ctx context.Context) error {
	s.runMu.Lock()
	defer s.runMu.Unlock()

	s.mu.Lock()
	owner := s.owner
	if owner == "" {
		owner = s.cfg.Owner
	}
	s.mu.Unlock()
	s.setRunning(true)
	defer s.setRunning(false)

	if owner == "" {
		o, err := s.gh.ResolveOwner(ctx)
		if err != nil {
			wrapped := fmt.Errorf("resolve owner: %w", err)
			s.recordResult(wrapped)
			return wrapped
		}
		owner = o
		s.mu.Lock()
		s.owner = o
		s.mu.Unlock()
	}
	err := s.reconcile(ctx, owner)
	s.recordResult(err)
	if err != nil {
		s.log.Error("a sync started by hand failed", logs.ErrAttr(err))
	}
	return err
}

func (s *Syncer) run(ctx context.Context, stop, stopped chan struct{}) {
	defer close(stopped)
	owner := s.cfg.Owner
	if owner == "" {
		// Best-effort resolve; tick() retries on next interval if it fails.
		o, err := s.gh.ResolveOwner(ctx)
		if err != nil {
			s.log.Warn("the default owner could not be resolved, trying again", logs.ErrAttr(err))
		} else {
			owner = o
		}
	}
	s.mu.Lock()
	s.owner = owner
	s.mu.Unlock()
	s.log.Info("polling", logs.RepoAttr(owner, s.cfg.Repo), logs.BranchAttr(s.cfg.Branch), logs.PathAttr(s.cfg.BasePath), logs.IntervalAttr(s.cfg.Interval), pruneAttr(s.cfg.Prune))

	tick := func() {
		s.runMu.Lock()
		defer s.runMu.Unlock()
		if owner == "" {
			if o, err := s.gh.ResolveOwner(ctx); err == nil {
				owner = o
				s.mu.Lock()
				s.owner = o
				s.mu.Unlock()
			} else {
				s.recordResult(fmt.Errorf("resolve owner: %w", err))
				return
			}
		}
		s.setRunning(true)
		err := s.reconcile(ctx, owner)
		s.recordResult(err)
		s.setRunning(false)
		if err != nil {
			s.log.Error("sync failed", logs.ErrAttr(err))
		}
	}
	tick()

	t := time.NewTicker(s.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-t.C:
			tick()
		}
	}
}

func (s *Syncer) recordResult(err error) {
	s.mu.Lock()
	s.lastSync = time.Now().UTC()
	s.lastErr = err
	s.mu.Unlock()
	s.notify()
}

// desired keys items by label/id and remembers the upsert closure plus the
// repo-relative path (used both for the source ref and for prune diffs).
type desired struct {
	upsert UpsertFunc
	path   string
}

func (s *Syncer) reconcile(ctx context.Context, owner string) error {
	missed := unread{paths: map[string]bool{}, ids: map[string]bool{}, why: map[string]string{}}
	defer func() {
		s.mu.Lock()
		s.failed = missed.why
		s.mu.Unlock()
	}()
	branch := s.cfg.Branch
	if branch == "" {
		b, err := s.gh.GetDefaultBranch(ctx, owner, s.cfg.Repo)
		if err != nil {
			return fmt.Errorf("resolve default branch: %w", err)
		}
		branch = b
	}

	src, err := s.treeOf(ctx, owner, branch)
	var entries []string
	if err == nil {
		entries, err = src.dirs.Get(ctx, s.cfg.BasePath)
	}
	if err != nil {
		// GitHub also answers 404 when the credentials lost access to the repository, so it never means "no descriptors".
		if github.IsNotFound(err) {
			return fmt.Errorf("base path %q not found in %s/%s@%s, or the repository is not readable: nothing was pruned",
				s.cfg.BasePath, owner, s.cfg.Repo, branch)
		}
		return fmt.Errorf("list base dir: %w", err)
	}

	want := make(map[string]desired, 16)
	s.walk(ctx, src, entries, want, &missed)
	slices.Sort(missed.subdirs)

	moves, failed := s.relabel(ctx, want, missed)
	arrived := make(map[string]bool, len(moves))
	for _, k := range moves {
		arrived[k] = true
	}

	sourceRefBase := fmt.Sprintf("%s/%s@%s", owner, s.cfg.Repo, branch)
	created, updated, unchanged := 0, 0, 0
	warnings := map[string]string{}
	for k, d := range want {
		changed, warning, err := d.upsert(ctx, sourceRefBase+":"+d.path)
		if err != nil {
			s.log.Error("a descriptor could not be applied", itemAttr(k), logs.PathAttr(d.path), logs.ErrAttr(err))
			missed.explain(d.path, "%v", err)
			failed++
			continue
		}
		if warning != "" {
			if s.warningOf(k) != warning {
				s.log.Warn("a descriptor was applied with a warning", itemAttr(k), logs.PathAttr(d.path), logs.DetailAttr(warning))
			}
			warnings[k] = warning
		}
		if !changed {
			unchanged++
			continue
		}
		if _, alreadyManaged := s.managed[k]; alreadyManaged || arrived[k] {
			updated++
		} else {
			created++
		}
	}

	newManaged := make(map[string]string, len(want))
	for k, d := range want {
		newManaged[k] = d.path
	}
	for _, m := range s.backend.ListManaged() {
		k := m.Label + "/" + m.ID
		if _, ok := want[k]; !ok && (missed.covers(m) || len(missed.subdirs) > 0) {
			newManaged[k] = m.Path
		}
	}
	pruned := 0
	if s.cfg.Prune {
		pruned = s.prune(want, missed)
	} else {
		s.warnMissing(want, missed)
	}
	s.logSubdirs(want, missed)

	s.mu.Lock()
	s.managed = newManaged
	s.warnings = warnings
	if len(moves) > 0 {
		s.moved, s.movedAt = moves, time.Now().UTC()
	}
	s.mu.Unlock()

	s.log.Info("synced", createdAttr(created), updatedAttr(updated), unchangedAttr(unchanged), failedAttr(failed), prunedAttr(pruned), movedAttr(len(moves)), warningsAttr(len(warnings)), managedAttr(len(newManaged)))
	if failed > 0 {
		return fmt.Errorf("%d item(s) failed to upsert", failed)
	}
	return nil
}

// relabel moves the one managed item git no longer wants where it is to the empty key git now names its id under.
// A key it cannot move to yet is dropped from want, so no second item starts beside the one still waiting.
func (s *Syncer) relabel(ctx context.Context, want map[string]desired, missed unread) (map[string]string, int) {
	managed := s.backend.ListManaged()
	stored := make(map[string]bool, len(managed))
	left := map[string][]ManagedItem{}
	for _, m := range managed {
		k := m.Label + "/" + m.ID
		stored[k] = true
		if _, ok := want[k]; !ok {
			left[m.ID] = append(left[m.ID], m)
		}
	}
	moves := map[string]string{}
	failed := 0
	for _, k := range slices.Sorted(maps.Keys(want)) {
		label, id, _ := strings.Cut(k, "/")
		from := left[id]
		if stored[k] || len(from) == 0 {
			continue
		}
		if slices.ContainsFunc(from, missed.covers) {
			s.log.Warn("an item waits: a descriptor of the managed item it may move from could not be read or used on this sync", itemAttr(k), logs.PathAttr(want[k].path))
			missed.explain(want[k].path, "waits for the descriptor of the managed item it may move from, which could not be read or used")
			delete(want, k)
			continue
		}
		if len(from) > 1 {
			var olds []string
			for _, m := range from {
				olds = append(olds, m.Label+"/"+m.ID)
			}
			slices.Sort(olds)
			s.log.Warn("several managed items have the id of a descriptor, so none is moved there", itemAttr(k), logs.PathAttr(want[k].path), logs.CountAttr(len(from)), candidatesAttr(olds))
			continue
		}
		old := from[0].Label + "/" + id
		if err := s.backend.Move(ctx, from[0].Label, id, label); err != nil {
			s.log.Error("an item could not be moved and stays where it is until a later sync", logs.MovedFromAttr(old), itemAttr(k), logs.PathAttr(want[k].path), logs.ErrAttr(err))
			missed.explain(want[k].path, "%s was not moved to %s: %v", old, k, err)
			delete(want, k)
			missed.ids[id] = true
			failed++
			continue
		}
		s.log.Info("an item moved with its history", logs.MovedFromAttr(old), itemAttr(k), logs.PathAttr(want[k].path), logs.LabelAttr(label))
		moves[old] = k
		stored[k] = true
		delete(left, id)
	}
	return moves, failed
}

func (s *Syncer) warningOf(k string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.warnings[k]
}

const (
	maxFailureText = 500
	readsAtOnce    = 8
	treeTTL        = 24 * time.Hour
)

var errReadPanicked = errors.New("reading the descriptor failed inside arbetern")

// Folders below the base path only group descriptors for people: each descriptor still names its own label.
const (
	maxFolderDepth = 3
	maxFolders     = 32
)

// tree is the repository at one commit: a reconcile never mixes two, and what it read is kept until the branch moves on.
type tree struct {
	owner, branch, commit string
	files                 *ttlcache.Keyed[string, string]
	dirs                  *ttlcache.Keyed[string, []string]
}

func (s *Syncer) treeOf(ctx context.Context, owner, branch string) (*tree, error) {
	known := ""
	if t := s.tree; t != nil && t.owner == owner && t.branch == branch {
		known = t.commit
	}
	commit, err := s.gh.CommitAt(ctx, owner, s.cfg.Repo, branch, known)
	if err != nil {
		return nil, err
	}
	if commit != known {
		s.tree = &tree{
			owner: owner, branch: branch, commit: commit,
			files: ttlcache.NewKeyed(treeTTL, 0, func(ctx context.Context, p string) (string, error) {
				content, _, err := s.gh.GetFileContent(ctx, owner, s.cfg.Repo, p, commit)
				return content, err
			}),
			dirs: ttlcache.NewKeyed(treeTTL, 0, func(ctx context.Context, p string) ([]string, error) {
				return s.gh.GetDirectoryContents(ctx, owner, s.cfg.Repo, p, commit)
			}),
		}
	}
	return s.tree, nil
}

// walk collects the descriptors of the base path and of its folders, breadth first, so a file nearer the base path wins
// a duplicate id; a folder it does not list stays unread.
func (s *Syncer) walk(ctx context.Context, src *tree, entries []string, want map[string]desired, missed *unread) {
	type folder struct {
		path  string
		depth int
	}
	var queue []folder
	listed := 0
	take := func(entries []string, depth int) {
		var files []string
		for _, entry := range entries {
			switch {
			case strings.HasSuffix(entry, "/"):
				if depth < maxFolderDepth && listed+len(queue) < maxFolders {
					queue = append(queue, folder{strings.TrimSuffix(entry, "/"), depth + 1})
				} else {
					missed.subdirs = append(missed.subdirs, entry)
				}
			case strings.HasSuffix(entry, ".json"):
				files = append(files, entry)
			}
		}
		for _, d := range s.read(ctx, src, files) {
			s.collect(d, want, *missed)
		}
	}
	take(entries, 0)
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		listed++
		got, err := src.dirs.Get(ctx, f.path)
		if err != nil {
			s.log.Warn("a folder could not be listed", logs.PathAttr(f.path), logs.ErrAttr(err))
			missed.subdirs = append(missed.subdirs, f.path+"/")
			continue
		}
		take(got, f.depth)
	}
}

type descriptor struct {
	path, label, id string
	upsert          UpsertFunc
	failedTo        string // the step that err stopped
	err             error
}

func (s *Syncer) read(ctx context.Context, src *tree, paths []string) []descriptor {
	out := make([]descriptor, len(paths))
	safego.Each("gitops: read a descriptor", len(paths), readsAtOnce, func(i int) {
		d := descriptor{path: paths[i], failedTo: "read", err: errReadPanicked}
		out[i] = d
		var body string
		if body, d.err = src.files.Get(ctx, d.path); d.err == nil {
			d.failedTo = "parse"
			d.label, d.id, d.upsert, d.err = s.backend.Parse(ctx, d.path, []byte(body), s.makeFetcher(src, d.path))
		}
		out[i] = d
	})
	return out
}

func (s *Syncer) collect(d descriptor, want map[string]desired, missed unread) {
	if d.err != nil {
		s.log.Warn("a file is skipped: it could not be used", logs.OperationAttr(d.failedTo), logs.PathAttr(d.path), logs.ErrAttr(d.err))
		missed.explain(d.path, "%v", d.err)
		missed.paths[d.path] = true
		if d.id != "" {
			missed.ids[d.id] = true
		}
		return
	}
	if strings.TrimSpace(d.id) == "" {
		s.log.Warn("a file is skipped: it has no id", logs.PathAttr(d.path))
		missed.explain(d.path, "missing id")
		missed.paths[d.path] = true
		return
	}
	k := d.label + "/" + d.id
	if existing, dup := want[k]; dup {
		s.log.Warn("two files have the same id, and the first is kept", itemAttr(k), logs.PathAttr(existing.path), duplicateAttr(d.path))
		missed.explain(d.path, "%s is already described in %s", k, existing.path)
		return
	}
	want[k] = desired{upsert: d.upsert, path: d.path}
}

// unread is what one reconcile could not use; an item that may come from there is neither pruned nor reported missing.
type unread struct {
	paths   map[string]bool
	ids     map[string]bool // named by a file that could not be used, which the item may have just moved into
	subdirs []string        // never read, so any item git no longer names may be described in one
	why     map[string]string
}

func (u unread) explain(path, format string, args ...any) {
	u.why[path] = text.Truncate(fmt.Sprintf(format, args...), maxFailureText)
}

func (u unread) covers(m ManagedItem) bool {
	return (m.Path != "" && u.paths[m.Path]) || u.ids[m.ID]
}

func (s *Syncer) logSubdirs(want map[string]desired, missed unread) {
	if len(missed.subdirs) == 0 {
		return
	}
	var kept []string
	for _, m := range s.backend.ListManaged() {
		k := m.Label + "/" + m.ID
		if _, ok := want[k]; !ok && !missed.covers(m) {
			kept = append(kept, k)
		}
	}
	slices.Sort(kept)
	s.log.Warn("folders were not read: a sync reads a limited depth and number of them, and only those it can list", logs.FoldersAttr(missed.subdirs), depthAttr(maxFolderDepth), logs.PathAttr(s.cfg.BasePath), logs.LimitAttr(maxFolders), keptItemsAttr(kept))
}

func (s *Syncer) warnMissing(want map[string]desired, missed unread) {
	managed := s.backend.ListManaged()
	if len(managed) == 0 || len(missed.subdirs) > 0 {
		return
	}
	missing := make([]string, 0)
	for _, m := range managed {
		k := m.Label + "/" + m.ID
		if _, ok := want[k]; !ok && !missed.covers(m) {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return
	}
	s.log.Warn("managed items are no longer in git, and pruning is off", logs.CountAttr(len(missing)), missingItemsAttr(missing))
}

func (s *Syncer) prune(want map[string]desired, missed unread) int {
	managed := s.backend.ListManaged()
	if len(managed) == 0 {
		return 0
	}
	n := 0
	for _, m := range managed {
		k := m.Label + "/" + m.ID
		if _, ok := want[k]; ok {
			continue
		}
		if missed.covers(m) {
			s.log.Info("an item is kept: its descriptor could not be read or used on this sync", itemAttr(k))
			continue
		}
		if len(missed.subdirs) > 0 {
			continue
		}
		if err := s.backend.Delete(m.Label, m.ID); err != nil {
			s.log.Error("an item could not be pruned", itemAttr(k), logs.ErrAttr(err))
			continue
		}
		s.log.Info("an item removed from git was pruned", itemAttr(k), logs.NameAttr(m.Name))
		n++
	}
	return n
}

// makeFetcher returns a FetchFunc that resolves references encountered
// while parsing a descriptor at descriptorPath. Relative references are
// resolved against the descriptor's directory in src; absolute
// https://github.com/.../blob/... URLs are honoured as-is and may target
// a different repo or branch.
func (s *Syncer) makeFetcher(src *tree, descriptorPath string) FetchFunc {
	descDir := path.Dir(descriptorPath)
	return func(ctx context.Context, ref string) (string, error) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return "", fmt.Errorf("empty file reference")
		}
		if strings.HasPrefix(ref, "https://github.com/") || strings.HasPrefix(ref, "http://github.com/") {
			o, r, b, p, err := parseGitHubBlobURL(ref)
			if err != nil {
				return "", err
			}
			if strings.EqualFold(o, src.owner) && strings.EqualFold(r, s.cfg.Repo) && b == src.branch {
				return src.files.Get(ctx, p)
			}
			content, _, err := s.gh.GetFileContent(ctx, o, r, p, b)
			return content, err
		}
		var resolved string
		if strings.HasPrefix(ref, "/") {
			resolved = path.Clean(strings.TrimPrefix(ref, "/"))
		} else {
			resolved = path.Clean(path.Join(descDir, ref))
		}
		if strings.HasPrefix(resolved, "../") || resolved == ".." {
			return "", fmt.Errorf("reference %q escapes repo root", ref)
		}
		return src.files.Get(ctx, resolved)
	}
}

// parseGitHubBlobURL parses a https://github.com/<owner>/<repo>/blob/<branch>/<path>
// URL. Branch names containing slashes are not supported.
func parseGitHubBlobURL(raw string) (owner, repo, branch, filePath string, err error) {
	trimmed := raw
	for _, prefix := range []string{"https://github.com/", "http://github.com/"} {
		if strings.HasPrefix(trimmed, prefix) {
			trimmed = strings.TrimPrefix(trimmed, prefix)
			break
		}
	}
	parts := strings.SplitN(trimmed, "/", 5)
	if len(parts) < 5 || parts[2] != "blob" {
		return "", "", "", "", fmt.Errorf("unsupported github URL %q (expected https://github.com/<owner>/<repo>/blob/<branch>/<path>)", raw)
	}
	owner = parts[0]
	repo = parts[1]
	branch = parts[3]
	filePath = parts[4]
	if owner == "" || repo == "" || branch == "" || filePath == "" {
		return "", "", "", "", fmt.Errorf("unsupported github URL %q", raw)
	}
	return owner, repo, branch, filePath, nil
}
