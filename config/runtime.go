package config

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/planner"
	"github.com/justmike1/arbetern/sessions"
)

// Runners a deployment can start sessions with.
const (
	RunnerKubernetes = "kubernetes"
	RunnerLocal      = "local"
)

// MemoryBackend as S3_BACKEND_ARN keeps all state in process memory, for local runs only.
const MemoryBackend = "memory"

// What a deployment gets where it sets nothing; the architecture guide quotes them.
const (
	DefaultSessionsIdleTimeout   = 30 * time.Minute
	DefaultSessionsMaxLifetime   = 8 * time.Hour
	DefaultSessionsStartDeadline = 2 * time.Minute
	DefaultSessionsStartGrace    = 8 * time.Minute
	DefaultSessionsMaxOpen       = 40
	DefaultSessionsMaxPerPerson  = 4
	DefaultSessionsMaxSteps      = 200
	DefaultSessionsMaxTokens     = 60_000_000
	DefaultSessionsMaxContext    = 400_000
	DefaultSessionsMaxToolTokens = 100_000
	DefaultSessionsMaxSubagents  = sessions.MaxSubagents
	// The tools and instructions alone take tens of thousands of tokens of every call, so a lower cap would leave a
	// session summarising instead of working.
	minSessionsMaxContext = 200_000

	DefaultSessionsAttachmentMaxMB = 100
	DefaultSessionsAttachmentDays  = 7

	DefaultSubscriptionsMax = 25

	DefaultShutdownGrace = 2 * time.Minute

	DefaultPlannerRouteTimeout    = 15 * time.Second
	DefaultPlannerPlanTimeout     = 30 * time.Second
	DefaultPlannerSlots           = 2
	DefaultPlannerProfilesPerHour = 6
)

var desktopVersionRe = regexp.MustCompile(`^\d{1,4}(?:\.\d{1,4}){1,2}$`)

// Runtime holds what the session runtime needs: where sessions run, the planner, the models on offer and who administers access.
type Runtime struct {
	SessionsRunner        string
	SessionsNamespace     string
	SessionsTemplateLight string
	SessionsTemplateCode  string
	SessionsGatewayURL    string
	SessionsGatewayPort   string
	SessionsIdleTimeout   time.Duration
	SessionsMaxLifetime   time.Duration
	SessionsStartDeadline time.Duration
	SessionsStartGrace    time.Duration
	SessionsMaxOpen       int
	SessionsMaxPerPerson  int
	SessionsMaxSteps      int
	SessionsMaxTokens     int64
	SessionsMaxContext    int
	SessionsMaxToolTokens int
	SessionsMaxSubagents  int
	SessionsLocalRoot     string
	SessionsOpencodeBin   string
	// SessionsAttachmentMaxMB is in MiB; zero turns attachments off.
	SessionsAttachmentMaxMB int
	SessionsAttachmentDays  int

	PlannerURL          string
	PlannerModel        string
	PlannerSlots        int
	PlannerRouteTimeout time.Duration
	PlannerPlanTimeout  time.Duration
	PlannerNarrowTools  bool
	// PlannerProfilesPerHour caps the profiles the hourly pass asks the planner for; zero turns profile writing off.
	PlannerProfilesPerHour int
	// PlannerRules are the deployment's own cases of how a request is routed.
	PlannerRules []planner.Rule

	// ShutdownGrace is how long the server may take to stop, answers in progress included.
	ShutdownGrace time.Duration

	// Models are the models sessions run on, in order of preference.
	Models llm.Lineup

	// ModelProvider is where model calls go: llm.ProviderAnthropic or llm.ProviderDatabricks.
	ModelProvider string
	// DatabricksModelPrefix goes before a Claude model ID on Databricks; empty means its system.ai models.
	DatabricksModelPrefix string

	// AnthropicBaseURL and SlackAPIURL replace the public endpoints, for a proxy in between or for local runs.
	AnthropicBaseURL string
	SlackAPIURL      string

	// AccessAdmins are the subjects who may edit the access policy; the policy document cannot appoint them.
	AccessAdmins []string

	// SensitiveIntegrations are the integrations whose results are kept in memory only and never stored.
	SensitiveIntegrations []string

	// BrowserHosts are where the browsers of code sessions may connect through the gateway; empty turns the browser off.
	BrowserHosts []string
	// The BrowserLogin settings sign those browsers in to the app at BrowserLoginOrigin, through its Cognito user pool.
	BrowserLoginOrigin   string
	BrowserLoginPool     string
	BrowserLoginClient   string
	BrowserLoginUsername string

	// DownloadHosts are where the commands of code sessions may download from through the gateway; empty turns downloads off.
	DownloadHosts []string

	// DesktopEnabled lets people link the desktop app to their sign-in; DesktopMinVersion is the oldest app accepted.
	DesktopEnabled     bool
	DesktopMinVersion  string
	DesktopRefreshIdle time.Duration
	DesktopRefreshMax  time.Duration
	// SessionsShareDM sends a Slack direct message to a person a session is shared with.
	SessionsShareDM bool

	// SubscriptionsEnabled lets people connect their own plan at an AI provider, each in a pod of SubscriptionsNamespace.
	SubscriptionsEnabled   bool
	SubscriptionsNamespace string
	SubscriptionsTemplates string // the folder with each provider's pod template
	SubscriptionsMax       int

	// GatewayEnabled lets people connect their own MCP client, which then reads what arbetern reads for them.
	GatewayEnabled bool
}

