// Package orchestrator puts together what sessions run on: the access policy, the planner, the models, the session
// controller, the gateway and the Slack entry. It also runs the unattended sessions of workflows, dashboards and projects.
package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/deployment"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/gateway"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/instructions"
	"github.com/justmike1/arbetern/integrations/databricks"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/sensitive"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/mcpgateway"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/planner"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/sessions/kuberun"
	"github.com/justmike1/arbetern/sessions/supervisor"
	"github.com/justmike1/arbetern/skills"
	"github.com/justmike1/arbetern/subscriptions"
)

const (
	plannerBackend      = "planner"
	sessionsUserAgent   = "arbetern/sessions"
	gatewayInstructions = "These are the integration tools of this deployment. Each call is checked against what the person asking may do; a refusal says why."
	policyRefresh       = 30 * time.Second
	// The Slack directory serves group members up to two minutes old, so together a removal arrives within five.
	membershipTTL = 3 * time.Minute

	personTTL       = 5 * time.Minute
	maxCachedPeople = 1024

	// A change to what is written about the organization reaches new sessions within this long.
	organizationAboutTTL  = time.Minute
	organizationAboutWait = 5 * time.Second
)

// AuditFlush is how often each replica writes its part of the audit log.
const AuditFlush = 10 * time.Second

// Runtime is what requests and unattended work run on.
type Runtime struct {
	Access    *access.Engine
	Audit     *access.Audit
	Directory *slack.Directory
	Planner   *planner.Client
	Models    *llm.Roster
	Sessions  *sessions.Controller
	Entry     *entry.Entry
	Listener  *slack.Listener
	// Gateway is the API session pods call.
	Gateway http.Handler
	// Subscriptions are the plans people connected; nil where the deployment offers none.
	Subscriptions *subscriptions.Registry
	// MCPGateway answers people's own MCP clients; nil where the deployment has none.
	MCPGateway *mcpgateway.Gateway
	// Browser and Downloads report whether code sessions have a browser and downloads, which the access policy then governs.
	Browser   bool
	Downloads bool

	auditDone  <-chan struct{}
	people     *ttlcache.Keyed[string, access.Identity]
	about      *ttlcache.Cache[string]
	deployment string
	compiler   *harness.Compiler
	catalog    sessionCatalog
	history    *history
	local      *supervisor.LocalRunner
}

