package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/justmike1/arbetern/integrations/datadog"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/queue"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/sessions"
)

var (
	errNotFound = errors.New("project not found")
	errBusy     = errors.New("a run of this project is in progress")
)

// Deps are the services a Registry works with.
type Deps struct {
	Backend    *store.Backend
	GitHub     *github.Client       // nil → create/PR features answer a clear error
	Datadog    *datadog.MultiClient // nil → no signal can be scanned
	Skills     func(ids []string) []string
	SkillKnown func(id string) bool // nil → skill ids are not checked against the console
	Slack      Poster               // nil → no notifications
	Connectors ConnectorLookup      // nil → projects cannot name MCP connectors
	Tickets    TicketFiler          // nil → projects whose conventions file tickets cannot open pull requests
	Issues     IssueReader          // nil → no project can have a Jira signal
	Sessions   *sessions.Controller // nil → nothing is dispatched
	Launcher   Launcher             // nil → nothing is dispatched
	ConsoleURL string               // empty → what projects write carries no link to the console
	// Posted links a session with the Slack thread a notice about its work started; nil → notices are linked to nothing.
	Posted func(ctx context.Context, session, channel, ts string) sessions.Post
}

// ConnectorLookup tells whether an MCP connector a project names exists.
type ConnectorLookup interface {
	Get(id string) (*mcp.Connector, bool)
}

type runner struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type projectState struct {
	ledger *Ledger
	memory *Memory
}

// Registry caches the stored projects and runs their ticks.
type Registry struct {
	deps Deps
	b    *store.Backend
	gh   *github.Client
	docs *store.Documents[Project]

	mu      sync.RWMutex
	runners map[string]*runner
	busy    map[string]bool
	baseCtx context.Context
	active  bool
	tasks   *queue.Queue

	states *ttlcache.Keyed[string, *projectState]
	login  *ttlcache.Cache[string]
	orgs   *ttlcache.Keyed[string, []github.OrgRepository]

	prTemplates *ttlcache.Keyed[string, string]
}

type tickTask struct {
	ID      string `json:"id"`
	Trigger string `json:"trigger"`
}

// New creates a Registry; call Load before serving.
func New(deps Deps) *Registry {
	r := &Registry{
		deps:    deps,
		b:       deps.Backend,
		gh:      deps.GitHub,
		runners: map[string]*runner{},
		busy:    map[string]bool{},
	}
	r.docs = store.NewDocuments(deps.Backend, Prefix, store.FlatKeyRe, func(p *Project) error {
		if !store.IDRe.MatchString(p.ID) {
			return errors.New("invalid project descriptor")
		}
		return nil
	})
	r.states = ttlcache.NewKeyed(viewCacheTTL, 256, r.fetchState)
	r.login = ttlcache.New(time.Hour, func(ctx context.Context) (string, error) {
		if r.gh == nil {
			return "", errors.New("GitHub is not configured")
		}
		return r.gh.GetAuthenticatedUser(ctx)
	})
	r.orgs = ttlcache.NewKeyed(orgReposTTL, 32, func(ctx context.Context, owner string) ([]github.OrgRepository, error) {
		if r.gh == nil {
			return nil, errors.New("GitHub is not configured")
		}
		// Every waiter shares this listing, so one caller's cancellation must not fail it for the others.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		return r.gh.ListOrgRepositories(ctx, owner)
	})
	r.prTemplates = ttlcache.NewKeyed(prTemplateTTL, 64, r.fetchPRTemplate)
	return r
}

