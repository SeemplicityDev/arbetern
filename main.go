package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/dashboards"
	dashgitops "github.com/justmike1/arbetern/dashboards/gitopssync"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/integrations/aws"
	"github.com/justmike1/arbetern/integrations/azure"
	"github.com/justmike1/arbetern/integrations/chorus"
	"github.com/justmike1/arbetern/integrations/clickhouse"
	"github.com/justmike1/arbetern/integrations/databricks"
	"github.com/justmike1/arbetern/integrations/datadog"
	"github.com/justmike1/arbetern/integrations/document360"
	"github.com/justmike1/arbetern/integrations/figma"
	"github.com/justmike1/arbetern/integrations/freshworks"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/google"
	"github.com/justmike1/arbetern/integrations/grafana"
	"github.com/justmike1/arbetern/integrations/nvd"
	"github.com/justmike1/arbetern/integrations/postgres"
	"github.com/justmike1/arbetern/integrations/salesforce"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/apidoc"
	"github.com/justmike1/arbetern/internal/budget"
	"github.com/justmike1/arbetern/internal/crud"
	"github.com/justmike1/arbetern/internal/dbpolicy"
	"github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/journal"
	"github.com/justmike1/arbetern/internal/masking"
	"github.com/justmike1/arbetern/internal/queue"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/sensitive"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/internal/vectors"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/planner"
	"github.com/justmike1/arbetern/projects"
	projgitops "github.com/justmike1/arbetern/projects/gitopssync"
	"github.com/justmike1/arbetern/pullstats"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/skills"
	skillgitops "github.com/justmike1/arbetern/skills/gitopssync"
	"github.com/justmike1/arbetern/workflows"
	wfgitops "github.com/justmike1/arbetern/workflows/gitopssync"
)

//go:embed ui/*
var uiFS embed.FS

// uiPages are the client-routed pages served from the SPA shell at /ui/<page>.
var uiPages = map[string]bool{
	"overview":     true,
	"sessions":     true,
	"integrations": true,
	"mcp":          true,
	"skills":       true,
	"workflows":    true,
	"dashboards":   true,
	"pulls":        true,
	"tickets":      true,
	"backend":      true,
	"changelog":    true,
	"billing":      true,
	"performance":  true,
	"git":          true,
	"context":      true,
	"access":       true,
	"api":          true,
}

// ── Integration permission types & cache ────────────────────────────────────