// Deps is what a Runtime is made of.
type Deps struct {
	Config *config.Config
	State  *store.Backend
	Slack  *slack.Client
	GitHub *github.Client
	Tools  *commands.Router
	Skills *skills.Registry
	Memory *commands.UserContextStore
	Usage  func(billing.Event)
	Turns  func(metrics.Turn)
	Calls  func(metrics.Call)
	// Sensitive marks the integrations whose results sessions keep in memory only.
	Sensitive sensitive.Classifier
	// Databricks is the Databricks service principal's sign-in; nil when none is configured.
	Databricks *databricks.Auth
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

// New puts the runtime together; nothing runs until Start.
func New(ctx context.Context, d Deps) (*Runtime, error) {
	cfg := d.Config.Runtime
	botID, teamID, err := d.Slack.Identify()
	if err != nil {
		return nil, fmt.Errorf("slack identity: %w", err)
	}
	rt := &Runtime{Directory: slack.NewDirectory(d.Slack, teamID), Audit: access.NewAudit(d.State)}
	rt.people = ttlcache.NewKeyed(personTTL, maxCachedPeople, rt.Directory.User)
	devices := access.DeviceOptions{Enabled: cfg.DesktopEnabled, RefreshIdle: cfg.DesktopRefreshIdle, RefreshMax: cfg.DesktopRefreshMax}
	if rt.Access, err = access.New(ctx, d.State, rt.Directory, access.Options{BootstrapAdmins: cfg.AccessAdmins, MembershipTTL: membershipTTL, Audit: rt.Audit, Devices: devices}); err != nil {
		return nil, fmt.Errorf("access policy: %w", err)
	}
	if len(cfg.AccessAdmins) == 0 {
		logger.Warn("ACCESS_ADMINS is empty, so nobody can edit the access policy from the console")
	}

	box := d.Tools.Toolbox()
	rt.catalog = sessionCatalog{box: box, skills: d.Skills}
	rt.about = ttlcache.New(organizationAboutTTL, func(ctx context.Context) (string, error) {
		about, found, err := d.Memory.OrganizationAbout(ctx)
		if err != nil || !found {
			return "", err
		}
		return about.Text, nil
	})
	rt.Planner = planner.New(planner.Config{
		URL: cfg.PlannerURL, Model: cfg.PlannerModel, Slots: cfg.PlannerSlots,
		RouteTimeout: cfg.PlannerRouteTimeout, PlanTimeout: cfg.PlannerPlanTimeout,
		Rules: cfg.PlannerRules, Observe: plannerCalls(d.Calls),
	})
	provider, err := modelProvider(d.Config, d.Databricks)
	if err != nil {
		return nil, fmt.Errorf("model provider: %w", err)
	}
	if err := cfg.Models.Served(provider); err != nil {
		return nil, fmt.Errorf("MODELS: %w", err)
	}
	// Past the deadline the releases still being checked are taken unchecked, so a slow provider delays a start by this much at most.
	openCtx, cancelOpen := context.WithTimeout(ctx, modelsOpenTimeout)
	rt.Models, err = llm.OpenRoster(openCtx, provider, cfg.Models, modelLimits(provider))
	cancelOpen()
	if err != nil {
		return nil, fmt.Errorf("MODELS: %w (an entry that names its version starts without the provider's list)", err)
	}
	logger.Info("models ready", logs.CountAttr(len(rt.Models.Lineup())), logs.ProviderAttr(provider.Name()), logs.TargetAttr(provider.URL(llm.APIMessages).Host))
	rt.deployment = describeDeployment(d.Config, rt.Models.Lineup(), box.Catalog())
	rt.compiler = harness.NewCompiler(rt.Planner, rt.Models, modelCost(provider))
	rt.compiler.LimitTools(cfg.SessionsMaxToolTokens)
	rt.compiler.LimitConversations(cfg.SessionsMaxContext, longPrompt(provider))
	if !rt.Planner.Enabled() {
		logger.Info("PLANNER_URL is not set, so every request runs on the default model, on a pod for any kind of work, with the default harness")
	}

	runner, local, err := newRunner(d.Config)
	if err != nil {
		return nil, err
	}
	rt.local = local
	rt.Sessions = sessions.NewController(d.State, runner, sessions.Config{
		IdleTimeout: cfg.SessionsIdleTimeout, MaxLifetime: cfg.SessionsMaxLifetime,
		StartDeadline: cfg.SessionsStartDeadline, StartGrace: cfg.SessionsStartGrace,
		MaxOpen: cfg.SessionsMaxOpen, MaxPerPerson: cfg.SessionsMaxPerPerson, MaxSteps: cfg.SessionsMaxSteps,
		MaxTokens: cfg.SessionsMaxTokens, MaxContext: cfg.SessionsMaxContext, MaxSubagents: cfg.SessionsMaxSubagents,
		MaxAttachmentBytes: int64(cfg.SessionsAttachmentMaxMB) << 20, AttachmentRetention: time.Duration(cfg.SessionsAttachmentDays) * 24 * time.Hour,
	})
	console := strings.TrimRight(strings.TrimSpace(d.Config.AppURL), "/")
	rt.history = &history{ctrl: rt.Sessions, viewers: rt.Access, slack: d.Slack, console: console}
	web, err := sessionBrowser(d.Config, d.Sensitive)
	if err != nil {
		return nil, fmt.Errorf("browser: %w", err)
	}
	if rt.Browser = web != nil; rt.Browser {
		logger.Info("code sessions drive a browser through the gateway", logs.CountAttr(len(web.Hosts.Names())), signedInAttr(web.Login != nil))
	}
	fetch, err := sessionDownloads(ctx, d.Config, d.Sensitive)
	if err != nil {
		return nil, fmt.Errorf("downloads: %w", err)
	}
	if rt.Downloads = fetch != nil; rt.Downloads {
		logger.Info("code sessions download through the gateway", logs.CountAttr(len(fetch.Hosts.Names())), withCredentialAttr(len(fetch.Credentials)))
	}
	opts := gateway.Options{
		Controller: rt.Sessions, Toolbox: sessionTools{box: box, ctrl: rt.Sessions, sensitive: d.Sensitive, console: console, history: rt.history}, Access: rt.Access, Audit: rt.Audit, Usage: d.Usage, Turns: d.Turns, Calls: d.Calls,
		Provider: provider, Instructions: gatewayInstructions, Browser: web,
		Downloads: fetch, ContainersNote: instructions.Containers(), ConsoleURL: d.Config.AppURL,
	}
	if limit := rt.Sessions.Config().MaxAttachmentBytes; limit > 0 {
		opts.AttachmentsNote = instructions.Attachments(limit, sessions.MaxAttachments, cfg.SessionsAttachmentDays)
	}
	if d.GitHub != nil {
		opts.GitToken, opts.GitAuthor = d.GitHub.Token, d.GitHub.CommitAuthor
	}
	if rt.Subscriptions, err = openSubscriptions(ctx, cfg, d.State); err != nil {
		return nil, fmt.Errorf("subscriptions: %w", err)
	}
	var covered func(person, model string) bool
	if rt.Subscriptions != nil {
		opts.Subscriptions, covered = rt.Subscriptions, rt.covered
	}
	rt.Gateway = gateway.New(opts)
	if rt.MCPGateway, err = rt.openMCPGateway(ctx, d); err != nil {
		return nil, fmt.Errorf("MCP gateway: %w", err)
	}

	rt.Entry = entry.New(entry.Options{
		BotUserID: botID, Slack: d.Slack, Sessions: rt.Sessions, Access: rt.Access, Compiler: rt.compiler, Catalog: rt.catalog,
		Memory: personMemory{store: d.Memory}, Person: rt.person, Organization: rt.organization, Deployment: rt.deployment, Behind: rt.history.Behind,
		CompileWait: min(cfg.PlannerPlanTimeout+15*time.Second, cfg.SessionsStartDeadline), Covered: covered,
	})
	rt.Listener = slack.NewListener(d.Config.SlackAppToken, d.Config.SlackBotToken, cfg.SlackAPIURL, slack.Handlers{
		OnMessage: func(ctx context.Context, m slack.Inbound) error {
			return rt.Entry.HandleMessage(ctx, entry.Message{
				Channel: m.Channel, ChannelType: m.ChannelType, User: m.User, Text: m.Text, TS: m.TS, ThreadTS: m.ThreadTS,
				BotID: m.BotID, SubType: m.SubType, Mention: m.Mention, DeletedTS: m.DeletedTS,
			})
		},
		OnClick: func(ctx context.Context, c slack.Click) {
			rt.Entry.HandleAction(ctx, entry.Action{ID: c.ActionID, Value: c.Value, User: c.User, Channel: c.Channel, MessageTS: c.MessageTS})
		},
	})
	return rt, nil
}

const (
	// A planner that restarted has lost its cache, and an edited skill changes what a plan reads.
	plannerWarmEvery  = 5 * time.Minute
	plannerWarmPeople = 12
	// Past a long weekend, for the first requests after it.
	plannerWarmDays    = 7
	modelsOpenTimeout  = 45 * time.Second
	modelsRefreshEvery = time.Hour
)

func (rt *Runtime) warmPlanner(ctx context.Context) {
	if err := rt.compiler.Warm(ctx, rt.nextAsks(ctx)); err != nil && !errors.Is(err, context.Canceled) {
		logger.Warn("planner warm-up failed", logs.ErrAttr(err))
	}
}

func (rt *Runtime) nextAsks(ctx context.Context) []harness.Request {
	seen := map[string]bool{}
	newest, err := rt.Sessions.Newest(ctx, plannerWarmDays, plannerWarmPeople, func(s sessions.Summary) bool {
		if s.Kind != sessions.KindThread && s.Kind != sessions.KindConsole || seen[s.Opener] {
			return false
		}
		seen[s.Opener] = true
		return true
	})
	if err != nil && ctx.Err() == nil {
		logger.Warn("who asked last could not be listed, so the planner reads only the route's instructions ahead", logs.ErrAttr(err))
	}
	var out []harness.Request
	for _, found := range newest {
		s, err := rt.Sessions.Get(ctx, found.ID)
		if err != nil {
			continue
		}
		out = append(out, harness.Request{
			Grant: rt.Access.Grant(ctx, s.Opener), Subjects: s.Opener.Subjects(), Tools: rt.catalog.Tools(), Skills: rt.catalog.Skills(),
		})
	}
	return out
}

// modelCost prices a session's usual mix of tokens at a model's usual rates: five read for each one written.
func modelCost(p llm.Provider) func(model string) (float64, bool) {
	return func(model string) (float64, bool) {
		price, ok := billing.PriceFor(p.PriceName(model))
		return price.In + price.Out/5, ok
	}
}

func longPrompt(p llm.Provider) func(model string) int {
	return func(model string) int { return billing.LongPromptFor(p.PriceName(model)) }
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

func describeDeployment(c *config.Config, models []llm.Model, tools []commands.ToolInfo) string {
	facts := deployment.FromConfig(c)
	for _, m := range models {
		facts.Models = append(facts.Models, cmp.Or(m.Name, m.ID))
	}
	for _, t := range tools {
		if id := t.Policy.Integration; !slices.Contains(facts.Integrations, id) && !strings.HasPrefix(id, connectorIntegrationPrefix) {
			facts.Integrations = append(facts.Integrations, id)
		}
	}
	return facts.Text()
}

// organization returns what an admin wrote about the organization; a session starts without it when it cannot be read in time.
func (rt *Runtime) organization(ctx context.Context) string {
	if rt.about == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, organizationAboutWait)
	defer cancel()
	about, err := rt.about.Get(ctx)
	if err != nil {
		logger.Warn("what is written about the organization could not be read", logs.ErrAttr(err))
	}
	return about
}

func (rt *Runtime) person(ctx context.Context, slackID string) harness.Person {
	who, err := rt.people.Get(ctx, slackID)
	if err != nil {
		return harness.Person{}
	}
	return harness.Person{ID: who.ID, Name: who.Name, Email: who.Email, Title: who.Title, Timezone: who.Timezone}
}

// Start begins what runs beside the sessions: the policy and model refreshes, the audit log and the planner's warm-up.
func (rt *Runtime) Start(ctx context.Context) {
	rt.Access.StartRefresh(ctx, policyRefresh)
	rt.auditDone = rt.Audit.Start(ctx, AuditFlush)
	if rt.Planner.Enabled() {
		safego.Go("planner: warm", func() { rt.warmPlanner(ctx) })
		safego.Tick(ctx, "planner: warm", plannerWarmEvery, func() { rt.warmPlanner(ctx) })
	}
	safego.Tick(ctx, "models: refresh", modelsRefreshEvery, func() {
		if err := rt.Models.Refresh(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("the models' releases could not be looked up, keeping the ones in use", logs.ErrAttr(err))
		}
	})
}

// Drain ends what would hold a shutdown open: local sessions stop while the gateway can still record it, and waiting polls answer at once.
func (rt *Runtime) Drain() {
	if rt.local != nil {
		rt.local.Close()
	}
	rt.Sessions.Drain()
}

// Stop writes what is left of the audit log.
func (rt *Runtime) Stop(ctx context.Context) {
	if rt.auditDone != nil {
		select {
		case <-rt.auditDone:
		case <-ctx.Done():
		}
	}
	if err := rt.Audit.Close(ctx); err != nil {
		logger.Error("the last audit entries were not written", logs.ErrAttr(err))
	}
}