func (r *Registry) scopeRepos(ctx context.Context, repo Repo) ([]github.OrgRepository, error) {
	all, err := r.orgs.Get(ctx, strings.ToLower(repo.Owner))
	if err != nil {
		return nil, fmt.Errorf("listing the repositories of %s: %w", repo.Owner, err)
	}
	var out []github.OrgRepository
	for _, o := range all {
		if repo.includes(o.Name) {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b github.OrgRepository) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (r *Registry) scopeRepo(ctx context.Context, repo Repo, name string) (github.OrgRepository, bool, error) {
	list, err := r.scopeRepos(ctx, repo)
	if err != nil {
		return github.OrgRepository{}, false, err
	}
	for _, o := range list {
		if strings.EqualFold(o.Name, name) {
			return o, true, nil
		}
	}
	return github.OrgRepository{}, false, nil
}

func docKey(id string) string { return id + ".json" }

// Load reads every stored project into the cache without starting runners.
func (r *Registry) Load(ctx context.Context) error {
	if err := r.docs.Load(ctx); err != nil {
		return fmt.Errorf("load projects: %w", err)
	}
	r.docs.Range(func(_ string, p *Project) {
		logger.Info("project loaded", logs.ProjectAttr(p.ID), logs.NameAttr(p.Name), logs.RepoAttr("", p.Repo.String()), logs.EnabledAttr(p.Enabled))
	})
	return nil
}

// Count is the number of stored projects.
func (r *Registry) Count() int { return r.docs.Len() }

// Name returns a project's name.
func (r *Registry) Name(id string) (string, bool) {
	p, ok := r.docs.Get(docKey(id))
	if !ok {
		return "", false
	}
	return p.Name, true
}

// UseQueue routes manual runs through the durable queue so they land on any replica.
func (r *Registry) UseQueue(q *queue.Queue) {
	if r == nil || q == nil {
		return
	}
	r.mu.Lock()
	r.tasks = q
	r.mu.Unlock()
	q.Register(QueueTopic, queue.Options{Timeout: queueTimeout, MaxAttempts: 1}, r.runQueued)
}

func (r *Registry) runQueued(ctx context.Context, payload []byte) error {
	var t tickTask
	if err := json.Unmarshal(payload, &t); err != nil {
		return err
	}
	if !store.IDRe.MatchString(t.ID) {
		return fmt.Errorf("invalid project reference %q", t.ID)
	}
	r.tick(ctx, t.ID, t.Trigger)
	return nil
}

func (r *Registry) trigger(ctx context.Context, id string) error {
	r.mu.RLock()
	q := r.tasks
	r.mu.RUnlock()
	if q != nil {
		err := q.Enqueue(ctx, QueueTopic, tickTask{ID: id, Trigger: tickManual})
		if err == nil {
			return nil
		}
		logger.Warn("a tick could not be queued, so it runs here", logs.ProjectAttr(id), logs.ErrAttr(err))
	}
	safego.Go("projects: tick "+id, func() {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), queueTimeout)
		defer cancel()
		r.tick(tctx, id, tickManual)
	})
	return nil
}

// StartRefresh keeps the cache in step with other replicas and reconciles runners on the scheduling leader.
func (r *Registry) StartRefresh(ctx context.Context, interval time.Duration) {
	r.docs.StartRefresh(ctx, interval, r.applyChanges)
}

// CatchUp takes over what other replicas stored before the call.
func (r *Registry) CatchUp(ctx context.Context) error { return r.docs.CatchUp(ctx) }

func (r *Registry) applyChanges(changes []store.Change[Project]) {
	r.mu.RLock()
	active := r.active
	r.mu.RUnlock()
	for _, c := range changes {
		switch {
		case c.New == nil:
			if c.Old != nil {
				r.stopRunner(c.Old.ID)
			}
		case !active:
		case c.Old == nil:
			if c.New.Enabled {
				r.startRunner(c.New)
			}
		default:
			r.reconcileRunner(c.Old, c.New)
		}
	}
}

func (r *Registry) reconcileRunner(orig, updated *Project) {
	switch {
	case !updated.Enabled:
		if orig.Enabled {
			r.stopRunner(updated.ID)
		}
	case !orig.Enabled || orig.Interval != updated.Interval:
		r.startRunner(updated)
	}
}