func envBool(name string, fallback bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s %q: must be true or false", name, v)
	}
	return b, nil
}

func envDuration(name string, fallback time.Duration) (time.Duration, error) {
	s := strings.TrimSpace(os.Getenv(name))
	if s == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid %s %q: must be a positive Go duration (e.g. 30m, 90s)", name, s)
	}
	return d, nil
}

func envInt(name string, fallback int) (int, error) {
	s := strings.TrimSpace(os.Getenv(name))
	if s == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid %s %q: must be a whole number, zero or more", name, s)
	}
	return n, nil
}

func loadRuntime() (Runtime, error) {
	r := Runtime{
		SessionsRunner:        strings.ToLower(strings.TrimSpace(os.Getenv("SESSIONS_RUNNER"))),
		SessionsNamespace:     strings.TrimSpace(os.Getenv("SESSIONS_NAMESPACE")),
		SessionsTemplateLight: strings.TrimSpace(os.Getenv("SESSIONS_JOB_TEMPLATE_LIGHT")),
		SessionsTemplateCode:  strings.TrimSpace(os.Getenv("SESSIONS_JOB_TEMPLATE_CODE")),
		SessionsGatewayURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("SESSIONS_GATEWAY_URL")), "/"),
		SessionsGatewayPort:   strings.TrimSpace(os.Getenv("SESSIONS_GATEWAY_PORT")),
		SessionsLocalRoot:     strings.TrimSpace(os.Getenv("SESSIONS_LOCAL_ROOT")),
		SessionsOpencodeBin:   strings.TrimSpace(os.Getenv("SESSIONS_OPENCODE_BIN")),
		PlannerURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("PLANNER_URL")), "/"),
		PlannerModel:          strings.TrimSpace(os.Getenv("PLANNER_MODEL")),
		PlannerNarrowTools:    strings.EqualFold(strings.TrimSpace(os.Getenv("PLANNER_NARROW_TOOLS")), "true"),
		ModelProvider:         strings.ToLower(strings.TrimSpace(os.Getenv("MODEL_PROVIDER"))),
		DatabricksModelPrefix: strings.TrimSpace(os.Getenv("DATABRICKS_MODEL_PREFIX")),
		AnthropicBaseURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")), "/"),
		SlackAPIURL:           strings.TrimSpace(os.Getenv("SLACK_API_URL")),
		AccessAdmins:          splitList(os.Getenv("ACCESS_ADMINS")),
		SensitiveIntegrations: splitList(os.Getenv("SENSITIVE_INTEGRATIONS")),
		BrowserHosts:          splitList(os.Getenv("BROWSER_HOSTS")),
		BrowserLoginOrigin:    strings.TrimSpace(os.Getenv("BROWSER_LOGIN_ORIGIN")),
		BrowserLoginPool:      strings.TrimSpace(os.Getenv("BROWSER_LOGIN_COGNITO_POOL")),
		BrowserLoginClient:    strings.TrimSpace(os.Getenv("BROWSER_LOGIN_COGNITO_CLIENT")),
		BrowserLoginUsername:  strings.TrimSpace(os.Getenv("BROWSER_LOGIN_USERNAME")),
		DownloadHosts:         splitList(os.Getenv("DOWNLOAD_HOSTS")),

		SubscriptionsNamespace: strings.TrimSpace(os.Getenv("SUBSCRIPTIONS_NAMESPACE")),
		SubscriptionsTemplates: strings.TrimSpace(os.Getenv("SUBSCRIPTIONS_TEMPLATES")),
	}
	if r.SessionsRunner == "" {
		r.SessionsRunner = RunnerKubernetes
	}
	if r.ModelProvider == "" {
		r.ModelProvider = llm.ProviderAnthropic
	}
	if r.SessionsGatewayPort == "" {
		r.SessionsGatewayPort = defaultSessionsGatewayPort
	}
	if r.PlannerModel == "" {
		r.PlannerModel = "planner"
	}
	var err error
	durations := []struct {
		name     string
		into     *time.Duration
		fallback time.Duration
	}{
		{"SESSIONS_IDLE_TIMEOUT", &r.SessionsIdleTimeout, DefaultSessionsIdleTimeout},
		{"SESSIONS_MAX_LIFETIME", &r.SessionsMaxLifetime, DefaultSessionsMaxLifetime},
		{"SESSIONS_START_DEADLINE", &r.SessionsStartDeadline, DefaultSessionsStartDeadline},
		{"SESSIONS_START_GRACE", &r.SessionsStartGrace, DefaultSessionsStartGrace},
		{"PLANNER_ROUTE_TIMEOUT", &r.PlannerRouteTimeout, DefaultPlannerRouteTimeout},
		{"PLANNER_PLAN_TIMEOUT", &r.PlannerPlanTimeout, DefaultPlannerPlanTimeout},
		{"DESKTOP_REFRESH_IDLE", &r.DesktopRefreshIdle, 30 * 24 * time.Hour},
		{"DESKTOP_REFRESH_MAX", &r.DesktopRefreshMax, 90 * 24 * time.Hour},
		{"SHUTDOWN_GRACE", &r.ShutdownGrace, DefaultShutdownGrace},
	}
	for _, d := range durations {
		if *d.into, err = envDuration(d.name, d.fallback); err != nil {
			return r, err
		}
	}
	ints := []struct {
		name     string
		into     *int
		fallback int
	}{
		{"SESSIONS_MAX_OPEN", &r.SessionsMaxOpen, DefaultSessionsMaxOpen},
		{"SESSIONS_MAX_PER_PERSON", &r.SessionsMaxPerPerson, DefaultSessionsMaxPerPerson},
		{"SESSIONS_MAX_STEPS", &r.SessionsMaxSteps, DefaultSessionsMaxSteps},
		{"SESSIONS_MAX_CONTEXT", &r.SessionsMaxContext, DefaultSessionsMaxContext},
		{"SESSIONS_MAX_TOOL_TOKENS", &r.SessionsMaxToolTokens, DefaultSessionsMaxToolTokens},
		{"SESSIONS_MAX_SUBAGENTS", &r.SessionsMaxSubagents, DefaultSessionsMaxSubagents},
		{"SESSIONS_ATTACHMENT_MAX_MB", &r.SessionsAttachmentMaxMB, DefaultSessionsAttachmentMaxMB},
		{"SESSIONS_ATTACHMENT_DAYS", &r.SessionsAttachmentDays, DefaultSessionsAttachmentDays},
		{"SUBSCRIPTIONS_MAX", &r.SubscriptionsMax, DefaultSubscriptionsMax},
		{"PLANNER_SLOTS", &r.PlannerSlots, DefaultPlannerSlots},
		{"PLANNER_PROFILES_PER_HOUR", &r.PlannerProfilesPerHour, DefaultPlannerProfilesPerHour},
	}
	for _, i := range ints {
		if *i.into, err = envInt(i.name, i.fallback); err != nil {
			return r, err
		}
	}
	if n := r.SessionsMaxContext; n != 0 && n < minSessionsMaxContext {
		return r, fmt.Errorf("invalid SESSIONS_MAX_CONTEXT %d: must be 0 or at least %d", n, minSessionsMaxContext)
	}
	if n := r.SessionsMaxSubagents; n > sessions.MaxSubagents {
		return r, fmt.Errorf("invalid SESSIONS_MAX_SUBAGENTS %d: must be from 0, which turns them off, to %d", n, sessions.MaxSubagents)
	}
	if r.SessionsAttachmentDays < 1 {
		return r, fmt.Errorf("invalid SESSIONS_ATTACHMENT_DAYS %d: must be 1 or more; SESSIONS_ATTACHMENT_MAX_MB=0 turns attachments off", r.SessionsAttachmentDays)
	}
	maxTokens, err := envInt("SESSIONS_MAX_TOKENS", DefaultSessionsMaxTokens)
	if err != nil {
		return r, err
	}
	r.SessionsMaxTokens = int64(maxTokens)
	if r.DesktopEnabled, err = envBool("DESKTOP_ENABLED", true); err != nil {
		return r, err
	}
	if r.SessionsShareDM, err = envBool("SESSIONS_SHARE_DM", true); err != nil {
		return r, err
	}
	if r.SubscriptionsEnabled, err = envBool("SUBSCRIPTIONS_ENABLED", false); err != nil {
		return r, err
	}
	if r.GatewayEnabled, err = envBool("GATEWAY_ENABLED", false); err != nil {
		return r, err
	}
	r.DesktopMinVersion = strings.TrimSpace(os.Getenv("DESKTOP_MIN_VERSION"))
	switch {
	case r.DesktopMinVersion != "" && !desktopVersionRe.MatchString(r.DesktopMinVersion):
		return r, fmt.Errorf("invalid DESKTOP_MIN_VERSION %q: must look like 1.2.3", r.DesktopMinVersion)
	case r.DesktopRefreshIdle < time.Hour || r.DesktopRefreshMax < r.DesktopRefreshIdle:
		return r, fmt.Errorf("invalid DESKTOP_REFRESH_IDLE %s and DESKTOP_REFRESH_MAX %s: the first must be at least 1h and the second no shorter than the first", r.DesktopRefreshIdle, r.DesktopRefreshMax)
	}
	if r.Models, err = llm.ParseLineup(os.Getenv("MODELS"), r.ModelProvider); err != nil {
		return r, fmt.Errorf("invalid MODELS: %w", err)
	}
	if r.PlannerRules, err = planner.ParseRules(os.Getenv("PLANNER_RULES")); err != nil {
		return r, fmt.Errorf("invalid PLANNER_RULES: %w", err)
	}
	for i, rule := range r.PlannerRules {
		if _, listed := r.Models.Find(rule.Model); rule.Model != "" && !listed {
			return r, fmt.Errorf("invalid PLANNER_RULES: rule %d: MODELS does not list the model %q", i+1, rule.Model)
		}
	}
	return r, nil
}

