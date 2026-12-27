package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/gateway"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/inbox"
	"github.com/justmike1/arbetern/instructions"
	"github.com/justmike1/arbetern/integrations/databricks"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/sensitive"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/live"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/planner"
	"github.com/justmike1/arbetern/preferences"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/sessions/kuberun"
	"github.com/justmike1/arbetern/sessions/supervisor"
	"github.com/justmike1/arbetern/skills"
)

const (
	plannerBackend      = "planner"
	sessionsUserAgent   = "arbetern/sessions"
	gatewayInstructions = "These are the integration tools of this deployment. Each call is checked against what the person asking may do; a refusal says why."
	policyRefresh       = 30 * time.Second
	auditFlush          = 10 * time.Second
	// The Slack directory serves group members up to two minutes old, so together a removal arrives within five.
	membershipTTL = 3 * time.Minute

	personTTL       = 5 * time.Minute
	maxCachedPeople = 1024
)

// slackText escapes what Slack reads as markup in text that is not ours.
var slackText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

type runtime struct {
	access    *access.Engine
	audit     *access.Audit
	auditDone <-chan struct{}
	directory *slack.Directory
	people    *ttlcache.Keyed[string, access.Identity]
	planner   *planner.Client
	compiler  *harness.Compiler
	models    *llm.Roster
	catalog   sessionCatalog
	ctrl      *sessions.Controller
	gateway   http.Handler
	entry     *entry.Entry
	listener  *slack.Listener
	local     *supervisor.LocalRunner

	sessionLists *dayCache[[]sessions.Summary]
	auditDays    *dayCache[[]access.Entry]

	// rooms serve the live streams of sessions, inbox holds each person's notices, joins dedupes the join audit.
	rooms *live.Rooms
	inbox *inbox.Store
	joins joinLog

	preferences *preferences.Store

	// shareDM tells a person in Slack that a session was shared with them; nil when that is off.
	shareDM func(slackID string, s *sessions.Session, by access.Principal)
	desktop struct {
		minVersion              string
		refreshIdle, refreshMax time.Duration
		attempts                attemptLimiter
	}
	// browser and downloads report whether code sessions have a browser and downloads, which the access policy then governs.
	browser   bool
	downloads bool
}

type runtimeDeps struct {
	cfg     *config.Config
	backend *store.Backend
	slack   *slack.Client
	github  *github.Client
	tools   *commands.Router
	skills  *skills.Registry
	memory  entry.Memory
	usage   func(billing.Event)
	turns   func(metrics.Turn)
	calls   func(metrics.Call)
	// sensitive marks the integrations whose results sessions keep in memory only.
	sensitive sensitive.Classifier
	// databricks is the Databricks service principal's sign-in; nil when none is configured.
	databricks *databricks.Auth
}

func modelProvider(c *config.Config, auth *databricks.Auth) (llm.Provider, error) {
	if c.Runtime.ModelProvider != llm.ProviderDatabricks {
		return llm.NewAnthropic(c.AnthropicAPIKey, c.Runtime.AnthropicBaseURL)
	}
	if auth == nil {
		return nil, errors.New("the Databricks service principal is not configured")
	}
	return llm.NewDatabricks(databricks.NormalizeHost(c.DatabricksHost), c.Runtime.DatabricksModelPrefix, auth.Token)
}

func newRunner(cfg *config.Config) (sessions.Runner, *supervisor.LocalRunner, error) {
	r := cfg.Runtime
	if r.SessionsRunner == config.RunnerLocal {
		engine := r.SessionsOpencodeBin
		if engine == "" {
			engine = "opencode"
		}
		local := supervisor.NewLocalRunner(supervisor.LocalConfig{Gateway: "http://127.0.0.1:" + r.SessionsGatewayPort, Engine: []string{engine}, Root: r.SessionsLocalRoot})
		return local, local, nil
	}
	kc, err := kube.InCluster(kube.ServiceAccountDir, sessionsUserAgent)
	if err != nil {
		return nil, nil, fmt.Errorf("session Jobs need arbetern's service account token: %w", err)
	}
	templates := map[sessions.Size]string{sessions.SizeLight: r.SessionsTemplateLight}
	if r.SessionsTemplateCode != "" {
		templates[sessions.SizeCode] = r.SessionsTemplateCode
	}
	runner, err := kuberun.New(kuberun.Config{Kube: kc, Namespace: r.SessionsNamespace, Templates: templates, GatewayURL: r.SessionsGatewayURL})
	return runner, nil, err
}