// StartAll starts a runner for every enabled project; call it while holding the scheduling lease.
func (r *Registry) StartAll(ctx context.Context) {
	r.mu.Lock()
	r.baseCtx = ctx
	r.active = true
	r.mu.Unlock()
	r.docs.Range(func(_ string, p *Project) {
		if p.Enabled {
			r.startRunner(p)
		}
	})
}

// StopAll cancels every runner until StartAll runs again.
func (r *Registry) StopAll() {
	r.mu.Lock()
	r.active = false
	runs := r.runners
	r.runners = map[string]*runner{}
	r.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
}

func (r *Registry) startRunner(p *Project) {
	r.mu.Lock()
	if !r.active {
		r.mu.Unlock()
		return
	}
	if old, ok := r.runners[p.ID]; ok {
		old.cancel()
	}
	parent := r.baseCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	run := &runner{cancel: cancel, done: make(chan struct{})}
	r.runners[p.ID] = run
	r.mu.Unlock()

	id, every := p.ID, p.interval()
	go func() {
		defer close(run.done)
		defer safego.Recover("projects: runner " + id)
		wait := rand.N(maxStagger)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			safego.Run("projects: tick "+id, func() { r.tick(ctx, id, tickSchedule) })
			wait = every
		}
	}()
}

func (r *Registry) stopRunner(id string) *runner {
	r.mu.Lock()
	run, ok := r.runners[id]
	delete(r.runners, id)
	r.mu.Unlock()
	if !ok {
		return nil
	}
	run.cancel()
	return run
}

func (r *Registry) tryBusy(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy[id] {
		return false
	}
	r.busy[id] = true
	return true
}

func (r *Registry) releaseBusy(id string) {
	r.mu.Lock()
	delete(r.busy, id)
	r.mu.Unlock()
}

func (r *Registry) datadogFor(site string) *datadog.Client {
	return r.deps.Datadog.ForSite(site)
}

func (r *Registry) checkTickets(c Conventions) error {
	if c.Ticket != nil && r.deps.Tickets == nil {
		return invalidf("conventions.ticket needs the deployment's Jira connection, which is not configured")
	}
	return nil
}

func (r *Registry) checkConnectors(ids []string) error {
	if len(ids) > 0 && r.deps.Connectors == nil {
		return invalidf("connectors: this deployment has no MCP connectors")
	}
	for _, id := range ids {
		if _, ok := r.deps.Connectors.Get(id); !ok {
			return invalidf("connectors: %q is not an MCP connector", id)
		}
	}
	return nil
}

func (r *Registry) checkSkills(ids []string) error {
	if r.deps.SkillKnown == nil {
		return nil
	}
	for _, id := range ids {
		if !r.deps.SkillKnown(id) {
			return invalidf("skills: %q is not a console skill", id)
		}
	}
	return nil
}

func (r *Registry) checkSites(s Signal) error {
	for _, site := range s.sites() {
		if r.datadogFor(site) == nil {
			return invalidf("this deployment has no Datadog credentials for site %s", site)
		}
	}
	return nil
}

func (r *Registry) skillsFor(ids []string) []string {
	if r.deps.Skills == nil {
		return nil
	}
	return r.deps.Skills(ids)
}