func (c *Config) validateRuntime() error {
	r := c.Runtime
	port, err := strconv.Atoi(r.SessionsGatewayPort)
	switch {
	case r.ModelProvider != llm.ProviderAnthropic && r.ModelProvider != llm.ProviderDatabricks:
		return fmt.Errorf("invalid MODEL_PROVIDER %q: must be %s or %s", r.ModelProvider, llm.ProviderAnthropic, llm.ProviderDatabricks)
	case r.ModelProvider == llm.ProviderAnthropic && c.AnthropicAPIKey == "":
		return fmt.Errorf("ANTHROPIC_API_KEY is required: the session gateway adds it to every model call")
	case r.ModelProvider == llm.ProviderDatabricks && !c.DatabricksConfigured():
		return fmt.Errorf("MODEL_PROVIDER=databricks needs DATABRICKS_HOST, DATABRICKS_CLIENT_ID and DATABRICKS_CLIENT_SECRET: the session gateway signs every model call as that service principal")
	case c.SlackAppToken == "":
		return fmt.Errorf("SLACK_APP_TOKEN is required: mentions and replies arrive over Socket Mode")
	case err != nil || port < 1 || port > 65535:
		return fmt.Errorf("invalid SESSIONS_GATEWAY_PORT %q: must be a port number from 1 to 65535", r.SessionsGatewayPort)
	case r.SessionsGatewayPort == strings.TrimSpace(c.Port):
		return fmt.Errorf("SESSIONS_GATEWAY_PORT %s must differ from PORT", r.SessionsGatewayPort)
	}
	for name, u := range map[string]string{"PLANNER_URL": r.PlannerURL, "ANTHROPIC_BASE_URL": r.AnthropicBaseURL, "SLACK_API_URL": r.SlackAPIURL} {
		if u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return fmt.Errorf("invalid %s %q: must be an http(s) URL", name, u)
		}
	}
	switch r.SessionsRunner {
	case RunnerKubernetes:
		if r.SessionsNamespace == "" || r.SessionsTemplateLight == "" || r.SessionsGatewayURL == "" {
			return fmt.Errorf("SESSIONS_RUNNER=kubernetes needs SESSIONS_NAMESPACE, SESSIONS_JOB_TEMPLATE_LIGHT and SESSIONS_GATEWAY_URL")
		}
		if !strings.HasPrefix(r.SessionsGatewayURL, "http://") && !strings.HasPrefix(r.SessionsGatewayURL, "https://") {
			return fmt.Errorf("invalid SESSIONS_GATEWAY_URL %q: must be an http(s) URL", r.SessionsGatewayURL)
		}
	case RunnerLocal:
		if r.SessionsLocalRoot == "" {
			return fmt.Errorf("SESSIONS_RUNNER=local needs SESSIONS_LOCAL_ROOT, a directory for the sessions' files")
		}
	default:
		return fmt.Errorf("invalid SESSIONS_RUNNER %q: must be kubernetes or local", r.SessionsRunner)
	}
	if r.SubscriptionsEnabled && (r.SessionsRunner != RunnerKubernetes || r.SubscriptionsNamespace == "" || r.SubscriptionsTemplates == "") {
		return fmt.Errorf("SUBSCRIPTIONS_ENABLED needs SESSIONS_RUNNER=kubernetes, SUBSCRIPTIONS_NAMESPACE and SUBSCRIPTIONS_TEMPLATES: each subscription runs in a pod of its own")
	}
	if err := c.validateBrowser(); err != nil {
		return err
	}
	return c.validateDownloads()
}