type permission struct {
	Scope       string `json:"scope"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
	Granted     *bool  `json:"granted,omitempty"` // nil = unknown, true/false = checked
	Extra       bool   `json:"extra,omitempty"`   // true = scope exists on token but not needed by arbetern
}

type integration struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Configured   bool              `json:"configured"`
	AuthMode     string            `json:"auth_mode,omitempty"`
	ActiveModels map[string]string `json:"active_models,omitempty"`
	Permissions  []permission      `json:"permissions"`
	Tools        []string          `json:"tools,omitempty"`
}

// integrationTool is one row of an integration's Tools tab.
type integrationTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// integrationView is the /api/integrations shape: the cached integration with
// its tool names joined to the descriptions sessions are offered.
type integrationView struct {
	integration
	Tools     []integrationTool `json:"tools,omitempty"`
	Sensitive bool              `json:"sensitive,omitempty"`
}

// modelsCard is the id of the model provider's entry on the integrations page.
const modelsCard = "anthropic"

var (
	integrationsMu    sync.RWMutex
	integrationsCache []integration

	toolDescriptionsMu sync.RWMutex
	toolDescriptions   map[string]string
	sensitiveTools     map[string]bool
)

func setToolDescriptions(box *commands.Toolbox, c sensitive.Classifier) {
	m := make(map[string]string)
	marked := make(map[string]bool)
	for _, t := range box.Catalog() {
		if t.Description != "" {
			m[t.Name] = t.Description
		}
		if c.Sensitive(t.Policy.Integration) {
			marked[t.Name] = true
		}
	}
	toolDescriptionsMu.Lock()
	toolDescriptions, sensitiveTools = m, marked
	toolDescriptionsMu.Unlock()
}

func hasConfigTables(cfg *config.Config) bool {
	p, err := dbpolicy.Load(cfg.DatabasePolicy)
	return err == nil && p.HasConfigTables()
}

// newDataAccess loads the database data policy; without a masking key, lookups and configuration reads stay off.
func newDataAccess(cfg *config.Config, backend *store.Backend) *commands.DataAccess {
	policy, err := dbpolicy.Load(cfg.DatabasePolicy)
	if err != nil {
		log.Fatalf("DATABASE_POLICY: %v", err)
	}
	var masker *masking.Masker
	if cfg.DatabaseMaskingKey != "" {
		if masker, err = masking.New([]byte(cfg.DatabaseMaskingKey), policy.MaskingRules()); err != nil {
			log.Fatalf("DATABASE_MASKING_KEY: %v", err)
		}
	}
	data := commands.NewDataAccess(policy, masker, budget.New(backend, policy.Lookup.RowsPerHour))
	log.Printf("Database tools: masking key set=%t, %d lookup rows per person per hour, %d configuration table(s)",
		masker != nil, policy.Lookup.RowsPerHour, len(policy.Config.Tenant)+len(policy.Config.Shared))
	return data
}

func logSensitive(set sensitive.Set, box *commands.Toolbox) {
	ids := set.IDs()
	if len(ids) == 0 {
		return
	}
	configured := map[string]bool{}
	for _, t := range box.Catalog() {
		configured[t.Policy.Integration] = true
	}
	for _, id := range ids {
		if !configured[id] && !strings.HasPrefix(id, mcp.IntegrationPrefix) {
			log.Printf("WARNING: SENSITIVE_INTEGRATIONS names %q, which matches no configured integration", id)
		}
	}
	log.Printf("Sensitive integrations, whose results are kept in memory only: %s", strings.Join(ids, ", "))
}

func describeIntegrations(list []integration) []integrationView {
	toolDescriptionsMu.RLock()
	defer toolDescriptionsMu.RUnlock()
	out := make([]integrationView, 0, len(list))
	for _, ig := range list {
		v := integrationView{integration: ig}
		for _, name := range ig.Tools {
			v.Tools = append(v.Tools, integrationTool{Name: name, Description: toolDescriptions[name]})
			v.Sensitive = v.Sensitive || sensitiveTools[name]
		}
		out = append(out, v)
	}
	return out
}

// integrationToolNames returns the sorted tool names exposed by the integration
// with the given UI id, for the home page "Tools" tab. Every connector's list
// comes from the single-source commands.ToolsForIntegration (backed by the
// toolIntegration catalogue in commands/tools.go), including the open
// connectors (github/slack/azure). The only special case is the shared
// Atlassian client, whose tools are split across the "jira" and "confluence"
// cards by name.
func integrationToolNames(id string) []string {
	if id == "jira" || id == "confluence" {
		var names []string
		for _, t := range commands.ToolsForIntegration("atlassian") {
			if strings.Contains(t, "confluence") == (id == "confluence") {
				names = append(names, t)
			}
		}
		return names
	}
	return commands.ToolsForIntegration(id)
}

const (
	changelogRefresh = 5 * time.Minute
	pullsRefresh     = time.Minute
	ticketsRefresh   = time.Minute
	activityMaxAge   = 15 * time.Minute
	warmTimeout      = 30 * time.Second
)

func warm(what string, fetch func(ctx context.Context) error) {
	safego.Go("warm: "+what, func() {
		ctx, cancel := context.WithTimeout(context.Background(), warmTimeout)
		defer cancel()
		if err := fetch(ctx); err != nil {
			log.Printf("warn: %s warm-up failed: %v", what, err)
		}
	})
}

// errGitOpsDisabled is returned by the gitops sync HTTP handler when no
// syncer is configured for that kind (e.g. WORKFLOWS_GITOPS_REPO unset).
var errGitOpsDisabled = errors.New("gitops sync is not enabled for this kind")

const (
	// stateRefreshInterval is how often each replica reconciles its caches
	// with the state bucket.
	stateRefreshInterval = 30 * time.Second
	sessionReapInterval  = 30 * time.Second
	// schedulerLeaseTTL bounds how long a crashed leader blocks scheduling.
	schedulerLeaseTTL = 30 * time.Second
	// vectorIndexRetry is how often a vector index that failed to open at boot
	// is tried again, so a permission fix takes effect without a restart.
	vectorIndexRetry = 5 * time.Minute
	// recoverySweepInterval is how often the leader looks for work that was
	// left in flight by a replica that went away.
	recoverySweepInterval = time.Minute
	// catalogSyncInterval is how often the leader re-embeds changed workflow
	// and dashboard descriptors for search.
	catalogSyncInterval = 5 * time.Minute
	// pullSyncInterval is how often the leader brings the pull request ledger in step with GitHub.
	pullSyncInterval = 2 * time.Hour
	// gitOpsStatusStale is how long a stored "running" GitOps status is
	// believed before it is assumed to come from a crashed reconcile.
	gitOpsStatusStale = 10 * time.Minute
	// gitOpsSyncTimeout bounds one out-of-band reconcile started from the UI.
	gitOpsSyncTimeout = 5 * time.Minute
	// gitOpsStatusTTL is how long one read of the shared status answers every console poll.
	gitOpsStatusTTL = 2 * time.Second
)

type storedGitOpsStatus struct {
	gitopssync.Status
	UpdatedAt time.Time `json:"updated_at"`
}

func gitOpsStatusKey(kind string) string { return "gitops/" + kind + ".json" }

// persistGitOpsStatus shares a syncer's status through the bucket, since only
// the scheduling replica runs the reconcile loop.
func persistGitOpsStatus(b *store.Backend, kind string) func(gitopssync.Status) {
	return func(st gitopssync.Status) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := store.PutJSON(ctx, b, gitOpsStatusKey(kind), storedGitOpsStatus{Status: st, UpdatedAt: time.Now().UTC()}, store.Condition{}); err != nil {
			log.Printf("[gitops] persist %s status: %v", kind, err)
		}
	}
}

// sharedGitOpsStatus serves the status stored by whichever replica last
// reconciled, falling back to this replica's own view.
func sharedGitOpsStatus(b *store.Backend, kind string, local func() any) func() any {
	return func() any {
		own := local()
		if own == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, _, err := store.GetJSON[storedGitOpsStatus](ctx, b, gitOpsStatusKey(kind))
		if err != nil {
			return own
		}
		if st.Running && time.Since(st.UpdatedAt) > gitOpsStatusStale {
			st.Running = false
		}
		return st.Status
	}
}

func newGitOpsSyncer(b *store.Backend, gh *github.Client, kindPlural string, settings config.GitOps, build func(gitopssync.Config) (*gitopssync.Syncer, error)) *gitopssync.Syncer {
	if settings.Repo == "" {
		return nil
	}
	if gh == nil {
		log.Printf("warn: %s_GITOPS_REPO is set but GitHub access is not — gitops sync disabled", strings.ToUpper(kindPlural))
		return nil
	}
	s, err := build(gitopssync.Config(settings))
	if err != nil {
		log.Printf("warn: %s gitops sync init failed: %v", kindPlural, err)
		return nil
	}
	s.OnStatus(persistGitOpsStatus(b, kindPlural))
	return s
}

// registerGitOpsRoutes mounts the per-kind GitOps inspection endpoints on
// apiMux:
//
//	GET  /api/<kindPlural>/_gitops        → status JSON ({enabled:false} if syncer is nil)
//	POST /api/<kindPlural>/_gitops/sync   → trigger an out-of-band reconcile (202)
//
// Both paths are exact matches and therefore take precedence over the
// `/api/<kindPlural>/` handlers of the kind itself.
func registerGitOpsRoutes(apiMux httpx.Router, kindPlural string, authorize func(*http.Request) bool, statusFn func() any, syncFn func(context.Context) error) {
	// One reconcile at a time per kind, so a double-click cannot stack
	// goroutines waiting on the syncer's own lock.
	var syncing atomic.Bool
	status := ttlcache.New(gitOpsStatusTTL, func(context.Context) (any, error) { return statusFn(), nil })
	apiMux.HandleFunc("GET /api/"+kindPlural+"/_gitops", func(w http.ResponseWriter, r *http.Request) {
		st, _ := status.Get(r.Context())
		if st == nil {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": false})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": true, "status": st})
	})
	apiMux.HandleFunc("POST /api/"+kindPlural+"/_gitops/sync", func(w http.ResponseWriter, r *http.Request) {
		if err := httpx.CheckSameOrigin(r); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if authorize != nil && !authorize(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		st := statusFn()
		if st == nil {
			http.Error(w, errGitOpsDisabled.Error(), http.StatusServiceUnavailable)
			return
		}
		// A reconcile clones a repo and rewrites descriptors; it routinely runs
		// for minutes, which is far longer than a proxy will hold a browser
		// request open. Start it and answer at once — the syncer records
		// `running` and the outcome in the shared status the page already
		// polls, so the result survives the request, the tab and this replica.
		started := syncing.CompareAndSwap(false, true)
		if started {
			safego.Go("gitops: sync "+kindPlural, func() {
				defer syncing.Store(false)
				ctx, cancel := context.WithTimeout(context.Background(), gitOpsSyncTimeout)
				defer cancel()
				if err := syncFn(ctx); err != nil {
					log.Printf("[gitops] %s manual sync failed: %v", kindPlural, err)
				}
			})
		}
		status.Invalidate()
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true, "started": started, "status": st})
	})
}

// lookupCacheMax bounds the Slack lookup caches: their keys arrive in events, which are not a closed set.
const lookupCacheMax = 4096

// slackPerson is one users.info answer, kept whole because the profile pass
// wants both halves of it: who the person is and which other key they are
// recorded under.
type slackPerson struct {
	facts   commands.PersonFacts
	aliases []string
}

const (
	profileLookupTTL  = 24 * time.Hour
	nameLookupsAtOnce = 4
	slackHold         = 30 * time.Second
)

var errSlackHeld = errors.New("slack failed to answer a lookup moments ago")

// The email key is a one-way hash, so a Slack ID links to it and never the reverse.
type profileEnricher struct {
	slack    *slack.Client
	planner  *planner.Client
	people   *ttlcache.Keyed[string, slackPerson]
	channels *ttlcache.Keyed[string, channelLabel]
	hold     httpx.Window
	waiting  sync.Map // ids with a lookup under way
	slots    chan struct{}
	// scopeWarned keeps the missing-scope notice to one line per process.
	scopeWarned atomic.Bool
}

func newProfileEnricher(slackClient *slack.Client, plannerClient *planner.Client) *profileEnricher {
	p := &profileEnricher{slack: slackClient, planner: plannerClient, slots: make(chan struct{}, nameLookupsAtOnce)}
	p.people = ttlcache.NewKeyed(profileLookupTTL, lookupCacheMax, p.fetchPerson)
	p.channels = ttlcache.NewKeyed(profileLookupTTL, lookupCacheMax, p.fetchChannel)
	return p
}

func (p *profileEnricher) lookup(ctx context.Context, id string) slackPerson {
	if p.slack == nil || !slack.IsUserID(id) {
		return slackPerson{}
	}
	person, _ := p.people.Get(ctx, id)
	return person
}

// displayName is the cached Slack name of id, or "" while it is looked up in the background: the caller never waits on Slack.
func (p *profileEnricher) displayName(id string) string {
	if p.slack == nil || !slack.IsUserID(id) {
		return ""
	}
	if person, ok := p.people.Cached(id); ok {
		return person.facts.Name
	}
	if _, waiting := p.waiting.LoadOrStore(id, nil); !waiting {
		safego.Go("resolve user name "+id, func() {
			defer p.waiting.Delete(id)
			p.slots <- struct{}{}
			defer func() { <-p.slots }()
			p.lookup(context.Background(), id)
		})
	}
	return ""
}

func (p *profileEnricher) unanswered(err error) error {
	// A final answer is cached like a hit, so the hourly profile pass does not re-ask Slack what it already knows.
	if slack.IsAnswer(err) {
		return nil
	}
	p.hold.Close(slackHold)
	return err
}

func (p *profileEnricher) fetchPerson(_ context.Context, id string) (slackPerson, error) {
	if p.hold.Left() > 0 {
		return slackPerson{}, errSlackHeld
	}
	user, err := p.slack.GetUserInfo(id)
	if err != nil {
		log.Printf("[user-context] slack users.info %s failed: %v", id, err)
		return slackPerson{}, p.unanswered(err)
	}
	if user == nil {
		return slackPerson{}, nil
	}
	out := slackPerson{facts: commands.PersonFacts{
		Name:     slack.DisplayName(user),
		Title:    user.Profile.Title,
		Timezone: text.FirstNonBlank(user.TZLabel, user.TZ),
	}}
	if email := strings.TrimSpace(user.Profile.Email); email != "" {
		out.aliases = []string{commands.UserContextID(email)}
	}
	return out, nil
}

func (p *profileEnricher) fetchChannel(_ context.Context, id string) (channelLabel, error) {
	if p.hold.Left() > 0 {
		return channelLabel{reason: channelUnanswered}, errSlackHeld
	}
	name, err := p.slack.GetChannelName(id)
	if err != nil {
		return channelLabel{reason: p.channelNameReason(id, err)}, p.unanswered(err)
	}
	if name == "" {
		return channelLabel{reason: "Slack returned no name for this channel."}, nil
	}
	return channelLabel{label: "#" + name}, nil
}

func (p *profileEnricher) Link(ctx context.Context, id string) []string {
	return p.lookup(ctx, id).aliases
}

func (p *profileEnricher) Person(ctx context.Context, ids []string) commands.PersonFacts {
	for _, id := range ids {
		if facts := p.lookup(ctx, id).facts; facts.Name != "" || facts.Title != "" {
			return facts
		}
	}
	return commands.PersonFacts{}
}

// channelLabel is one conversations.info answer: the label to show, or the
// reason there is none, phrased for whoever has to fix it.
type channelLabel struct {
	label  string
	reason string
}

func (p *profileEnricher) ChannelName(ctx context.Context, id string) (string, string) {
	if p.slack == nil || id == "" {
		return "", ""
	}
	// A DM has no name, and conversations.info answers channel_not_found for
	// one unless the app holds im:read — so it is labelled without asking.
	if strings.HasPrefix(id, "D") {
		return "Direct message", ""
	}
	out, _ := p.channels.Get(ctx, id)
	return out.label, out.reason
}

const channelUnanswered = "Slack would not answer for this channel."

// channelNameReason turns a conversations.info failure into the sentence that
// tells someone what to do about it.
func (p *profileEnricher) channelNameReason(id string, err error) string {
	switch msg := err.Error(); {
	case strings.Contains(msg, "missing_scope"):
		// One setup fact, not one per channel: log it once, with the fix.
		if p.scopeWarned.CompareAndSwap(false, true) {
			log.Printf("[user-context] channel names unavailable: conversations.info needs the channels:read scope " +
				"(groups:read for private channels). Profiles show channel IDs until it is added and the app reinstalled.")
		}
		return "The Slack app is missing the channels:read scope (groups:read for private channels)."
	case strings.Contains(msg, "channel_not_found"), strings.Contains(msg, "not_in_channel"):
		return "The bot cannot see this channel — it is probably private and the bot is not a member."
	case strings.Contains(msg, "is_archived"):
		return "This channel is archived."
	default:
		log.Printf("[user-context] slack conversations.info %s failed: %v", id, err)
		return channelUnanswered
	}
}

func (p *profileEnricher) Summarize(ctx context.Context, current string, turns []commands.UserContextTurn) (string, error) {
	in := planner.ProfileInput{Current: current, Turns: make([]planner.Turn, len(turns))}
	for i, t := range turns {
		in.Turns[i] = planner.Turn{At: t.At, Question: t.Question}
	}
	prose, _, err := p.planner.Profile(ctx, in)
	switch {
	case errors.Is(err, planner.ErrDisabled):
		return "", commands.ErrNoSummarizer
	case errors.Is(err, planner.ErrBusy), errors.Is(err, planner.ErrDown):
		return "", fmt.Errorf("%w: %v", commands.ErrSummarizerBusy, err)
	}
	return prose, err
}

// Changelog source repository for the /api/changes endpoint.
const (
	changelogOwner = "justmike1"
	changelogRepo  = "arbetern"
)

func openVectorIndex(ctx context.Context, cfg *config.Config) (*vectors.Index, error) {
	embedder, err := buildEmbedder(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("embedding model: %w", err)
	}
	index, err := vectors.Open(ctx, cfg.VectorsIndexARN, embedder)
	if err != nil {
		return nil, err
	}
	log.Printf("Vector index enabled: %s (metric %s, %s @ %d dims)", index.ARN(), index.Metric(), embedder.Model(), embedder.Dimensions())
	return index, nil
}

// retryVectorIndex keeps trying to open the index in the background and
// hands it to apply once it succeeds.
func retryVectorIndex(cfg *config.Config, apply func(*vectors.Index)) {
	safego.Go("vector index: retry", func() {
		t := time.NewTicker(vectorIndexRetry)
		defer t.Stop()
		for range t.C {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			index, err := openVectorIndex(ctx, cfg)
			cancel()
			if err == nil {
				apply(index)
				return
			}
			log.Printf("Vector index still unavailable: %v", err)
		}
	})
}

func buildEmbedder(ctx context.Context, cfg *config.Config) (*llm.Embedder, error) {
	model := cfg.EmbeddingModel
	if model == "" {
		model = "amazon.titan-embed-text-v2:0"
	}
	if !strings.HasPrefix(strings.ToLower(model), "amazon.titan-embed") {
		return nil, fmt.Errorf("unsupported embedding model %q: only Amazon Titan text embeddings (amazon.titan-embed-*) on Bedrock are supported", model)
	}
	dims := cfg.EmbeddingDimensions
	if dims == 0 {
		dims = llm.DefaultEmbeddingDimensions(model)
	}
	if dims == 0 {
		return nil, fmt.Errorf("EMBEDDING_DIMENSIONS is required for model %q", model)
	}
	region := cfg.BedrockRegion
	if region == "" {
		region = cfg.AWSRegion
	}
	if region == "" {
		region, _ = vectors.RegionOf(cfg.VectorsIndexARN)
	}
	return llm.NewBedrockEmbedder(ctx, region, model, cfg.BedrockAPIKey, dims)
}

func githubAppPermissions(ctx context.Context, client *github.Client) []permission {
	need := []struct {
		name, level, desc string
		required          bool
	}{
		{"contents", "write", "Read code, push branches and commits, merge pull requests", true},
		{"pull_requests", "write", "Open, comment on, update and auto-merge pull requests", true},
		{"metadata", "read", "Required by GitHub for every App", true},
		{"actions", "write", "Read workflow runs, jobs and logs; re-run failed jobs", false},
		{"checks", "read", "Read check runs and their annotations for CI feedback", false},
		{"statuses", "read", "Read the commit statuses a project waits on", false},
		{"administration", "read", "List the teams with access to a repository", false},
		{"vulnerability_alerts", "read", "Read the open Dependabot alerts a project fixes", false},
	}
	granted, err := client.AppPermissions(ctx)
	if err != nil {
		log.Printf("[status] reading the GitHub App's permissions: %v", err)
	}
	rank := map[string]int{"read": 1, "write": 2, "admin": 3}
	out := make([]permission, 0, len(need))
	for _, n := range need {
		p := permission{Scope: n.name + ": " + n.level, Description: n.desc, Required: n.required}
		if err == nil {
			p.Granted = new(rank[granted[n.name]] >= rank[n.level])
		}
		out = append(out, p)
		delete(granted, n.name)
	}
	for _, name := range slices.Sorted(maps.Keys(granted)) {
		out = append(out, permission{Scope: name + ": " + granted[name], Granted: new(true), Extra: true})
	}
	return out
}

// hasScope checks if a scope exists in a granted scopes list.
// For hierarchical scopes like "repo" covering "repo:status", does prefix matching.
// Also handles classic PAT implicit grants (e.g. "repo" implies "actions" and "checks").
func hasScope(granted []string, scope string) bool {
	for _, g := range granted {
		if g == scope {
			return true
		}
		// Hierarchical: "repo" covers "repo:status", "read:org" covers "read:org:xxx".
		if strings.HasPrefix(scope, g+":") || strings.HasPrefix(g, scope+":") {
			return true
		}
	}

	// Classic PAT implicit grants: "repo" includes actions and checks access.
	// These scopes don't appear in X-OAuth-Scopes but are functionally granted.
	repoImplied := map[string]bool{
		"actions":       true,
		"actions:read":  true,
		"actions:write": true,
		"checks":        true,
		"checks:read":   true,
		"checks:write":  true,
	}
	if repoImplied[scope] {
		if slices.Contains(granted, "repo") {
			return true
		}
	}

	return false
}

// refreshIntegrations queries each configured integration's API for live
// permissions and stores the result in the in-memory cache.
func refreshIntegrations(cfg *config.Config, slackClient *slack.Client, clients commands.Clients) {
	// --- Slack ---
	slackEvents := map[string]bool{"app_mention": true, "message.channels": true, "message.groups": true, "message.im": true, "message.mpim": true}
	slackPerms := []permission{
		{Scope: "app_mentions:read", Description: "Receive the messages that mention the bot", Required: true},
		{Scope: "chat:write", Description: "Post messages and thread replies in channels", Required: true},
		{Scope: "reactions:write", Description: "Mark a message as seen, waiting or stopped", Required: true},
		{Scope: "channels:history", Description: "Read message history in public channels", Required: true},
		{Scope: "groups:history", Description: "Read message history in private channels", Required: true},
		{Scope: "im:history", Description: "Read message history in DMs", Required: true},
		{Scope: "mpim:history", Description: "Read message history in group DMs", Required: true},
		{Scope: "channels:read", Description: "Read public channel names and membership, which channel-scoped access rules are checked against", Required: true},
		{Scope: "groups:read", Description: "The same for the private channels the bot is in", Required: true},
		{Scope: "users:read", Description: "Read user profile information (name, title, timezone)", Required: true},
		{Scope: "users:read.email", Description: "Match a console sign-in to its Slack member", Required: true},
		{Scope: "usergroups:read", Description: "Read user group membership, which the access policy's group rules are checked against", Required: true},
		{Scope: "app_mention", Description: "Event: a message mentions the bot", Required: true},
		{Scope: "message.channels", Description: "Event: replies without a mention in public-channel threads, and a deleted first message, which closes its thread's session", Required: false},
		{Scope: "message.groups", Description: "Event: the same for private channels", Required: false},
		{Scope: "message.im", Description: "Event: direct messages to the bot", Required: true},
		{Scope: "message.mpim", Description: "Event: group direct messages the bot is in", Required: false},
	}
	if cfg.SlackBotToken != "" {
		if scopes, err := slackClient.GetBotScopes(); err == nil && scopes != nil {
			known := make(map[string]bool, len(slackPerms))
			for i := range slackPerms {
				known[slackPerms[i].Scope] = true
				// Event subscriptions are not OAuth scopes, so the token cannot confirm them.
				if !slackEvents[slackPerms[i].Scope] {
					slackPerms[i].Granted = new(hasScope(scopes, slackPerms[i].Scope))
				}
			}
			for _, s := range scopes {
				if !known[s] {
					slackPerms = append(slackPerms, permission{Scope: s, Granted: new(true), Extra: true})
				}
			}
		}
	}

	// --- GitHub ---
	ghPerms := []permission{
		{Scope: "repo", Description: "Full access to private and public repositories (read, write, branches, PRs)", Required: true},
		{Scope: "read:user", Description: "Read authenticated user profile", Required: true},
		{Scope: "read:org", Description: "Read organization membership and list repos", Required: true},
		{Scope: "actions:read", Description: "Read workflow runs, jobs, and logs (CI/CD debugging)", Required: false},
		{Scope: "actions:write", Description: "Re-run workflow jobs (rerun failed jobs, rerun all)", Required: false},
		{Scope: "checks:read", Description: "Read check run annotations for detailed CI feedback", Required: false},
	}
	ghAuthMode := ""
	switch {
	case clients.GitHub != nil && clients.GitHub.IsApp():
		ghAuthMode = "GitHub App"
		ghPerms = githubAppPermissions(context.Background(), clients.GitHub)
	case cfg.GitHubToken != "":
		ghAuthMode = "Personal Access Token"
		if clients.GitHub != nil {
			if scopes, err := clients.GitHub.GetGrantedScopes(context.Background()); err == nil && scopes != nil {
				known := make(map[string]bool, len(ghPerms))
				for i := range ghPerms {
					ghPerms[i].Granted = new(hasScope(scopes, ghPerms[i].Scope))
					known[ghPerms[i].Scope] = true
				}
				// Append extra scopes the token has that arbetern doesn't need.
				for _, s := range scopes {
					if !known[s] {
						ghPerms = append(ghPerms, permission{
							Scope:   s,
							Granted: new(true),
							Extra:   true,
						})
					}
				}
			}
		}
	}

	result := []integration{
		{
			ID:          "slack",
			Name:        "Slack",
			Configured:  cfg.SlackBotToken != "",
			AuthMode:    "Bot Token",
			Permissions: slackPerms,
		},
		{
			ID:          "github",
			Name:        "GitHub",
			Configured:  clients.GitHub != nil,
			AuthMode:    ghAuthMode,
			Permissions: ghPerms,
		},
	}

	// --- Jira ---
	if cfg.AtlassianConfigured() {
		jiraConnected := clients.Jira != nil && clients.Jira.Ready()
		authMode := "Basic Auth"
		if cfg.AtlassianUseOAuth() {
			authMode = "OAuth 2.0"
		}
		jiraPerms := []permission{
			{Scope: "BROWSE_PROJECTS", Description: "View projects, issues, and field metadata", Required: true},
			{Scope: "CREATE_ISSUES", Description: "Create new issues (tickets, stories, bugs)", Required: true},
			{Scope: "EDIT_ISSUES", Description: "Update issue descriptions, fields, and team assignments", Required: true},
			{Scope: "TRANSITION_ISSUES", Description: "Move issues to another status", Required: false},
			{Scope: "ASSIGN_ISSUES", Description: "Search assignable users and set issue assignees", Required: false},
			{Scope: "BROWSE_USERS", Description: "Search for Jira users by name or email (global permission)", Required: false},
		}
		if cfg.AtlassianUseOAuth() {
			jiraPerms = append(jiraPerms,
				permission{Scope: "read:jira-work", Description: "OAuth scope: read issues, projects, and boards", Required: true, Granted: new(jiraConnected)},
				permission{Scope: "write:jira-work", Description: "OAuth scope: create and update issues", Required: true, Granted: new(jiraConnected)},
				permission{Scope: "read:jira-user", Description: "OAuth scope: read user profiles for assignee resolution", Required: true, Granted: new(jiraConnected)},
			)
		}

		keys := make([]string, 0, len(jiraPerms))
		for _, p := range jiraPerms {
			if p.Scope == strings.ToUpper(p.Scope) {
				keys = append(keys, p.Scope)
			}
		}
		if jiraConnected {
			if grants, err := clients.Jira.GetMyPermissions(keys); err == nil {
				known := make(map[string]bool, len(jiraPerms))
				for i := range jiraPerms {
					if g, ok := grants[jiraPerms[i].Scope]; ok {
						jiraPerms[i].Granted = new(g)
					}
					known[jiraPerms[i].Scope] = true
				}
				// Append extra Jira permissions the user has that arbetern doesn't need.
				for scope, granted := range grants {
					if !known[scope] && granted {
						jiraPerms = append(jiraPerms, permission{
							Scope:   scope,
							Granted: new(true),
							Extra:   true,
						})
					}
				}
			}
		}

		result = append(result, integration{
			ID:          "jira",
			Name:        "Jira",
			Configured:  jiraConnected,
			AuthMode:    authMode,
			Permissions: jiraPerms,
		})

		// --- Confluence (shares the same Atlassian client) ---
		confluencePerms := []permission{
			{Scope: "read:confluence-content.all", Description: "Search and read Confluence pages and content", Required: true},
			{Scope: "read:confluence-space.summary", Description: "List and browse Confluence spaces", Required: true},
		}
		if cfg.AtlassianUseOAuth() {
			for i := range confluencePerms {
				confluencePerms[i].Granted = new(jiraConnected)
			}
		} else {
			// Basic Auth inherits all permissions of the account.
			for i := range confluencePerms {
				confluencePerms[i].Granted = new(jiraConnected)
			}
		}
		result = append(result, integration{
			ID:          "confluence",
			Name:        "Confluence",
			Configured:  jiraConnected,
			AuthMode:    authMode,
			Permissions: confluencePerms,
		})
	} else {
		result = append(result, integration{
			ID:         "jira",
			Name:       "Jira",
			Configured: false,
			Permissions: []permission{
				{Scope: "BROWSE_PROJECTS", Description: "View projects, issues, and field metadata", Required: true},
				{Scope: "CREATE_ISSUES", Description: "Create new issues (tickets, stories, bugs)", Required: true},
				{Scope: "EDIT_ISSUES", Description: "Update issue descriptions, fields, and team assignments", Required: true},
				{Scope: "TRANSITION_ISSUES", Description: "Move issues to another status", Required: false},
				{Scope: "ASSIGN_ISSUES", Description: "Search assignable users and set issue assignees", Required: false},
			},
		})
		result = append(result, integration{
			ID:         "confluence",
			Name:       "Confluence",
			Configured: false,
			Permissions: []permission{
				{Scope: "read:confluence-content.all", Description: "Search and read Confluence pages and content", Required: true},
				{Scope: "read:confluence-space.summary", Description: "List and browse Confluence spaces", Required: true},
			},
		})
	}

	// --- NVD (National Vulnerability Database) ---
	{
		nvdConfigured := cfg.NVDAPIKey != ""
		authMode := "Public (rate-limited)"
		if nvdConfigured {
			authMode = "API Key"
		}
		nvdPerms := []permission{
			{Scope: "cves/2.0", Description: "Look up CVEs by ID (lookup_cve)", Required: true, Granted: new(true)},
			{Scope: "cves/2.0?keywordSearch", Description: "Search CVEs by keyword (search_cve)", Required: true, Granted: new(true)},
		}
		if nvdConfigured {
			nvdPerms = append(nvdPerms, permission{
				Scope: "apiKey", Description: "API key grants ~50 requests per 30s rolling window", Required: false, Granted: new(true),
			})
		} else {
			nvdPerms = append(nvdPerms, permission{
				Scope: "apiKey", Description: "Without API key, limited to ~5 requests per 30s", Required: false, Granted: new(false),
			})
		}
		result = append(result, integration{
			ID:          "nvd",
			Name:        "NVD",
			Configured:  true,
			AuthMode:    authMode,
			Permissions: nvdPerms,
		})
	}

	// --- Salesforce ---
	if cfg.SalesforceConfigured() {
		sfConnected := clients.Salesforce != nil && clients.Salesforce.Ready()
		sfPerms := []permission{
			{Scope: "query", Description: "Execute SOQL queries (accounts, opportunities, contacts)", Required: true, Granted: new(sfConnected)},
			{Scope: "describe", Description: "Describe SObject metadata (fields, types)", Required: true, Granted: new(sfConnected)},
		}
		// Verify connectivity by checking identity.
		if sfConnected {
			if info, err := clients.Salesforce.GetIdentity(); err == nil {
				sfPerms = append(sfPerms, permission{
					Scope:       "identity",
					Description: fmt.Sprintf("Authenticated as %s (%s)", info.DisplayName, info.Username),
					Required:    false,
					Granted:     new(true),
				})
			}
		}
		result = append(result, integration{
			ID:          "salesforce",
			Name:        "Salesforce",
			Configured:  sfConnected,
			AuthMode:    "OAuth 2.0 (Client Credentials)",
			Permissions: sfPerms,
		})
	} else {
		result = append(result, integration{
			ID:         "salesforce",
			Name:       "Salesforce",
			Configured: false,
			Permissions: []permission{
				{Scope: "query", Description: "Execute SOQL queries (accounts, opportunities, contacts)", Required: true},
				{Scope: "describe", Description: "Describe SObject metadata (fields, types)", Required: true},
			},
		})
	}

	// --- Chorus ---
	if cfg.ChorusConfigured() {
		chorusConnected := clients.Chorus != nil && clients.Chorus.Ready()
		chorusPerms := []permission{
			{Scope: "engagements", Description: "List and search Chorus conversations, meetings, and calls via v3 API", Required: true, Granted: new(chorusConnected)},
			{Scope: "conversations/:id", Description: "Fetch detailed conversation analytics (summary, trackers, action items, deal)", Required: true, Granted: new(chorusConnected)},
			{Scope: "sales-qualifications", Description: "Extract and retrieve Sales Qualification Framework (MEDDIC) analysis from call transcripts", Required: false, Granted: new(chorusConnected)},
			{Scope: "sales-qualifications/writeback-crm", Description: "Write back qualification-derived field updates to CRM", Required: false, Granted: new(chorusConnected)},
		}
		result = append(result, integration{
			ID:          "chorus",
			Name:        "Chorus",
			Configured:  chorusConnected,
			AuthMode:    "API Token",
			Permissions: chorusPerms,
		})
	} else {
		result = append(result, integration{
			ID:         "chorus",
			Name:       "Chorus",
			Configured: false,
			Permissions: []permission{
				{Scope: "engagements", Description: "List and search Chorus conversations, meetings, and calls via v3 API", Required: true},
				{Scope: "conversations/:id", Description: "Fetch detailed conversation analytics", Required: true},
				{Scope: "sales-qualifications", Description: "Extract and retrieve MEDDIC analysis from call transcripts", Required: false},
				{Scope: "sales-qualifications/writeback-crm", Description: "Write back qualification-derived field updates to CRM", Required: false},
			},
		})
	}

	// --- Datadog ---
	if cfg.DatadogConfigured() {
		ddConnected := clients.Datadog != nil
		ddPerms := []permission{
			{Scope: "logs_read_data", Description: "Search and read log entries via Log Search API", Required: true, Granted: new(ddConnected)},
			{Scope: "monitors_read", Description: "List and get monitor details, status, and configuration", Required: true, Granted: new(ddConnected)},
			{Scope: "hosts_read", Description: "List infrastructure hosts and their metadata", Required: true, Granted: new(ddConnected)},
			{Scope: "dashboards_read", Description: "List and read dashboard definitions and widgets", Required: true, Granted: new(ddConnected)},
		}
		activeSites := make(map[string]string)
		if clients.Datadog != nil {
			activeSites["Sites"] = clients.Datadog.Sites()
		}
		result = append(result, integration{
			ID:           "datadog",
			Name:         "Datadog",
			Configured:   ddConnected,
			AuthMode:     "API Key + App Key (per-site)",
			Permissions:  ddPerms,
			ActiveModels: activeSites,
		})
	} else {
		result = append(result, integration{
			ID:         "datadog",
			Name:       "Datadog",
			Configured: false,
			Permissions: []permission{
				{Scope: "logs_read_data", Description: "Search and read log entries via Log Search API", Required: true},
				{Scope: "monitors_read", Description: "List and get monitor details, status, and configuration", Required: true},
				{Scope: "hosts_read", Description: "List infrastructure hosts and their metadata", Required: true},
				{Scope: "dashboards_read", Description: "List and read dashboard definitions and widgets", Required: true},
			},
		})
	}

	{
		rc := cfg.Runtime
		active := map[string]string{}
		if rc.PlannerURL != "" {
			active["Planner (self-hosted)"] = rc.PlannerModel
		}
		models := integration{ID: modelsCard, ActiveModels: active}
		if rc.ModelProvider == llm.ProviderDatabricks {
			models.Name, models.Configured, models.AuthMode = "Claude on Databricks", cfg.DatabricksConfigured(), "OAuth M2M (service principal)"
			models.Permissions = []permission{
				{Scope: "model-services.query", Description: "Query the workspace's model services through its AI Gateway (POST /ai-gateway/anthropic/v1/messages, and /ai-gateway/mlflow/v1/chat/completions for models other than Claude)", Required: true},
				{Scope: "model-services.list", Description: "List the models the workspace serves, so a model family runs on its newest release (GET /api/2.1/unity-catalog/model-services, or /api/2.0/serving-endpoints for endpoint names)", Required: false},
			}
			if clients.Databricks != nil {
				active["Workspace"] = clients.Databricks.Host()
			}
		} else {
			connected := cfg.AnthropicAPIKey != ""
			models.Name, models.Configured, models.AuthMode = "Anthropic", connected, "API key"
			models.Permissions = []permission{
				{Scope: "messages", Description: "Create messages with the configured Claude models (POST /v1/messages)", Required: true, Granted: new(connected)},
				{Scope: "models", Description: "List the models the key can call, so a model family runs on its newest release (GET /v1/models)", Required: false, Granted: new(connected)},
			}
		}
		result = append(result, models)
	}

	{
		awsConnected := clients.AWS != nil
		awsPerms := []permission{
			{Scope: "ce:GetCostAndUsage", Description: "Query daily / monthly cost and usage aggregates with optional group-by (SERVICE, LINKED_ACCOUNT, …)", Required: true, Granted: new(awsConnected)},
			{Scope: "ce:GetCostForecast", Description: "Forecast upcoming cost (tomorrow through +30 days by default)", Required: true, Granted: new(awsConnected)},
			{Scope: "ce:GetDimensionValues", Description: "Enumerate valid dimension values (service names, accounts, usage types) for filtering", Required: false, Granted: new(awsConnected)},
			{Scope: "athena:StartQueryExecution", Description: "Run read-only SQL in a workgroup the role is allowed to use (Cost and Usage Report queries)", Required: false, Granted: new(awsConnected)},
			{Scope: "athena:GetQueryExecution / GetQueryResults", Description: "Poll a running query and fetch its rows", Required: false, Granted: new(awsConnected)},
			{Scope: "athena:StopQueryExecution", Description: "Cancel a query that exceeds the 3-minute cap so a runaway scan stops accruing cost", Required: false, Granted: new(awsConnected)},
			{Scope: "athena:ListWorkGroups / ListDataCatalogs", Description: "Discover which workgroups and data catalogs this role may query", Required: false, Granted: new(awsConnected)},
			{Scope: "athena:ListDatabases / ListTableMetadata / GetTableMetadata", Description: "Browse the Glue catalog: databases, tables, columns and partition keys", Required: false, Granted: new(awsConnected)},
			{Scope: "glue:GetDatabase* / GetTable* / GetPartition*", Description: "Read the Glue catalog entries backing the queried tables", Required: false, Granted: new(awsConnected)},
			{Scope: "s3:GetObject / ListBucket (query source data)", Description: "Read the objects Athena scans, e.g. the Cost and Usage Report", Required: false, Granted: new(awsConnected)},
			{Scope: "s3:PutObject (query results)", Description: "Write query results under the workgroup's result prefix", Required: false, Granted: new(awsConnected)},
		}
		active := map[string]string{}
		if awsConnected {
			active["Signing region"] = clients.AWS.Region()
		}
		authMode := ""
		if cfg.AWSConfigured() {
			authMode = "SDK default credential chain (Cost Explorer / S3 / Athena)"
		}
		if cfg.VectorsIndexARN != "" {
			awsPerms = append(awsPerms, permission{Scope: "bedrock:InvokeModel", Description: "Embed text for search by meaning over memory, workflows and dashboards", Required: false})
			active["Embedding model"] = cfg.EmbeddingModel
		}
		result = append(result, integration{
			ID:           "aws",
			Name:         "AWS",
			Configured:   awsConnected,
			AuthMode:     authMode,
			Permissions:  awsPerms,
			ActiveModels: active,
		})
	}

	{
		costConnected := clients.Azure != nil
		activeScope := map[string]string{}
		if costConnected {
			if ba := clients.Azure.BillingAccountID(); ba != "" {
				activeScope["Billing Account"] = ba
			} else {
				activeScope["Management Group"] = clients.Azure.ManagementGroupID()
			}
			activeScope["Tenant"] = clients.Azure.TenantID()
		}
		authMode := ""
		if cfg.AzureCostConfigured() {
			authMode = "Service principal (Cost Management)"
		}
		result = append(result, integration{
			ID:         "azure",
			Name:       "Azure",
			Configured: costConnected,
			AuthMode:   authMode,
			Permissions: []permission{
				{Scope: "Microsoft.CostManagement/query/action", Description: "Query daily / monthly cost aggregates with optional group-by (ServiceName, ResourceGroupName, ResourceLocation, …)", Required: true, Granted: new(costConnected)},
				{Scope: "Microsoft.CostManagement/forecast/action", Description: "Forecast upcoming cost (today through +30 days by default)", Required: true, Granted: new(costConnected)},
				{Scope: "Microsoft.CostManagement/dimensions/read", Description: "Enumerate dimension values (service names, resource groups, regions) for filtering", Required: false, Granted: new(costConnected)},
			},
			ActiveModels: activeScope,
		})
	}

	// --- Databricks (SQL Statement Execution) ---
	{
		dbConnected := clients.Databricks != nil && clients.Databricks.Ready()
		dbPerms := []permission{
			{Scope: "sql.statement-execution", Description: "Run read-only SQL statements against a SQL warehouse (POST /api/2.0/sql/statements)", Required: true, Granted: new(dbConnected)},
			{Scope: "sql.warehouse.canuse", Description: "CAN USE on the target SQL warehouse that executes statements", Required: true, Granted: new(dbConnected)},
		}
		activeDB := map[string]string{}
		if clients.Databricks != nil {
			activeDB["Host"] = clients.Databricks.Host()
			activeDB["Warehouse"] = clients.Databricks.WarehouseID()
		}
		result = append(result, integration{
			ID:           "databricks",
			Name:         "Databricks",
			Configured:   cfg.DatabricksConfigured(),
			AuthMode:     "OAuth M2M (service principal)",
			Permissions:  dbPerms,
			ActiveModels: activeDB,
		})
	}

	// --- ClickHouse (Cloud usage cost and read-only SQL) ---
	{
		var chPerms []permission
		if cfg.ClickHouseConfigured() {
			chConnected := clients.ClickHouse != nil && clients.ClickHouse.Ready()
			chPerms = append(chPerms, permission{Scope: "billing.usageCost.read", Description: "Read organization usage-cost reports (GET /v1/organizations/{org}/usageCost)", Required: true, Granted: new(chConnected)})
		}
		if cfg.ClickHouseQueryConfigured() {
			chQueryConnected := clients.ClickHouse != nil && clients.ClickHouse.QueryReady()
			chPerms = append(chPerms,
				permission{Scope: "clickhouse", Description: "Schemas, tables and aggregates: every output column an aggregate or a GROUP BY key", Required: false, Granted: new(chQueryConnected)},
				permission{Scope: "clickhouse-lookup", Description: "A few rows by id, values masked, within an hourly row budget per person (needs the masking key)", Required: false, Granted: new(chQueryConnected && cfg.DatabaseMaskingKey != "")},
				permission{Scope: "clickhouse-diagnose", Description: "Slow statements from the query log with every literal removed, and read estimates", Required: false, Granted: new(chQueryConnected)},
			)
		}
		activeCH := map[string]string{}
		if clients.ClickHouse != nil {
			if clients.ClickHouse.OrganizationID() != "" {
				activeCH["Organization"] = clients.ClickHouse.OrganizationID()
			}
			if names := clients.ClickHouse.Connections(); len(names) > 0 {
				activeCH["SQL connections"] = strings.Join(names, ", ")
			}
			if waiting := clients.ClickHouse.NotConnected(); len(waiting) > 0 {
				activeCH["Not connected yet"] = strings.Join(waiting, ", ")
			}
		}
		result = append(result, integration{
			ID:           "clickhouse",
			Name:         "ClickHouse",
			Configured:   cfg.ClickHouseConfigured() || cfg.ClickHouseQueryConfigured(),
			AuthMode:     "HTTP Basic (Cloud API key, read-only database users)",
			Permissions:  chPerms,
			ActiveModels: activeCH,
		})
	}

	// --- PostgreSQL (read-only SQL) ---
	{
		pgConnected := clients.Postgres.Ready()
		activePG := map[string]string{}
		if names := clients.Postgres.Connections(); len(names) > 0 {
			activePG["Databases"] = strings.Join(names, ", ")
		}
		if waiting := clients.Postgres.NotConnected(); len(waiting) > 0 {
			activePG["Not connected yet"] = strings.Join(waiting, ", ")
		}
		result = append(result, integration{
			ID:         "postgres",
			Name:       "PostgreSQL",
			Configured: cfg.PostgresConfigured(),
			AuthMode:   "Connection URLs with read-only roles",
			Permissions: []permission{
				{Scope: "postgres", Description: "Schemas, tables and aggregates: every output column an aggregate or a GROUP BY key", Required: true, Granted: new(pgConnected)},
				{Scope: "postgres-lookup", Description: "A few rows by id, text masked, within an hourly row budget per person (needs the masking key)", Required: false, Granted: new(pgConnected && cfg.DatabaseMaskingKey != "")},
				{Scope: "postgres-config", Description: "Rows of the configuration tables the data policy names, secrets masked (needs the masking key)", Required: false, Granted: new(pgConnected && cfg.DatabaseMaskingKey != "" && hasConfigTables(cfg))},
			},
			ActiveModels: activePG,
		})
	}

	// --- Freshworks (Freshdesk / Freshchat / CRM) ---
	{
		fwPerms := []permission{
			{Scope: "freshdesk.tickets.read", Description: "Read Freshdesk tickets and conversations", Required: false, Granted: new(cfg.FreshdeskConfigured())},
			{Scope: "freshdesk.tickets.write", Description: "Add private (internal) notes and tags to Freshdesk tickets", Required: false, Granted: new(cfg.FreshdeskConfigured())},
			{Scope: "freshchat.conversations.read", Description: "Read Freshchat conversations and messages", Required: false, Granted: new(cfg.FreshchatConfigured())},
			{Scope: "crm.records.read", Description: "Read Freshworks CRM contacts, deals and search", Required: false, Granted: new(cfg.FreshworksCRMConfigured())},
		}
		activeFW := map[string]string{}
		if clients.Freshworks != nil {
			if p := clients.Freshworks.Products(); len(p) > 0 {
				activeFW["Products"] = strings.Join(p, ", ")
			}
		}
		result = append(result, integration{
			ID:           "freshworks",
			Name:         "Freshworks",
			Configured:   cfg.FreshworksConfigured(),
			AuthMode:     "API key / Bearer token",
			Permissions:  fwPerms,
			ActiveModels: activeFW,
		})
	}

	// --- Browser (code sessions, through the session gateway) ---
	{
		rc := cfg.Runtime
		hosts, _ := browser.ParseHosts(rc.BrowserHosts)
		signedIn := !hosts.Empty() && rc.BrowserLoginOrigin != ""
		active := map[string]string{}
		auth := "Session gateway proxy"
		if !hosts.Empty() {
			active["Hosts"] = strings.Join(hosts.Names(), ", ")
		}
		if signedIn {
			active["Signs in to"], active["As"] = rc.BrowserLoginOrigin, rc.BrowserLoginUsername
			auth += " + Cognito SRP sign-in"
		}
		result = append(result, integration{
			ID:         browser.Integration,
			Name:       "Browser",
			Configured: !hosts.Empty(),
			AuthMode:   auth,
			Permissions: []permission{
				{Scope: "hosts", Description: "Code sessions open TLS tunnels to the listed hosts through the session gateway, only while a request runs (BROWSER_HOSTS)", Required: true, Granted: new(!hosts.Empty())},
				{Scope: "sign-in", Description: "The gateway signs the browser in as one test account; the pod gets short-lived tokens, never the password or a refresh token", Required: false, Granted: new(signedIn)},
			},
			ActiveModels: active,
		})
	}

	// --- Downloads (code sessions, through the session gateway) ---
	{
		hosts, _ := downloads.ParseHosts(cfg.Runtime.DownloadHosts)
		creds, _ := downloads.ParseCredentials(cfg.DownloadCredentials)
		active := map[string]string{}
		if !hosts.Empty() {
			active["Hosts"] = strings.Join(hosts.Names(), ", ")
		}
		if len(creds) > 0 {
			active["Signs in to"] = strings.Join(slices.Sorted(maps.Keys(creds)), ", ")
		}
		result = append(result, integration{
			ID:         downloads.Integration,
			Name:       "Downloads",
			Configured: !hosts.Empty(),
			AuthMode:   "Session gateway, GET and HEAD only",
			Permissions: []permission{
				{Scope: "hosts", Description: "Commands of code sessions download from the listed hosts through the session gateway, only while a request runs (DOWNLOAD_HOSTS)", Required: true, Granted: new(!hosts.Empty())},
				{Scope: "credentials", Description: "The gateway signs in to the hosts that have a credential (DOWNLOAD_CREDENTIALS), and to AWS CodeArtifact repositories as its own AWS identity; the pod never holds one", Required: false, Granted: new(len(creds) > 0)},
			},
			ActiveModels: active,
		})
	}

	// --- Document360 (knowledge base, read-only) ---
	{
		d360Connected := clients.Document360 != nil && clients.Document360.Ready()
		d360Perms := []permission{
			{Scope: "projects.read", Description: "Resolve the project and list its workspaces (GET /v3/projects, /workspaces)", Required: true, Granted: new(d360Connected)},
			{Scope: "articles.read", Description: "List categories and articles, and read published article content", Required: true, Granted: new(d360Connected)},
			{Scope: "search.read", Description: "Keyword search over published, visible articles in a workspace", Required: true, Granted: new(d360Connected)},
		}
		activeD360 := map[string]string{}
		if clients.Document360 != nil {
			activeD360["Region"] = clients.Document360.Region()
			activeD360["Project"] = clients.Document360.ProjectLabel()
		}
		result = append(result, integration{
			ID:           "document360",
			Name:         "Document360",
			Configured:   cfg.Document360Configured(),
			AuthMode:     "Scoped API key (X-API-Key)",
			Permissions:  d360Perms,
			ActiveModels: activeD360,
		})
	}

	// --- Grafana (read-only) ---
	{
		gfConnected := clients.Grafana != nil && clients.Grafana.Ready()
		gfPerms := []permission{
			{Scope: "dashboards:read", Description: "Search dashboards and folders, and read dashboard definitions and panel queries", Required: true, Granted: new(gfConnected)},
			{Scope: "datasources:query", Description: "Run saved panel queries and read-only ClickHouse queries for logs, metrics, traces and SQL (POST /api/ds/query)", Required: true, Granted: new(gfConnected)},
			{Scope: "datasources:read", Description: "List datasources and read their settings", Required: false, Granted: new(gfConnected)},
			{Scope: "annotations:read", Description: "Read annotations on dashboards and the organization", Required: false, Granted: new(gfConnected)},
		}
		activeGF := map[string]string{}
		if clients.Grafana != nil {
			activeGF["Instance"] = clients.Grafana.BaseURL()
			if id := clients.Grafana.Identity(); id != "" {
				activeGF["Service account"] = id
			}
		}
		result = append(result, integration{
			ID:           "grafana",
			Name:         "Grafana",
			Configured:   cfg.GrafanaConfigured(),
			AuthMode:     "Service-account token (Bearer)",
			Permissions:  gfPerms,
			ActiveModels: activeGF,
		})
	}

	// --- Figma (read-only) ---
	{
		activeFigma := map[string]string{}
		if teams := clients.Figma.Teams(); len(teams) > 0 {
			activeFigma["Teams"] = strings.Join(teams, ", ")
		}
		result = append(result, integration{
			ID:         "figma",
			Name:       "Figma",
			Configured: cfg.FigmaConfigured(),
			AuthMode:   "Personal or plan access token (X-Figma-Token)",
			Permissions: []permission{
				{Scope: "file_content:read", Description: "Read file outlines and node details, and render nodes to images", Required: true},
				{Scope: "file_comments:read", Description: "Read comment threads", Required: false},
				{Scope: "library_content:read", Description: "List the components and styles a file publishes", Required: false},
				{Scope: "folders:read", Description: "List a team's folders, a folder's subfolders and its files", Required: false},
			},
			ActiveModels: activeFigma,
		})
	}

	// --- Google Drive / Sheets ---
	{
		gConnected := clients.Google != nil && clients.Google.Ready()
		gPerms := []permission{
			{Scope: "drive.readonly (shared folders)", Description: "Discover and search the Drive folders shared with the service account", Required: true, Granted: new(gConnected)},
			{Scope: "drive.files.download", Description: "Stream and read file contents (CSV/text raw, Docs and Sheets exported to text)", Required: true, Granted: new(gConnected)},
			{Scope: "spreadsheets.read", Description: "Read cell ranges from a spreadsheet in a shared folder", Required: true, Granted: new(gConnected)},
			{Scope: "spreadsheets.write", Description: "Append rows to a tab of a spreadsheet in a shared folder (batched)", Required: true, Granted: new(gConnected)},
		}
		activeG := map[string]string{}
		if clients.Google != nil {
			if e := clients.Google.ServiceAccountEmail(); e != "" {
				activeG["Service account"] = e
			}
			if p := clients.Google.ProjectID(); p != "" {
				activeG["Project"] = p
			}
			if pinned := clients.Google.PinnedFolders(); len(pinned) > 0 {
				activeG["Scope"] = fmt.Sprintf("pinned to %d folder(s)", len(pinned))
			} else {
				activeG["Scope"] = "all folders shared with the service account"
			}
			// Best-effort: shows the operator what the connector actually sees
			// without making the panel refresh depend on a Drive round-trip.
			if gConnected {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				if roots, rerr := clients.Google.Roots(ctx); rerr == nil {
					names := make([]string, 0, len(roots))
					for _, r := range roots {
						names = append(names, r.Name)
					}
					activeG["Reachable folders"] = fmt.Sprintf("%d", len(roots))
					if len(names) > 0 && len(names) <= 8 {
						activeG["Folders"] = strings.Join(names, ", ")
					}
				}
				cancel()
			}
			if sc := clients.Google.Scopes(); sc != "" {
				activeG["Scopes"] = sc
			}
		}
		result = append(result, integration{
			ID:           "google",
			Name:         "Google Drive / Sheets",
			Configured:   cfg.GoogleConfigured(),
			AuthMode:     "Service account (JWT bearer)",
			Permissions:  gPerms,
			ActiveModels: activeG,
		})
	}

	// Populate each integration's tool list for the home page "Tools" tab.
	for i := range result {
		result[i].Tools = integrationToolNames(result[i].ID)
	}

	integrationsMu.Lock()
	integrationsCache = result
	integrationsMu.Unlock()
	log.Println("Integration permissions refreshed")
}

// withModels adds the models sessions run on now to the model provider's card, which is built before they are known.
func withModels(cards []integration, lineup llm.Lineup) []integration {
	out := slices.Clone(cards)
	for i := range out {
		if out[i].ID != modelsCard {
			continue
		}
		active := map[string]string{}
		maps.Copy(active, out[i].ActiveModels)
		for _, m := range lineup {
			active[m.Name] = m.ID
		}
		out[i].ActiveModels = active
	}
	return out
}

// startIntegrationsRefresher runs refreshIntegrations once immediately and
// then again every hour in a background goroutine.
func startIntegrationsRefresher(cfg *config.Config, slackClient *slack.Client, clients commands.Clients) {
	refreshIntegrations(cfg, slackClient, clients)

	safego.Go("integrations: refresh loop", func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			// Guarded per tick so one bad refresh cannot end the loop.
			safego.Run("integrations: refresh", func() {
				refreshIntegrations(cfg, slackClient, clients)
			})
		}
	})
}

func openState(ctx context.Context, target string) (*store.Backend, error) {
	if target == config.MemoryBackend {
		log.Printf("WARNING: S3_BACKEND_ARN=%s keeps all state in this process: for local runs only, everything is lost on exit", config.MemoryBackend)
		return store.NewMemory(), nil
	}
	return store.Open(ctx, target)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "api-types" {
		if err := writeAPITypes(os.Args[2:]); err != nil {
			log.Fatalf("api-types: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "guide-facts" {
		module, err := guideFacts(".")
		if err == nil {
			err = writeGenerated(os.Args[2:], module)
		}
		if err != nil {
			log.Fatalf("guide-facts: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "design" {
		if err := serveDesign(os.Args[2:]); err != nil {
			log.Fatalf("design: %v", err)
		}
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	slackClient := slack.NewClient(cfg.SlackBotToken, cfg.Runtime.SlackAPIURL)

	var ghClient *github.Client
	switch {
	case cfg.GitHubAppConfigured():
		ghClient, err = github.NewAppClient(github.AppConfig{ID: cfg.GitHubAppID, InstallationID: cfg.GitHubAppInstallation(), PrivateKey: cfg.GitHubAppPrivateKey})
		if err != nil {
			log.Fatalf("GitHub App setup failed: %v", err)
		}
		log.Printf("GitHub: authenticating as GitHub App %s", cfg.GitHubAppID)
	case cfg.GitHubToken != "":
		ghClient = github.NewClient(cfg.GitHubToken)
	}

	var jiraClient *atlassian.Client

	if cfg.AtlassianConfigured() {
		if cfg.AtlassianUseOAuth() {
			jiraClient = atlassian.NewOAuthClient(cfg.AtlassianURL, cfg.AtlassianClientID, cfg.AtlassianClientSecret, cfg.JiraProject)
			if jiraClient.Ready() {
				log.Printf("Atlassian integration enabled (OAuth): %s (default project: %s)", cfg.AtlassianURL, cfg.JiraProject)
			} else {
				log.Printf("Atlassian integration configured (OAuth) but not yet connected — retrying in background")
			}
		} else {
			jiraClient = atlassian.NewClient(cfg.AtlassianURL, cfg.AtlassianEmail, cfg.AtlassianAPIToken, cfg.JiraProject)
			log.Printf("Atlassian integration enabled (Basic Auth): %s (default project: %s)", cfg.AtlassianURL, cfg.JiraProject)
		}
	}

	// The NVD API works without a key, at a lower rate limit.
	var nvdClient *nvd.Client
	if cfg.NVDAPIKey != "" {
		nvdClient = nvd.NewClient(cfg.NVDAPIKey)
		log.Printf("NVD integration enabled (API key set)")
	} else {
		nvdClient = nvd.NewClient("")
		log.Printf("NVD integration enabled (no API key — rate-limited)")
	}

	// If the initial OAuth handshake fails the service continues and the client
	// retries in the background every 5 seconds until it connects.
	var sfClient *salesforce.Client
	if cfg.SalesforceConfigured() {
		sfClient = salesforce.NewClient(cfg.SFConsumerKey, cfg.SFConsumerSecret, cfg.SFLoginURL)
		if sfClient.Ready() {
			log.Printf("Salesforce integration enabled (instance: %s)", sfClient.InstanceURL())
		} else {
			log.Printf("Salesforce integration configured but not yet connected — retrying in background")
		}
	}

	var chorusClient *chorus.Client
	if cfg.ChorusConfigured() {
		chorusClient = chorus.NewClient(cfg.ChorusAPIToken, cfg.ChorusBaseURL)
		log.Printf("Chorus integration enabled")
	}

	// Datadog multi-client — supports both US (datadoghq.com) and EU (datadoghq.eu) sites.
	var datadogClients *datadog.MultiClient
	if cfg.DatadogConfigured() {
		datadogClients = datadog.NewMultiClient(cfg.DDAPIKeyUS, cfg.DDAppKeyUS, cfg.DDAPIKeyEU, cfg.DDAppKeyEU)
		log.Printf("Datadog integration enabled (sites: %s)", datadogClients.Sites())
	}

	// AWS tools client — Cost Explorer and Athena sign with the
	// AWS_INTEGRATION_* keys when set, S3 with the default SDK chain
	// (env vars / AWS_PROFILE / IRSA / IMDS), as everything does without keys.
	// We only attempt to construct the client when something in the
	// environment looks like AWS credentials, so that local dev without AWS
	// does not spam warning lines. A failed Retrieve() in NewClient is logged
	// and the client is left nil so tools report a clear "not configured" error.
	var awsClient *aws.Client
	if cfg.AWSConfigured() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		awsClient, err = aws.NewClient(ctx, cfg.AWSRegion, aws.Keys{
			AccessKeyID:     cfg.AWSIntegrationAccessKeyID,
			SecretAccessKey: cfg.AWSIntegrationSecretAccessKey,
			SessionToken:    cfg.AWSIntegrationSessionToken,
		})
		cancel()
		if err != nil {
			log.Printf("AWS integration misconfigured (tools will be unavailable): %v", err)
			awsClient = nil
		} else {
			log.Printf("AWS integration enabled (signing region: %s)", awsClient.Region())
		}
	}

	// Azure Cost Management client — OAuth client-credentials against AAD.
	// Only attempted when all four service-principal env vars are present;
	// a failed token probe in NewClient leaves the client nil so tools
	// report a clear "not configured" error.
	var azureClient *azure.Client
	if cfg.AzureCostConfigured() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		azureClient, err = azure.NewClient(ctx, cfg.AzureTenantID, cfg.AzureClientID, cfg.AzureClientSecret, cfg.AzureManagementGroupID, cfg.AzureBillingAccountID, cfg.AzureAuthorityHost, cfg.AzureManagementHost)
		cancel()
		if err != nil {
			log.Printf("Azure integration misconfigured (tools will be unavailable): %v", err)
			azureClient = nil
		} else {
			if ba := azureClient.BillingAccountID(); ba != "" {
				log.Printf("Azure integration enabled (billing account: %s, tenant: %s)", ba, azureClient.TenantID())
			} else {
				log.Printf("Azure integration enabled (management group: %s, tenant: %s)", azureClient.ManagementGroupID(), azureClient.TenantID())
			}
		}
	}

	// Databricks SQL warehouse client — OAuth 2.0 M2M (service principal)
	// against the workspace token endpoint. NewClient probes connectivity in
	// the background and retries, so the query tool becomes available once the
	// first token exchange succeeds. The sign-in is shared with the model
	// provider when MODEL_PROVIDER is databricks.
	var databricksAuth *databricks.Auth
	var databricksClient *databricks.Client
	if cfg.DatabricksConfigured() {
		databricksAuth = databricks.NewAuth(cfg.DatabricksClientID, cfg.DatabricksClientSecret)
		databricksClient = databricks.NewClient(databricksAuth, cfg.DatabricksHost, cfg.DatabricksWarehouseID, cfg.DatabricksAllowedHostList())
		log.Printf("Databricks integration enabled (host: %s, warehouse: %s)", databricksClient.Host(), databricksClient.WarehouseID())
	}

	// ClickHouse client — the Cloud usage-cost API (HTTP Basic key ID + secret)
	// and/or read-only SQL on each configured server's HTTP interface. NewClient
	// probes each surface in the background, so each tool becomes available once
	// its first call succeeds. Built when EITHER surface is configured.
	var clickhouseClient *clickhouse.Client
	if cfg.ClickHouseConfigured() || cfg.ClickHouseQueryConfigured() {
		if c, err := clickhouse.NewClient(cfg.ClickHouseKeyID, cfg.ClickHouseKeySecret, cfg.ClickHouseOrganizationID, cfg.ClickHouseQueryDSNs); err != nil {
			log.Printf("ClickHouse integration disabled — invalid configuration: %v", err)
		} else {
			clickhouseClient = c
			if cfg.ClickHouseConfigured() {
				log.Printf("ClickHouse integration enabled (organization: %s)", c.OrganizationID())
			}
			if names := c.Connections(); len(names) > 0 {
				log.Printf("ClickHouse SQL enabled (connections: %s)", strings.Join(names, ", "))
			}
		}
	}

	// Freshworks suite (read-only) — Freshdesk (tickets), Freshchat
	// (conversations) and Freshworks CRM (sales). Each product is configured
	// independently; the umbrella client leaves a product's sub-client nil when
	// its credentials are absent, and the command layer only advertises the
	// tools whose product is configured.
	var freshworksClient *freshworks.Client
	if cfg.FreshworksConfigured() {
		freshworksClient = freshworks.NewClient(cfg.FreshdeskDomain, cfg.FreshdeskAPIKey, cfg.FreshchatURL, cfg.FreshchatAPIToken, cfg.FreshworksCRMDomain, cfg.FreshworksCRMAPIKey)
		log.Printf("Freshworks integration enabled (products: %v)", freshworksClient.Products())
	}

	// Document360 client (read-only) — a scoped API key against the v3
	// customer API. The project is verified or discovered in the background
	// with retries, so the tools appear once the key is accepted.
	var document360Client *document360.Client
	if cfg.Document360Configured() {
		if c, err := document360.NewClient(cfg.Document360APIKey, cfg.Document360ProjectID, cfg.Document360Region); err != nil {
			log.Printf("Document360 integration disabled — invalid configuration: %v", err)
		} else {
			document360Client = c
			log.Printf("Document360 integration enabled (region: %s, project: %s)", c.Region(), c.ProjectLabel())
		}
	}

	var grafanaClient *grafana.Client
	if cfg.GrafanaConfigured() {
		if c, err := grafana.NewClient(cfg.GrafanaURL, cfg.GrafanaServiceAccountToken); err != nil {
			log.Printf("Grafana integration disabled — invalid configuration: %v", err)
		} else {
			grafanaClient = c
			log.Printf("Grafana integration enabled (instance: %s)", c.BaseURL())
		}
	}

	var figmaClient *figma.Client
	if cfg.FigmaConfigured() {
		if c, err := figma.NewClient(cfg.FigmaAPIToken, cfg.FigmaTeamIDs); err != nil {
			log.Printf("Figma integration disabled — invalid configuration: %v", err)
		} else {
			figmaClient = c
			log.Printf("Figma integration enabled (%d configured teams)", len(c.Teams()))
		}
	}

	var postgresClient *postgres.Client
	if cfg.PostgresConfigured() {
		if c, err := postgres.NewClient(cfg.PostgresDSNs); err != nil {
			log.Printf("PostgreSQL integration disabled — invalid configuration: %v", err)
		} else {
			postgresClient = c
			log.Printf("PostgreSQL integration enabled (databases: %s)", strings.Join(c.Connections(), ", "))
		}
	}

	// Google Drive / Sheets client — a service account authenticating with the
	// JWT-bearer grant. Scope is the Drive share itself: the client discovers
	// every folder and shared drive that has been shared with the account and
	// works across all of them, so granting access is a Drive share with no
	// redeploy. google-drive-folder-ids optionally confines it to specific
	// folders instead.
	//
	// NewClient fails only on an unusable key (a deployment mistake worth logging
	// loudly); a failed first token exchange leaves the client disconnected and
	// retrying in the background, so the tools become available once it connects.
	// Reachable folders are resolved once at boot so a deployment where nothing
	// was shared with the service account says so in the logs rather than
	// surfacing as a puzzling empty search on the first workflow tick.
	var googleClient *google.Client
	if cfg.GoogleConfigured() {
		googleClient, err = google.NewClient(cfg.GoogleCredentialsJSON, cfg.GoogleDriveFolderIDs, cfg.GoogleScopes)
		if err != nil {
			log.Printf("Google integration misconfigured (tools will be unavailable): %v", err)
			googleClient = nil
		} else {
			scope := "all folders shared with the account"
			if pinned := googleClient.PinnedFolders(); len(pinned) > 0 {
				scope = "pinned to " + strings.Join(pinned, ", ")
			}
			log.Printf("Google integration enabled (service account: %s, scope: %s)", googleClient.ServiceAccountEmail(), scope)

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			roots, verr := googleClient.VerifyAccess(ctx)
			cancel()
			switch {
			case verr != nil:
				log.Printf("Google Drive access check failed — %v", verr)
			case len(roots) == 1:
				log.Printf("Google Drive: 1 folder reachable (%q, %s) — it will be used automatically", roots[0].Name, roots[0].ID)
			default:
				names := make([]string, 0, len(roots))
				for _, r := range roots {
					names = append(names, fmt.Sprintf("%q", r.Name))
				}
				log.Printf("Google Drive: %d locations reachable: %s", len(roots), strings.Join(names, ", "))
			}
		}
	}

	clients := commands.Clients{
		Slack: slackClient, GitHub: ghClient, Jira: jiraClient, NVD: nvdClient, Salesforce: sfClient, Chorus: chorusClient,
		Datadog: datadogClients, AWS: awsClient, Azure: azureClient, Databricks: databricksClient, ClickHouse: clickhouseClient,
		Freshworks: freshworksClient, Google: googleClient, Document360: document360Client, Grafana: grafanaClient, Figma: figmaClient,
		Postgres: postgresClient,
	}
	startIntegrationsRefresher(cfg, slackClient, clients)

	// Every registry below reads and writes the state bucket and keeps only a
	// cache in memory, so any replica can serve any request and a restart loses nothing.
	bootCtx, cancelBoot := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelBoot()
	backend, err := openState(bootCtx, cfg.StateBackendARN)
	if err != nil {
		log.Fatalf("state backend: %v", err)
	}
	log.Printf("State backend: %s (region %s, instance %s)", backend, backend.Region(), store.InstanceID())
	if awsClient != nil {
		awsClient.Protect(backend.Bucket())
	}

	// Every replica runs a queue worker: a task is claimed with a conditional write, so no leader is involved.
	tasks := queue.New(backend)

	// Work is recorded while it runs, so a restart can tell what never finished from what is simply not running.
	inflight := journal.New(backend)

	var vectorIndex *vectors.Index
	var vectorErr error
	if cfg.VectorsIndexARN != "" {
		vectorIndex, vectorErr = openVectorIndex(bootCtx, cfg)
	}

	userContextStore := commands.NewUserContextStore(backend, vectorIndex)
	userContextStore.UseQueue(tasks)
	log.Printf("User-context store: %suser-context/ (TTL=%s, semantic=%t)", backend, commands.UserContextTTL, userContextStore.Semantic())

	// Boot only loads state: sync tickers and workflow schedules start once this replica holds the scheduling lease.
	sensitiveSet := sensitive.NewSet(cfg.Runtime.SensitiveIntegrations)
	sensitiveIDs := sensitive.Inherit{Classifier: sensitiveSet, Family: commands.IntegrationFamily}
	dashExec := dashboards.Guard(dashboards.NewExecutor(dashboards.Clients{
		Jira:    jiraClient,
		SF:      sfClient,
		Chorus:  chorusClient,
		Datadog: datadogClients,
		GitHub:  ghClient,
	}), sensitiveIDs)
	dashRegistry := dashboards.New(backend, dashExec)
	if err := dashRegistry.LoadAll(bootCtx); err != nil {
		log.Fatalf("failed to load dashboards: %v", err)
	}
	defer dashRegistry.StopAll()

	wfRegistry := workflows.New(backend, nil)
	wfRegistry.UseQueue(tasks)
	wfRegistry.UseJournal(inflight)
	if err := wfRegistry.LoadAll(bootCtx); err != nil {
		log.Fatalf("failed to load workflows: %v", err)
	}
	defer wfRegistry.StopAll()

	catalogIndex := catalog.New(backend, wfRegistry, dashRegistry)
	catalogIndex.SetIndex(vectorIndex)

	billingStore, err := billing.New(bootCtx, backend)
	if err != nil {
		log.Fatalf("failed to init billing store: %v", err)
	}
	log.Printf("Usage & billing store: %sbilling/ (%d month(s))", backend, billingStore.Months())
	billingStop := make(chan struct{})
	billingDone := billingStore.StartFlusher(billingStop)
	billing.StartPriceSync(billingStop)

	// Kept apart from the usage ledger on purpose: it records no requester, channel or owner.
	perfStore, err := metrics.New(bootCtx, backend)
	if err != nil {
		log.Fatalf("failed to init metrics store: %v", err)
	}
	log.Printf("Performance store: %smetrics/ (%d month(s))", backend, perfStore.Months())
	perfStop := make(chan struct{})
	perfDone := perfStore.StartFlusher(perfStop)
	perfStore.SetQueueStats(func() any { return tasks.Stats() })
	perfStore.SetDependencies(func() any { return llm.Dependencies() })

	var pullLister pullstats.Lister
	if ghClient != nil {
		pullLister = ghClient
	}
	pullLedger, err := pullstats.New(bootCtx, backend, pullLister, pullSyncInterval)
	if err != nil {
		log.Fatalf("failed to init pull request ledger: %v", err)
	}
	log.Printf("Pull request ledger: %s%s (%d pull request(s), synced every %s)", backend, pullstats.Prefix, pullLedger.Count(), pullSyncInterval)

	skillRegistry, err := skills.New(bootCtx, backend)
	if err != nil {
		log.Fatalf("failed to load skills: %v", err)
	}
	log.Printf("Skills store: %sskills/ (%d custom skill(s))", backend, skillRegistry.Count())
	mcpRegistry, err := mcp.New(bootCtx, backend)
	if err != nil {
		log.Fatalf("failed to load MCP connectors: %v", err)
	}
	log.Printf("MCP connectors store: %smcp/ (%d connector(s))", backend, mcpRegistry.Count())
	mcp.SetAllowedEnv(cfg.MCPAllowedEnv)
	if len(cfg.MCPAllowedEnv) > 0 {
		log.Printf("MCP connectors may expand MCP_* and %v", cfg.MCPAllowedEnv)
	}

	tools := commands.NewRouter(clients, cfg.AppURL)
	tools.SetRegistries(dashRegistry, wfRegistry)
	tools.SetMCP(mcpRegistry)
	tools.SetCatalog(catalogIndex)
	tools.SetPerf(perfStore)
	tools.SetDataAccess(newDataAccess(cfg, backend))
	setToolDescriptions(tools.Toolbox(), sensitiveIDs)
	logSensitive(sensitiveSet, tools.Toolbox())

	rt, err := newRuntime(bootCtx, runtimeDeps{
		cfg: cfg, backend: backend, slack: slackClient, github: ghClient, tools: tools, skills: skillRegistry,
		memory: personMemory{store: userContextStore}, usage: billingStore.Record, turns: perfStore.RecordTurn, calls: perfStore.RecordCall,
		sensitive: sensitive.Union{sensitiveIDs, mcpRegistry}, databricks: databricksAuth,
	})
	if err != nil {
		log.Fatalf("runtime: %v", err)
	}
	profiles := rt.planner
	if cfg.Runtime.PlannerProfilesPerHour == 0 {
		profiles = nil
	}
	enricher := newProfileEnricher(slackClient, profiles)
	userContextStore.SetEnricher(enricher)
	billingStore.SetUserNameResolver(enricher.displayName)
	userContextStore.SetSummaryBudget(cfg.Runtime.PlannerProfilesPerHour)
	wfRegistry.SetExecutor(workflowRuns{rt})
	items := itemSource{jira: jiraClient, slack: &slackItems{client: slackClient}}
	if freshworksClient != nil {
		items.desk = freshworksClient.Desk
	}
	wfRegistry.UseItems(items)
	rt.ctrl.Register(sessions.KindWorkflow, rt.workflowHooks())
	dashRegistry.SetPromptRenderer(dashboardRuns{rt})
	wfRegistry.SetServiceCheck(rt.checkService)
	dashRegistry.SetServiceCheck(rt.checkService)
	tools.SetViewerCheck(rt.personMayView)

	skillRegistry.SetAuthorizer(rt.requireRole(access.RoleSkillAdmin))
	mcpRegistry.SetAuthorizer(rt.requireRole(access.RoleConnectorAdmin))

	// The state bucket holds transcripts and connector settings, so its view takes a role.
	backendUI := newBackendView(backend, rt.hasRole(access.RoleStateViewer))
	backendUI.setIndex(vectorIndex)
	if vectorErr != nil {
		log.Printf("Vector index disabled, retrying every %s: %v", vectorIndexRetry, vectorErr)
		retryVectorIndex(cfg, func(index *vectors.Index) {
			userContextStore.SetIndex(index)
			catalogIndex.SetIndex(index)
			backendUI.setIndex(index)
		})
	}

	var projRegistry *projects.Registry
	if cfg.ProjectsEnabled {
		projRegistry = projects.New(projects.Deps{
			Backend: backend,
			GitHub:  ghClient,
			Datadog: datadogClients,
			Skills:  skillRegistry.ProjectInstructions,
			SkillKnown: func(id string) bool {
				return slices.ContainsFunc(skillRegistry.Catalog(), func(e skills.Entry) bool { return e.ID == id })
			},
			Slack:      slackClient,
			Connectors: mcpRegistry,
			Tickets:    projects.JiraTickets(jiraClient),
			Issues:     projects.JiraIssues(jiraClient),
			Sessions:   rt.ctrl,
			Launcher:   projectLauncher{rt},
		})
		rt.ctrl.Register(sessions.KindProject, projRegistry.SessionHooks())
		projRegistry.UseQueue(tasks)
		if err := projRegistry.Load(bootCtx); err != nil {
			log.Fatalf("projects: %v", err)
		}
		defer projRegistry.StopAll()
		uiPages["projects"] = true
		log.Printf("Projects: %s%s (%d project(s), sessions run as %q unless a project names another service principal)", backend, projects.Prefix, projRegistry.Count(), projects.DefaultRunAs)
	}

	// The shell is public; what it shows comes from the API, which is where access is decided.
	uiContent, _ := fs.Sub(uiFS, "ui")
	assets, err := newConsoleAssets(uiContent)
	if err != nil {
		log.Fatalf("console: %v", err)
	}
	uiStatic := http.StripPrefix("/ui/", assets)
	// One mux holds everything the console is made of, so the desktop app can be served the same files under /api/desktop.
	consoleUI := http.NewServeMux()
	if assets.shell != nil {
		serveShell := assets.serveShell
		// One handler for every two-segment page: the mux would refuse two wildcard patterns of the same shape as ambiguous.
		consoleUI.HandleFunc("/ui/{first}/{second}", func(w http.ResponseWriter, r *http.Request) {
			first, second := r.PathValue("first"), r.PathValue("second")
			switch {
			case first == "project" && projRegistry != nil && store.IDRe.MatchString(second),
				first == "skill" && store.IDRe.MatchString(second),
				first == "session" && sessions.ValidID(second),
				first == "desktop" && second == "link":
				serveShell(w)
			default:
				uiStatic.ServeHTTP(w, r)
			}
		})
		detailPage := func(w http.ResponseWriter, r *http.Request) {
			if !store.IDRe.MatchString(r.PathValue("label")) || !store.IDRe.MatchString(r.PathValue("id")) {
				http.NotFound(w, r)
				return
			}
			serveShell(w)
		}
		consoleUI.HandleFunc("/ui/{label}/workflow/{id}", detailPage)
		consoleUI.HandleFunc("/ui/{label}/dashboard/{id}", detailPage)
		consoleUI.HandleFunc("/ui/{page}", func(w http.ResponseWriter, r *http.Request) {
			if uiPages[r.PathValue("page")] {
				serveShell(w)
				return
			}
			uiStatic.ServeHTTP(w, r)
		})
	}

	http.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	trusted := parseCIDRs(cfg.TrustedProxyCIDRs)
	setTrustedProxies(trusted)
	setProxySecret(cfg.TrustedProxySecret)
	switch {
	case len(trusted) == 0:
		log.Printf("WARNING: TRUSTED_PROXY_CIDRS is not set, so no console request carries an identity and the console API answers 401. " +
			"Set it to the address range your auth proxy connects from.")
		if strings.TrimSpace(cfg.UIAllowedCIDRs) != "" && cfg.TrustedProxySecret == "" {
			log.Printf("WARNING: TRUSTED_PROXY_CIDRS is not set, so the UI_ALLOWED_CIDRS gate reads the first " +
				"X-Forwarded-For entry, which a client can set. Set TRUSTED_PROXY_CIDRS to your load balancer's " +
				"address range to take the real client from the rightmost untrusted hop instead.")
		}
	case cfg.TrustedProxySecret == "":
		log.Printf("Identity headers trusted only from %s", cfg.TrustedProxyCIDRs)
		log.Printf("WARNING: TRUSTED_PROXY_SECRET is not set, so any peer in %s can claim any identity and any client address. "+
			"Set it, and have the auth proxy send it in %s.", cfg.TrustedProxyCIDRs, proxySecretHeader)
	default:
		log.Printf("Identity headers trusted only from %s, with the proxy secret in %s", cfg.TrustedProxyCIDRs, proxySecretHeader)
	}

	uiCIDRs := parseCIDRs(cfg.UIAllowedCIDRs)
	if len(uiCIDRs) > 0 {
		log.Printf("UI IP whitelist enabled: %s", cfg.UIAllowedCIDRs)
	}
	consoleUI.Handle("/ui/", uiStatic)
	console := httpx.Compress(consoleUI)
	http.Handle("/ui/", console)
	http.Handle("/favicon.svg", console)
	consoleUI.HandleFunc("/favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		b, err := uiFS.ReadFile("ui/favicon.svg")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(b)
	})
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/ui/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})

	apiMux := apidoc.NewMux()
	rt.registerAPI(apiMux)
	rt.registerDesktopAPI(apiMux, consoleUI)
	apiMux.HandleFunc("GET /api/openapi.json", serveOpenAPI(apiMux, cfg.ProjectsEnabled))

	// Reads only the documents keyed to the identities this request authenticated as, so it takes no role.
	apiMux.HandleFunc("GET /api/me/context", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p, ok := rt.principalOf(r)
		if !ok {
			httpx.WriteJSON(w, http.StatusOK, map[string]bool{"anonymous": true})
			return
		}
		profile, err := userContextStore.Profile(r.Context(), []string{p.Email, p.ID})
		if err != nil {
			log.Printf("[user-context] profile for %s failed: %v", redactEmail(p.Email), err)
			http.Error(w, "failed to read your stored context", http.StatusBadGateway)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, profile)
	})

	apiMux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		headerTitle := os.Getenv("UI_HEADER")
		if headerTitle == "" {
			headerTitle = "arbetern"
		}
		httpx.WriteJSON(w, http.StatusOK, settingsAnswer{Header: headerTitle, Projects: cfg.ProjectsEnabled, Version: buildVersion(), Desktop: rt.desktopSettings()})
	})

	apiMux.HandleFunc("/api/integrations", func(w http.ResponseWriter, r *http.Request) {
		integrationsMu.RLock()
		data := integrationsCache
		integrationsMu.RUnlock()
		httpx.WriteJSON(w, http.StatusOK, describeIntegrations(withModels(data, rt.models.Lineup())))
	})

	changelog := ttlcache.New(activityMaxAge, func(ctx context.Context) ([]github.CommitSummary, error) {
		commits, err := ghClient.ListCommits(ctx, changelogOwner, changelogRepo, "", "", "", time.Time{}, time.Time{}, 20)
		if err != nil {
			return nil, err
		}
		for i := range commits {
			if len(commits[i].SHA) > 7 {
				commits[i].SHA = commits[i].SHA[:7]
			}
		}
		return commits, nil
	}, ttlcache.RefreshAfter(changelogRefresh))
	apiMux.HandleFunc("/api/changes", func(w http.ResponseWriter, r *http.Request) {
		if ghClient == nil {
			http.Error(w, "GitHub integration not configured", http.StatusServiceUnavailable)
			return
		}
		commits, err := changelog.Get(r.Context())
		if err != nil {
			log.Printf("[api] changelog: %v", err)
			http.Error(w, "failed to fetch commits", http.StatusInternalServerError)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, commits)
	})

	// Open pull requests arbetern authored, found by the body marker.
	originNames := map[github.OriginKind]func(pr github.AutomatedPR) (string, bool){
		github.OriginUser: func(pr github.AutomatedPR) (string, bool) {
			if pr.Origin.Name != "" {
				return "", false
			}
			name := enricher.displayName(pr.Origin.ID)
			return name, name != ""
		},
		github.OriginWorkflow: func(pr github.AutomatedPR) (string, bool) { return wfRegistry.Name(pr.Label, pr.Origin.ID) },
		github.OriginDashboard: func(pr github.AutomatedPR) (string, bool) {
			d, ok := dashRegistry.Get(pr.Label, pr.Origin.ID)
			if !ok {
				return "", false
			}
			return d.Name, true
		},
		github.OriginProject: func(pr github.AutomatedPR) (string, bool) {
			if projRegistry == nil {
				return "", false
			}
			return projRegistry.Name(pr.Origin.ID)
		},
	}
	originName := func(pr github.AutomatedPR) string {
		if current := originNames[pr.Origin.Kind]; current != nil && pr.Origin.ID != "" {
			if name, ok := current(pr); ok {
				return name
			}
		}
		return pr.Origin.Name
	}
	pullLedger.SetNameResolver(originName)
	pulls := ttlcache.New(activityMaxAge, func(ctx context.Context) ([]github.AutomatedPR, error) {
		prs, err := ghClient.ListOpenAutomatedPullRequests(ctx)
		if err != nil {
			return nil, err
		}
		for i := range prs {
			if o := prs[i].Origin; o != nil {
				o.Name = originName(prs[i])
			}
		}
		return prs, nil
	}, ttlcache.RefreshAfter(pullsRefresh))
	apiMux.HandleFunc("/api/pulls", func(w http.ResponseWriter, r *http.Request) {
		if ghClient == nil {
			http.Error(w, "GitHub integration not configured", http.StatusServiceUnavailable)
			return
		}
		prs, err := pulls.Get(r.Context())
		if err != nil {
			log.Printf("[api] pull requests: %v", err)
			http.Error(w, "failed to fetch pull requests", http.StatusInternalServerError)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, prs)
	})

	// Unresolved Jira issues assigned to or reported by the integration's own account.
	tickets := ttlcache.New(activityMaxAge, func(context.Context) ([]atlassian.OwnIssue, error) {
		return jiraClient.OwnIssues(200)
	}, ttlcache.RefreshAfter(ticketsRefresh))
	jiraReady := func() bool { return jiraClient != nil && jiraClient.Ready() }
	apiMux.HandleFunc("/api/tickets", func(w http.ResponseWriter, r *http.Request) {
		if !jiraReady() {
			http.Error(w, "Jira integration not configured", http.StatusServiceUnavailable)
			return
		}
		issues, err := tickets.Get(r.Context())
		if err != nil {
			http.Error(w, "failed to fetch tickets", http.StatusInternalServerError)
			return
		}
		if issues == nil {
			issues = []atlassian.OwnIssue{}
		}
		httpx.WriteJSON(w, http.StatusOK, issues)
	})
	if jiraReady() {
		warm("tickets", func(ctx context.Context) error { _, err := tickets.Get(ctx); return err })
	}

	backendUI.mount(apiMux)

	if ghClient != nil {
		warm("changelog", func(ctx context.Context) error { _, err := changelog.Get(ctx); return err })
		warm("pull requests", func(ctx context.Context) error { _, err := pulls.Get(ctx); return err })
	}
	warm("slack groups", func(ctx context.Context) error { _, err := rt.directory.Groups(ctx); return err })
	safego.Go("warm: usage summary", func() { _ = billingStore.Summarize(30) })
	safego.Go("warm: performance summary", func() { _ = perfStore.Summarize(30) })

	shared := map[string]func(context.Context) error{
		"workflows": wfRegistry.CatchUp, "dashboards": dashRegistry.CatchUp, "skills": skillRegistry.CatchUp, "mcp": mcpRegistry.CatchUp,
		"access": rt.access.CatchUp, "me": rt.access.Refresh,
	}
	if projRegistry != nil {
		shared["projects"] = projRegistry.CatchUp
	}
	http.Handle("/api/", httpx.Compress(rt.consoleGate(httpx.Conditional(catchUp(apiMux, shared)))))

	dashRegistry.RegisterRoutes(apiMux, rt.startGate(access.RoleDashboardAdmin, func(label, id string) (string, bool) {
		d, ok := dashRegistry.Get(label, id)
		if !ok {
			return "", false
		}
		return d.ServiceName(), true
	}), rt.callerMayView)
	wfRegistry.RegisterRoutes(apiMux, rt.startGate(access.RoleWorkflowAdmin, func(label, id string) (string, bool) {
		w, ok := wfRegistry.Get(label, id)
		if !ok {
			return "", false
		}
		return w.ServiceName(), true
	}), rt.actor)
	billingStore.RegisterRoutes(apiMux)
	perfStore.RegisterRoutes(apiMux)
	pullLedger.RegisterRoutes(apiMux)
	skillRegistry.RegisterRoutes(apiMux, rt.actor)
	mcpRegistry.RegisterRoutes(apiMux, rt.actor)
	if projRegistry != nil {
		projRegistry.RegisterRoutes(apiMux, rt.requireRole(access.RoleProjectAdmin), rt.actor)
	} else {
		projects.RegisterDisabledRoutes(apiMux)
	}

	var syncers []*gitopssync.Syncer
	addGitOps := func(kindPlural, role string, settings config.GitOps, build func(gitopssync.Config) (*gitopssync.Syncer, error)) {
		s := newGitOpsSyncer(backend, ghClient, kindPlural, settings, build)
		if s != nil {
			syncers = append(syncers, s)
		}
		registerGitOpsRoutes(apiMux, kindPlural, rt.requireRole(role), sharedGitOpsStatus(backend, kindPlural, func() any {
			if s == nil {
				return nil
			}
			return s.Status()
		}), func(ctx context.Context) error {
			if s == nil {
				return errGitOpsDisabled
			}
			return s.SyncNow(ctx)
		})
	}
	addGitOps("workflows", access.RoleWorkflowAdmin, cfg.WorkflowsGitOps, func(c gitopssync.Config) (*gitopssync.Syncer, error) {
		return wfgitops.New(c, ghClient, wfRegistry)
	})
	addGitOps("dashboards", access.RoleDashboardAdmin, cfg.DashboardsGitOps, func(c gitopssync.Config) (*gitopssync.Syncer, error) {
		return dashgitops.New(c, ghClient, dashRegistry)
	})
	if projRegistry != nil {
		addGitOps("projects", access.RoleProjectAdmin, cfg.ProjectsGitOps, func(c gitopssync.Config) (*gitopssync.Syncer, error) {
			return projgitops.New(c, ghClient, projRegistry)
		})
	} else if cfg.ProjectsGitOps.Repo != "" {
		log.Printf("warn: PROJECTS_GITOPS_REPO is set but PROJECTS_ENABLED is not — gitops sync disabled")
	}
	addGitOps("skills", access.RoleSkillAdmin, cfg.SkillsGitOps, func(c gitopssync.Config) (*gitopssync.Syncer, error) {
		return skillgitops.New(c, ghClient, skillRegistry)
	})

	// Exact paths, so they win over the crud prefix handlers.
	for _, kind := range []string{catalog.KindWorkflow, catalog.KindDashboard} {
		apiMux.HandleFunc("/api/"+kind+"s/_search", func(w http.ResponseWriter, r *http.Request) {
			q := strings.TrimSpace(r.URL.Query().Get("q"))
			if q == "" {
				http.Error(w, "q is required", http.StatusBadRequest)
				return
			}
			hits, err := catalogIndex.Search(r.Context(), kind, crud.LabelParam(r.URL.Query()), q, catalog.MaxResults)
			switch {
			case errors.Is(err, catalog.ErrDisabled):
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			case err != nil:
				log.Printf("[catalog] %s search failed: %v", kind, err)
				http.Error(w, "search failed", http.StatusInternalServerError)
				return
			}
			if kind == catalog.KindDashboard {
				hits = slices.DeleteFunc(hits, func(h catalog.Hit) bool {
					d, ok := dashRegistry.Get(h.Label, h.ID)
					return ok && !rt.callerMayView(r, dashRegistry.ViewersOf(d))
				})
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"query": q, "kind": kind, "hits": hits})
		})
	}
	checkAPICatalog(apiMux)

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	rt.start(runCtx)
	safego.Go("slack: listener", rt.listener.Start)
	log.Printf("Listening for mentions, thread replies and direct messages over Socket Mode")

	tasks.Start(runCtx)
	log.Printf("Deferred work: %squeue/ (topics %v)", backend, tasks.Topics())
	log.Printf("In-flight journal: %s%s (kinds %v)", backend, journal.Prefix, inflight.Kinds())

	// Every replica keeps its caches in step with the bucket so console reads and tool calls see what other replicas wrote.
	refreshers := []func(context.Context, time.Duration){
		wfRegistry.StartRefresh, dashRegistry.StartRefresh,
		skillRegistry.StartRefresh, mcpRegistry.StartRefresh,
		billingStore.StartRefresh, perfStore.StartRefresh, pullLedger.StartRefresh,
	}
	if projRegistry != nil {
		refreshers = append(refreshers, projRegistry.StartRefresh)
	}
	for _, start := range refreshers {
		start(context.Background(), stateRefreshInterval)
	}

	// One replica at a time runs schedules, syncs, reconciles and sweeps; every replica serves Slack, sessions and the console.
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan struct{})
	safego.Go("scheduling lease", func() {
		defer close(leaderDone)
		lease := store.NewLease(backend, "locks/scheduler", store.InstanceID(), schedulerLeaseTTL)
		store.RunElection(leaderCtx, lease, func(held context.Context) {
			log.Printf("[lease] %s is scheduling", store.InstanceID())
			wfRegistry.StartAllEnabled(held)
			dashRegistry.StartAll(held)
			if projRegistry != nil {
				projRegistry.StartAll(held)
			}
			for _, s := range syncers {
				s.Start(held)
			}
			inflight.StartRecovery(held, recoverySweepInterval)
			userContextStore.StartGC(held, time.Hour)
			rt.ctrl.StartReaper(held, sessionReapInterval)
			catalogIndex.StartSync(held, catalogSyncInterval)
			pullLedger.StartSync(held)
			<-held.Done()
			wfRegistry.StopAll()
			dashRegistry.StopAll()
			if projRegistry != nil {
				projRegistry.StopAll()
			}
			log.Printf("[lease] %s stopped scheduling", store.InstanceID())
		})
	})

	log.Printf("arbetern server starting on :%s", cfg.Port)

	// A new endpoint is locked down by UI_ALLOWED_CIDRS unless it is exempted here.
	gatedHandler := globalIPGate(uiCIDRs, []string{"/healthz"}, http.DefaultServeMux)
	if len(uiCIDRs) > 0 {
		log.Printf("Global IP gate enabled — only /healthz bypasses the allow-list")
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           gatedHandler,
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 30 * time.Second,
		WriteTimeout:      6 * time.Minute,
		IdleTimeout:       120 * time.Second,
	}

	// The session gateway trusts session tokens only: its own listener, never DefaultServeMux or the IP gate.
	// It has no write timeout because model answers stream for minutes; each route bounds itself.
	sessionsAddr := ":" + cfg.Runtime.SessionsGatewayPort
	if cfg.Runtime.SessionsRunner == config.RunnerLocal {
		sessionsAddr = "127.0.0.1" + sessionsAddr
	}
	servers := map[string]*http.Server{
		"session gateway": {
			Addr:              sessionsAddr,
			Handler:           rt.gateway,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       2 * time.Minute,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    16 << 10,
		},
	}

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server failed: %v", err)
		}
	}()
	for name, s := range servers {
		safego.Go(name, func() {
			log.Printf("%s listening on %s", name, s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("%s failed: %v", name, err)
			}
		})
	}

	sig := <-shutdown
	log.Printf("received %s — shutting down gracefully (30s deadline)...", sig)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rt.drain()
	var stopping sync.WaitGroup
	for name, s := range servers {
		stopping.Go(func() {
			if err := s.Shutdown(ctx); err != nil {
				log.Printf("%s shutdown: %v", name, err)
			}
		})
	}
	// Not fatal: the lease, the running tasks and the unwritten records below still have to be seen to.
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("console server shutdown: %v", err)
	}
	stopping.Wait()
	// Hand the scheduling lease over right away rather than letting it expire.
	cancelLeader()
	cancelRun()
	select {
	case <-leaderDone:
	case <-time.After(10 * time.Second):
	}
	// Whatever does not land in time is recorded in the journal and picked up after the restart.
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), 20*time.Second)
	tasks.Drain(drainCtx)
	cancelDrain()
	stopCtx, cancelStop := context.WithTimeout(context.Background(), 15*time.Second)
	rt.stop(stopCtx)
	cancelStop()
	// Both final flushes start as soon as their stop channel closes, so they share one deadline.
	close(billingStop)
	close(perfStop)
	flushed := time.After(30 * time.Second)
	for _, done := range []<-chan struct{}{billingDone, perfDone} {
		select {
		case <-done:
		case <-flushed:
		}
	}
	log.Println("server stopped")
}