func (r *Registry) resolveRepo(ctx context.Context, repo *Repo) error {
	if !repo.org() {
		if repo.BaseBranch != "" {
			return nil
		}
		base, err := r.defaultBranch(ctx, *repo)
		repo.BaseBranch = base
		return err
	}
	if r.gh == nil {
		return invalidf("GitHub is not configured in this deployment, so repo.include cannot be resolved")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	list, err := r.scopeRepos(ctx, *repo)
	if err != nil {
		return invalidf("%v", err)
	}
	if len(list) == 0 {
		return invalidf("repo.include matches none of the repositories of %s that arbetern can see", repo.Owner)
	}
	return nil
}

func (r *Registry) defaultBranch(ctx context.Context, repo Repo) (string, error) {
	if r.gh == nil {
		return "", invalidf("GitHub is not configured in this deployment, so repo.base_branch cannot be resolved")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	base, err := r.gh.CurrentDefaultBranch(ctx, repo.Owner, repo.Name)
	if err != nil {
		return "", invalidf("could not read the default branch of %s/%s: %v", repo.Owner, repo.Name, err)
	}
	if !validBranchName(base) {
		return "", invalidf("the default branch of %s/%s is not a usable branch name", repo.Owner, repo.Name)
	}
	return base, nil
}

func (r *Registry) tokenLogin(ctx context.Context) string {
	login, err := r.login.Get(ctx)
	if err != nil {
		logger.Warn("the login of the GitHub token could not be read", logs.ErrAttr(err))
		return ""
	}
	return login
}

func (r *Registry) create(ctx context.Context, draft Project, enabled bool, createdBy string) (*Project, error) {
	if err := draft.normalize(); err != nil {
		return nil, err
	}
	if err := r.CheckRunAs(ctx, &draft); err != nil {
		return nil, err
	}
	if err := r.vet(ctx, &draft); err != nil {
		return nil, err
	}
	id, err := store.NewID()
	if err != nil {
		return nil, err
	}
	p, err := r.add(ctx, id, &draft, enabled, createdBy)
	if err != nil {
		return nil, err
	}
	logger.Info("project created", logs.ProjectAttr(p.ID), logs.NameAttr(p.Name), logs.RepoAttr("", p.Repo.String()))
	return p, nil
}

func (r *Registry) vet(ctx context.Context, draft *Project) error {
	if err := r.checkSites(draft.Signal); err != nil {
		return err
	}
	if err := r.checkSkills(draft.Skills); err != nil {
		return err
	}
	if err := r.checkConnectors(draft.Connectors); err != nil {
		return err
	}
	if err := r.checkTickets(draft.Conventions); err != nil {
		return err
	}
	if err := r.checkJira(ctx, draft.Signal); err != nil {
		return err
	}
	if r.gh == nil {
		return invalidf("GitHub is not configured in this deployment; projects need it to open pull requests")
	}
	return r.resolveRepo(ctx, &draft.Repo)
}

func (r *Registry) add(ctx context.Context, id string, draft *Project, enabled bool, createdBy string) (*Project, error) {
	p := &Project{ID: id, Enabled: enabled, CreatedBy: createdBy, CreatedAt: stamp(time.Now())}
	p.declare(draft)
	if err := r.docs.Create(ctx, docKey(id), p); err != nil {
		return nil, err
	}
	if p.Enabled {
		r.startRunner(p)
	}
	cp := *p
	return &cp, nil
}

func (p *Project) declare(from *Project) {
	p.Name = from.Name
	p.Description = from.Description
	p.Goal = from.Goal
	p.Instructions = from.Instructions
	p.Skills = from.Skills
	p.Connectors = from.Connectors
	p.RunAs = from.RunAs
	p.Repo = from.Repo
	p.Signal = from.Signal
	p.Session = from.Session
	p.Review = from.Review
	p.Notify = from.Notify
	p.Conventions = from.Conventions
	p.Limits = from.Limits
	p.Interval = from.Interval
	p.Source = from.Source
	p.SourceRef = from.SourceRef
}

type projectPatch struct {
	Name, Description, Goal, Instructions, Interval *string
	RunAs                                           *string
	Skills                                          *[]string
	Connectors                                      *[]string
	Repo                                            *Repo
	Signal                                          *Signal
	Session                                         *Session
	Review                                          *Review
	Notify                                          *Notify
	Conventions                                     *Conventions
	Limits                                          *Limits
	Enabled                                         *bool

	limitsJSON json.RawMessage
}

func (pt projectPatch) applyTo(dst *Project) {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&dst.Name, pt.Name)
	set(&dst.Description, pt.Description)
	set(&dst.Goal, pt.Goal)
	set(&dst.Instructions, pt.Instructions)
	set(&dst.Interval, pt.Interval)
	set(&dst.RunAs, pt.RunAs)
	if pt.Skills != nil {
		dst.Skills = *pt.Skills
	}
	if pt.Connectors != nil {
		dst.Connectors = *pt.Connectors
	}
	if pt.Repo != nil {
		dst.Repo = *pt.Repo
	}
	if pt.Signal != nil {
		dst.Signal = *pt.Signal
	}
	if pt.Session != nil {
		dst.Session = *pt.Session
	}
	if pt.Review != nil {
		dst.Review = *pt.Review
	}
	if pt.Notify != nil {
		dst.Notify = *pt.Notify
	}
	if pt.Conventions != nil {
		dst.Conventions = *pt.Conventions
	}
	switch {
	case pt.limitsJSON != nil:
		// Limits left out keep their value, so a console tab that predates a limit cannot reset it.
		_ = json.Unmarshal(pt.limitsJSON, &dst.Limits)
	case pt.Limits != nil:
		dst.Limits = *pt.Limits
	}
}

func (pt projectPatch) normalized(draft *Project) projectPatch {
	pick := func(present *string, v string) *string {
		if present == nil {
			return nil
		}
		return &v
	}
	out := projectPatch{
		Name:         pick(pt.Name, draft.Name),
		Description:  pick(pt.Description, draft.Description),
		Goal:         pick(pt.Goal, draft.Goal),
		Instructions: pick(pt.Instructions, draft.Instructions),
		Interval:     pick(pt.Interval, draft.Interval),
		RunAs:        pick(pt.RunAs, draft.RunAs),
		Enabled:      pt.Enabled,
	}
	if pt.Skills != nil {
		out.Skills = &draft.Skills
	}
	if pt.Connectors != nil {
		out.Connectors = &draft.Connectors
	}
	if pt.Repo != nil {
		out.Repo = &draft.Repo
	}
	if pt.Signal != nil {
		out.Signal = &draft.Signal
	}
	if pt.Session != nil {
		out.Session = &draft.Session
	}
	if pt.Review != nil {
		out.Review = &draft.Review
	}
	if pt.Notify != nil {
		out.Notify = &draft.Notify
	}
	if pt.Conventions != nil {
		out.Conventions = &draft.Conventions
	}
	if pt.Limits != nil {
		out.Limits, out.limitsJSON = &draft.Limits, pt.limitsJSON
	}
	return out
}

func (r *Registry) update(ctx context.Context, id string, pt projectPatch) (*Project, error) {
	cur, err := r.project(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	draft := *cur
	pt.applyTo(&draft)
	if err := draft.normalize(); err != nil {
		return nil, err
	}
	if pt.Skills != nil {
		if err := r.checkSkills(draft.Skills); err != nil {
			return nil, err
		}
	}
	if pt.Connectors != nil {
		if err := r.checkConnectors(draft.Connectors); err != nil {
			return nil, err
		}
	}
	if pt.Conventions != nil {
		if err := r.checkTickets(draft.Conventions); err != nil {
			return nil, err
		}
	}
	if pt.Signal != nil {
		if err := r.checkSites(draft.Signal); err != nil {
			return nil, err
		}
		if err := r.checkJira(ctx, draft.Signal); err != nil {
			return nil, err
		}
	}
	// Pausing must stay possible when the principal the project runs as is gone.
	if pt.Enabled == nil || *pt.Enabled {
		if err := r.CheckRunAs(ctx, &draft); err != nil {
			return nil, err
		}
	}
	if pt.Repo != nil {
		if err := r.resolveRepo(ctx, &draft.Repo); err != nil {
			return nil, err
		}
		if err := r.leaveRepo(ctx, cur, draft.Repo); err != nil {
			return nil, err
		}
	}
	norm := pt.normalized(&draft)
	now := time.Now()
	updated, err := r.updateDescriptor(ctx, id, func(p *Project) error {
		norm.applyTo(p)
		// The limits it names were merged onto the stored ones, which another replica may have changed since the read.
		if norm.limitsJSON != nil {
			if err := p.Limits.normalize(); err != nil {
				return err
			}
		}
		if norm.Enabled != nil {
			p.Enabled, p.Paused = *norm.Enabled, !*norm.Enabled
			if p.Enabled {
				p.DisabledReason = ""
				p.ConsecutiveFailures = 0
			}
		}
		p.UpdatedAt = stamp(now)
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	r.states.Invalidate(id)
	logger.Info("project updated", logs.ProjectAttr(id), logs.NameAttr(updated.Name), logs.EnabledAttr(updated.Enabled))
	return updated, nil
}

func (r *Registry) leaveRepo(ctx context.Context, cur *Project, next Repo) error {
	old := cur.Repo
	if old.org() || old.String() == next.String() {
		return nil
	}
	// Unfinished tasks of the old repository keep it, so their rounds and pull requests do not follow the new one.
	if _, _, err := r.mergeLedger(ctx, cur.ID, nil, func(l *Ledger) bool { return l.pinRepo(old) }); err != nil {
		return fmt.Errorf("recording the old repository on open tasks: %w", err)
	}
	return nil
}

// updateDescriptor reconciles the runner with what was stored, which may include another replica's edit that Update folded in.
func (r *Registry) updateDescriptor(ctx context.Context, id string, fn func(*Project) error) (*Project, error) {
	before, cached := r.docs.Get(docKey(id))
	updated, err := r.docs.Update(ctx, docKey(id), fn)
	if errors.Is(err, store.ErrNotFound) {
		r.stopRunner(id)
	}
	if err != nil {
		return nil, err
	}
	if !cached {
		before = &Project{}
	}
	r.reconcileRunner(before, updated)
	return updated, nil
}

// project reads the bucket when the cache has not picked up a descriptor another replica created yet.
func (r *Registry) project(ctx context.Context, id string) (*Project, error) {
	if p, ok := r.docs.Get(docKey(id)); ok {
		return p, nil
	}
	return r.fetchProject(ctx, id)
}

func (r *Registry) fetchProject(ctx context.Context, id string) (*Project, error) {
	p, _, err := store.GetJSON[Project](ctx, r.b, Prefix+docKey(id))
	if err != nil {
		return nil, err
	}
	if p.ID != id {
		return nil, errors.New("invalid project descriptor")
	}
	return p, nil
}

// Delete removes a project with its state and closes its sessions; it fails while a run is in progress.
func (r *Registry) Delete(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	if _, err := r.project(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errNotFound
		}
		return fmt.Errorf("reading project %s: %w", id, err)
	}
	// A tick of the project, on this replica or behind the lease on another, must not open a session for a project that is going away.
	if !r.tryBusy(id) {
		return errBusy
	}
	defer r.releaseBusy(id)
	lease := store.NewLease(r.b, "locks/projects/"+id, store.InstanceID(), leaseTTL)
	switch _, release, acquired, err := lease.Acquire(ctx); {
	case err != nil:
		logger.Warn("no lease for a delete, continuing without it", logs.ProjectAttr(id), logs.ErrAttr(err))
	case !acquired:
		return errBusy
	default:
		defer release()
	}
	if run := r.stopRunner(id); run != nil {
		select {
		case <-run.done:
		case <-time.After(2 * time.Second):
		}
	}
	led, lerr := r.readLedger(ctx, id)
	// The descriptor goes first: a project whose delete fails keeps its record of open pull requests.
	if err := r.docs.Delete(ctx, docKey(id)); err != nil {
		return fmt.Errorf("remove project: %w", err)
	}
	r.states.Invalidate(id)
	if lerr != nil {
		logger.Warn("the ledger could not be read before the sessions of a deleted project are closed", logs.ProjectAttr(id), logs.ErrAttr(lerr))
	} else {
		r.closeSessions(ctx, id, led)
	}
	r.deleteState(ctx, id)
	logger.Info("project deleted", logs.ProjectAttr(id))
	return nil
}

func (r *Registry) deleteState(ctx context.Context, id string) {
	// The whole prefix goes, which includes what earlier versions kept there.
	keys := []string{ledgerKey(id), memoryKey(id)}
	objs, err := r.b.List(ctx, StatePrefix+id+"/")
	if err != nil {
		logger.Warn("the state of a project could not be listed", logs.ProjectAttr(id), logs.ErrAttr(err))
	}
	for _, o := range objs {
		if !slices.Contains(keys, o.Key) {
			keys = append(keys, o.Key)
		}
	}
	for _, obj := range keys {
		if err := r.b.Delete(ctx, obj, ""); err != nil {
			logger.Warn("an object of a deleted project could not be removed", logs.ObjectAttr(obj), logs.ErrAttr(err))
		}
	}
}

func (r *Registry) list() []*Project {
	out := []*Project{}
	r.docs.Range(func(_ string, p *Project) {
		out = append(out, p.summary())
	})
	slices.SortFunc(out, func(a, b *Project) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

type taskSession struct {
	Round      int    `json:"round"` // 0 is the task's first session
	SessionID  string `json:"session_id"`
	Status     Status `json:"status"` // a round's own; for the first session, its task's
	ExitReason string `json:"exit_reason,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"` // when the session's work order ended
}

type taskView struct {
	Task
	Sessions []taskSession `json:"sessions"`
}

func taskSessions(t *Task) []taskSession {
	out := []taskSession{}
	if t.SessionID != "" {
		finished, _ := sessionFinished(t, 0)
		out = append(out, taskSession{SessionID: t.SessionID, Status: t.Status, ExitReason: t.ExitReason, StartedAt: t.DispatchedAt, FinishedAt: finished})
	}
	for _, n := range t.roundNumbers() {
		if rd := t.roundRecord(n); rd.SessionID != "" {
			out = append(out, taskSession{Round: n, SessionID: rd.SessionID, Status: rd.Status, ExitReason: rd.ExitReason, StartedAt: rd.DispatchedAt, FinishedAt: rd.FinishedAt})
		}
	}
	return out
}

type projectView struct {
	Project
	Tasks      []taskView  `json:"tasks"`
	Backlog    []Candidate `json:"backlog"`
	Memory     []Note      `json:"memory"`
	StateError string      `json:"state_error,omitempty"`
}

func (r *Registry) view(id string) (*projectView, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), viewTimeout)
	defer cancel()
	p, err := r.project(ctx, id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			logger.Warn("a project could not be read", logs.ProjectAttr(id), logs.ErrAttr(err))
		}
		return nil, false
	}
	v := &projectView{Project: *p, Tasks: []taskView{}, Backlog: []Candidate{}, Memory: []Note{}}
	st, err := r.states.Get(ctx, id)
	if err != nil {
		logger.Warn("the state of a project could not be read", logs.ProjectAttr(id), logs.ErrAttr(err))
		v.StateError = "The tasks, backlog and memory could not be read; try again shortly."
		return v, true
	}
	for _, t := range st.ledger.Tasks {
		v.Tasks = append(v.Tasks, taskView{Task: t, Sessions: taskSessions(&t)})
	}
	v.Backlog = st.ledger.backlog(p.signalKey(), p.Limits.effective(), time.Now().UTC(), backlogViewSize)
	v.Memory = append(v.Memory, st.memory.Notes...)
	return v, true
}

type projectSession struct {
	taskSession
	Task       string `json:"task"`
	TaskStatus Status `json:"task_status"`
	Ticket     string `json:"ticket,omitempty"`
	PR         *PR    `json:"pr,omitempty"`
	MorePRs    []PR   `json:"more_prs,omitempty"` // the task's pull requests in further repositories
}

type sessionsAnswer struct {
	Sessions []projectSession `json:"sessions"`
}

func (r *Registry) sessionsOf(ctx context.Context, id string) (*sessionsAnswer, error) {
	st, err := r.states.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &sessionsAnswer{Sessions: []projectSession{}}
	for i := range st.ledger.Tasks {
		t := &st.ledger.Tasks[i]
		var more []PR
		for _, c := range t.More {
			if c.PR != nil {
				more = append(more, *c.PR)
			}
		}
		for _, s := range taskSessions(t) {
			out.Sessions = append(out.Sessions, projectSession{taskSession: s, Task: t.ID, TaskStatus: t.Status, Ticket: t.Ticket, PR: t.PR, MorePRs: more})
		}
	}
	return out, nil
}

func (r *Registry) fetchState(ctx context.Context, id string) (*projectState, error) {
	var st projectState
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) { st.ledger, err = r.readLedger(ctx, id); return err })
	g.Go(func() (err error) { st.memory, err = r.readMemory(ctx, id); return err })
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return &st, nil
}