func (c *Config) validateDownloads() error {
	hosts, err := downloads.ParseHosts(c.Runtime.DownloadHosts)
	if err != nil {
		return fmt.Errorf("invalid DOWNLOAD_HOSTS: %w", err)
	}
	creds, err := downloads.ParseCredentials(c.DownloadCredentials)
	if err != nil {
		return fmt.Errorf("invalid DOWNLOAD_CREDENTIALS: %w", err)
	}
	for target := range creds {
		host, port, err := net.SplitHostPort(target)
		if err != nil {
			host, port = target, "443"
		}
		n, _ := strconv.Atoi(port)
		if _, listed := hosts.Route(host, n); !listed {
			return fmt.Errorf("DOWNLOAD_CREDENTIALS has a credential for %s, which DOWNLOAD_HOSTS does not list", target)
		}
	}
	return nil
}

func (c *Config) validateBrowser() error {
	r := c.Runtime
	if _, err := browser.ParseHosts(r.BrowserHosts); err != nil {
		return fmt.Errorf("invalid BROWSER_HOSTS: %w", err)
	}
	login := 0
	for _, v := range []string{r.BrowserLoginOrigin, r.BrowserLoginPool, r.BrowserLoginClient, r.BrowserLoginUsername, c.BrowserLoginPassword} {
		if v != "" {
			login++
		}
	}
	switch {
	case login == 0:
		return nil
	case login < 5:
		return fmt.Errorf("BROWSER_LOGIN_ORIGIN, BROWSER_LOGIN_COGNITO_POOL, BROWSER_LOGIN_COGNITO_CLIENT, BROWSER_LOGIN_USERNAME and BROWSER_LOGIN_PASSWORD go together: set all of them or none")
	case len(r.BrowserHosts) == 0:
		return fmt.Errorf("the BROWSER_LOGIN settings need BROWSER_HOSTS, which lists the hosts the browser may reach")
	}
	return nil
}