func newRuntime(ctx context.Context, d runtimeDeps) (*runtime, error) {
	cfg := d.cfg.Runtime
	botID, teamID, err := d.slack.Identify()
	if err != nil {
		return nil, fmt.Errorf("slack identity: %w", err)
	}
	rt := &runtime{directory: slack.NewDirectory(d.slack, teamID), audit: access.NewAudit(d.backend)}
	rt.people = ttlcache.NewKeyed(personTTL, maxCachedPeople, rt.directory.User)
	rt.desktop.minVersion, rt.desktop.refreshIdle, rt.desktop.refreshMax = cfg.DesktopMinVersion, cfg.DesktopRefreshIdle, cfg.DesktopRefreshMax
	devices := access.DeviceOptions{Enabled: cfg.DesktopEnabled, RefreshIdle: cfg.DesktopRefreshIdle, RefreshMax: cfg.DesktopRefreshMax}
	if rt.access, err = access.New(ctx, d.backend, rt.directory, access.Options{BootstrapAdmins: cfg.AccessAdmins, MembershipTTL: membershipTTL, Audit: rt.audit, Devices: devices}); err != nil {
		return nil, fmt.Errorf("access policy: %w", err)
	}
	if len(cfg.AccessAdmins) == 0 {
		log.Printf("WARNING: ACCESS_ADMINS is empty, so nobody can edit the access policy from the console")
	}

	box := d.tools.Toolbox()
	rt.catalog = sessionCatalog{box: box, skills: d.skills}
	rt.planner = planner.New(planner.Config{
		URL: cfg.PlannerURL, Model: cfg.PlannerModel, Slots: cfg.PlannerSlots,
		RouteTimeout: cfg.PlannerRouteTimeout, PlanTimeout: cfg.PlannerPlanTimeout,
		Rules: cfg.PlannerRules, Observe: plannerCalls(d.calls),
	})
	provider, err := modelProvider(d.cfg, d.databricks)
	if err != nil {
		return nil, fmt.Errorf("model provider: %w", err)
	}
	if err := cfg.Models.Served(provider); err != nil {
		return nil, fmt.Errorf("MODELS: %w", err)
	}
	// Past the deadline the releases still being checked are taken unchecked, so a slow provider delays a start by this much at most.
	openCtx, cancelOpen := context.WithTimeout(ctx, modelsOpenTimeout)
	rt.models, err = llm.OpenRoster(openCtx, provider, cfg.Models, modelLimits(provider))
	cancelOpen()
	if err != nil {
		return nil, fmt.Errorf("MODELS: %w (an entry that names its version starts without the provider's list)", err)
	}
	log.Printf("Sessions call %d models through %s (%s)", len(rt.models.Lineup()), provider.Name(), provider.URL(llm.APIMessages).Host)
	rt.compiler = harness.NewCompiler(rt.planner, rt.models, modelCost(provider))
	rt.compiler.NarrowTools(cfg.PlannerNarrowTools)
	if rt.planner.Enabled() {
		safego.Go("planner: warm", func() { rt.warmPlanner(ctx) })
	} else {
		log.Printf("Planner: PLANNER_URL is not set, so every request runs on the default model, on a pod for any kind of work, with the default harness")
	}

	runner, local, err := newRunner(d.cfg)
	if err != nil {
		return nil, err
	}
	rt.local = local
	rt.ctrl = sessions.NewController(d.backend, runner, sessions.Config{
		IdleTimeout: cfg.SessionsIdleTimeout, MaxLifetime: cfg.SessionsMaxLifetime,
		StartDeadline: cfg.SessionsStartDeadline, StartGrace: cfg.SessionsStartGrace,
		MaxOpen: cfg.SessionsMaxOpen, MaxPerPerson: cfg.SessionsMaxPerPerson, MaxSteps: cfg.SessionsMaxSteps,
		MaxTokens: cfg.SessionsMaxTokens, MaxContext: cfg.SessionsMaxContext,
	})
	web, err := sessionBrowser(d.cfg, d.sensitive)
	if err != nil {
		return nil, fmt.Errorf("browser: %w", err)
	}
	if rt.browser = web != nil; rt.browser {
		log.Printf("Code sessions drive a browser through the gateway to %d hosts (signed in: %t)", len(web.Hosts.Names()), web.Login != nil)
	}
	fetch, err := sessionDownloads(ctx, d.cfg, d.sensitive)
	if err != nil {
		return nil, fmt.Errorf("downloads: %w", err)
	}
	if rt.downloads = fetch != nil; rt.downloads {
		log.Printf("Code sessions download through the gateway from %d hosts (%d with a credential of arbetern's)", len(fetch.Hosts.Names()), len(fetch.Credentials))
	}
	opts := gateway.Options{
		Controller: rt.ctrl, Toolbox: sessionTools{box: box, ctrl: rt.ctrl, sensitive: d.sensitive}, Access: rt.access, Audit: rt.audit, Usage: d.usage, Turns: d.turns, Calls: d.calls,
		Provider: provider, Instructions: gatewayInstructions, Browser: web,
		Downloads: fetch, ContainersNote: instructions.Containers(),
	}
	if d.github != nil {
		opts.GitToken, opts.GitAuthor = d.github.Token, d.github.CommitAuthor
	}
	rt.gateway = gateway.New(opts)

	rt.entry = entry.New(entry.Options{
		BotUserID: botID, Slack: d.slack, Sessions: rt.ctrl, Access: rt.access, Compiler: rt.compiler, Catalog: rt.catalog,
		Memory: d.memory, Person: rt.person, CompileWait: min(cfg.PlannerPlanTimeout+15*time.Second, cfg.SessionsStartDeadline),
	})
	rt.inbox = inbox.New(d.backend)
	rt.preferences = preferences.New(d.backend)
	rt.rooms = live.NewRooms(rt.ctrl, d.backend, live.Config{})
	rt.watchConsole()
	if appURL := strings.TrimRight(d.cfg.AppURL, "/"); cfg.SessionsShareDM && appURL != "" {
		rt.shareDM = func(slackID string, s *sessions.Session, by access.Principal) {
			safego.Go("share: tell in Slack", func() {
				text := fmt.Sprintf("%s shared a session with you: *%s*\n<%s/ui/session/%s|Open it in the console>",
					slackText.Replace(cmp.Or(by.Name, by.Email, "Someone")), slackText.Replace(cmp.Or(s.Title, "untitled")), appURL, s.ID)
				if _, err := d.slack.PostMessage(slackID, text); err != nil {
					log.Printf("[api] telling %s about a shared session: %v", slackID, err)
				}
			})
		}
	}
	rt.listener = slack.NewListener(d.cfg.SlackAppToken, d.cfg.SlackBotToken, cfg.SlackAPIURL, slack.Handlers{
		OnMessage: func(ctx context.Context, m slack.Inbound) error {
			return rt.entry.HandleMessage(ctx, entry.Message{
				Channel: m.Channel, ChannelType: m.ChannelType, User: m.User, Text: m.Text, TS: m.TS, ThreadTS: m.ThreadTS,
				BotID: m.BotID, SubType: m.SubType, Mention: m.Mention, DeletedTS: m.DeletedTS,
			})
		},
		OnClick: func(ctx context.Context, c slack.Click) {
			rt.entry.HandleAction(ctx, entry.Action{ID: c.ActionID, Value: c.Value, User: c.User, Channel: c.Channel, MessageTS: c.MessageTS})
		},
	})
	return rt, nil
}