func (r *Registry) readLedger(ctx context.Context, id string) (*Ledger, error) {
	led, _, err := store.GetJSON[Ledger](ctx, r.b, ledgerKey(id))
	if errors.Is(err, store.ErrNotFound) {
		return &Ledger{Tasks: []Task{}}, nil
	}
	if err != nil {
		return nil, err
	}
	return led, nil
}

func (r *Registry) readMemory(ctx context.Context, id string) (*Memory, error) {
	mem, _, err := store.GetJSON[Memory](ctx, r.b, memoryKey(id))
	if errors.Is(err, store.ErrNotFound) {
		return &Memory{Notes: []Note{}}, nil
	}
	if err != nil {
		return nil, err
	}
	return mem, nil
}

// mergeLedger applies one transition with store.Merge; a dry run on cur skips the write when the transition has nothing to do.
func (r *Registry) mergeLedger(ctx context.Context, id string, cur *Ledger, fn func(*Ledger) bool) (*Ledger, bool, error) {
	if cur != nil && !fn(cur.clone()) {
		return cur, false, nil
	}
	var changed bool
	doc, err := store.Merge(ctx, r.b, ledgerKey(id), ledgerAttempts, func(l *Ledger) {
		changed = fn(l)
		if l.Tasks == nil {
			l.Tasks = []Task{}
		}
	})
	if err != nil {
		return cur, false, err
	}
	r.states.Invalidate(id)
	return doc, changed, nil
}

func (r *Registry) mergeMemory(ctx context.Context, id string, fn func(*Memory) bool) (*Memory, bool, error) {
	var changed bool
	doc, err := store.Merge(ctx, r.b, memoryKey(id), 0, func(m *Memory) {
		changed = fn(m)
		if m.Notes == nil {
			m.Notes = []Note{}
		}
	})
	if err != nil {
		return nil, false, err
	}
	r.states.Invalidate(id)
	return doc, changed, nil
}

func (r *Registry) addAdminNote(ctx context.Context, id string, n Note) error {
	full := false
	_, _, err := r.mergeMemory(ctx, id, func(m *Memory) bool {
		full = m.count(noteAdmin, "") >= maxNotes
		return !full && m.add(n)
	})
	if err != nil {
		return err
	}
	if full {
		return invalidf("project memory already holds %d admin notes; delete one first", maxNotes)
	}
	return nil
}

func (r *Registry) removeNote(ctx context.Context, id, noteID string) (bool, error) {
	_, removed, err := r.mergeMemory(ctx, id, func(m *Memory) bool { return m.remove(noteID) })
	return removed, err
}

func (r *Registry) refreshStats(id string, led *Ledger) {
	if led == nil {
		return
	}
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	_, err := r.updateDescriptor(ctx, id, func(d *Project) error {
		d.Stats = computeStats(led, d, now)
		return nil
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		logger.Warn("the stats of a project could not be refreshed", logs.ProjectAttr(id), logs.ErrAttr(err))
	}
}