const (
	// A planner that restarted has lost the route's instructions from its cache.
	plannerWarmEvery   = 5 * time.Minute
	modelsOpenTimeout  = 45 * time.Second
	modelsRefreshEvery = time.Hour
)

func (rt *runtime) warmPlanner(ctx context.Context) {
	if err := rt.planner.Warm(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("Planner: warm-up: %v", err)
	}
}

// modelCost prices a session's usual mix of tokens: five read for each one written.
func modelCost(p llm.Provider) func(model string) (float64, bool) {
	return func(model string) (float64, bool) {
		return billing.Cost(p.PriceName(model), 1_000_000, 0, 0, 200_000)
	}
}

// modelLimits reads a model's token limits from the price table, for a provider whose own list gives none.
func modelLimits(p llm.Provider) func(model string) (context, output int) {
	return func(model string) (int, int) {
		l, _ := billing.LimitsFor(p.PriceName(model))
		return l.Context, l.Output
	}
}

func plannerCalls(record func(metrics.Call)) planner.Observer {
	if record == nil {
		return nil
	}
	return func(t planner.Trace, err error) {
		busy := errors.Is(err, planner.ErrBusy)
		record(metrics.Call{
			Model: cmp.Or(t.Model, plannerBackend) + " · " + t.Task, Backend: plannerBackend,
			LatencyMS: t.Took.Milliseconds(), Attempts: 1, RateLimited: busy, Failed: err != nil && !busy,
			Outcome: harness.OutcomeOf(err), Unsent: !t.Sent,
			Read: max(t.PromptTokens-t.CachedTokens, 0), Cached: t.CachedTokens, Wrote: t.OutputTokens,
		})
	}
}

func (rt *runtime) person(ctx context.Context, slackID string) harness.Person {
	who, err := rt.people.Get(ctx, slackID)
	if err != nil {
		return harness.Person{}
	}
	return harness.Person{ID: who.ID, Name: who.Name, Email: who.Email, Title: who.Title, Timezone: who.Timezone}
}

func (rt *runtime) start(ctx context.Context) {
	rt.access.StartRefresh(ctx, policyRefresh)
	rt.auditDone = rt.audit.Start(ctx, auditFlush)
	if rt.planner.Enabled() {
		safego.Tick(ctx, "planner: warm", plannerWarmEvery, func() { rt.warmPlanner(ctx) })
	}
	safego.Tick(ctx, "models: refresh", modelsRefreshEvery, func() {
		if err := rt.models.Refresh(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Models: keeping the releases in use: %v", err)
		}
	})
}

// drain ends what would hold a shutdown open: local sessions stop while the gateway can still record it, and waiting polls answer at once.
func (rt *runtime) drain() {
	if rt.local != nil {
		rt.local.Close()
	}
	rt.ctrl.Drain()
	rt.rooms.Close()
}

func (rt *runtime) stop(ctx context.Context) {
	if rt.auditDone != nil {
		select {
		case <-rt.auditDone:
		case <-ctx.Done():
		}
	}
	if err := rt.audit.Close(ctx); err != nil {
		log.Printf("[access] final audit flush: %v", err)
	}
}
