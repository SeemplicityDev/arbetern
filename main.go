package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/api"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/console"
	"github.com/justmike1/arbetern/dashboards"
	dashgitops "github.com/justmike1/arbetern/dashboards/gitopssync"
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
	"github.com/justmike1/arbetern/internal/budget"
	"github.com/justmike1/arbetern/internal/dbpolicy"
	"github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/ipgate"
	"github.com/justmike1/arbetern/internal/journal"
	"github.com/justmike1/arbetern/internal/masking"
	"github.com/justmike1/arbetern/internal/queue"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/sensitive"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/vectors"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/orchestrator"
	"github.com/justmike1/arbetern/projects"
	projgitops "github.com/justmike1/arbetern/projects/gitopssync"
	"github.com/justmike1/arbetern/pullstats"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/skills"
	skillgitops "github.com/justmike1/arbetern/skills/gitopssync"
	"github.com/justmike1/arbetern/workflows"
	wfgitops "github.com/justmike1/arbetern/workflows/gitopssync"
)

//go:generate go run ./cmd/codegen api-types ui/js/api.gen.ts
//go:generate go run ./cmd/codegen guide-facts ui/architecture/facts.gen.ts

//go:embed ui/*
var uiFS embed.FS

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
)

// newDataAccess builds what the database tools share; without a masking key, lookups and configuration reads stay off.
func newDataAccess(cfg *config.Config, policy *dbpolicy.Policy, backend *store.Backend) *commands.DataAccess {
	var masker *masking.Masker
	if cfg.DatabaseMaskingKey != "" {
		var err error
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

func openState(ctx context.Context, target string) (*store.Backend, error) {
	if target == config.MemoryBackend {
		log.Printf("WARNING: S3_BACKEND_ARN=%s keeps all state in this process: for local runs only, everything is lost on exit", config.MemoryBackend)
		return store.NewMemory(), nil
	}
	return store.Open(ctx, target)
}

// connect builds the client of every integration the deployment sets up, and the Databricks sign-in its models can share.
func connect(cfg *config.Config, policy *dbpolicy.Policy, slackClient *slack.Client) (commands.Clients, *databricks.Auth) {
	var err error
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
		if err := databricksClient.AddDataWorkspaces(policy.Databricks.Workspaces); err != nil {
			log.Fatalf("DATABASE_POLICY: databricks.workspaces: %v", err)
		}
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

	return commands.Clients{
		Slack: slackClient, GitHub: ghClient, Jira: jiraClient, NVD: nvdClient, Salesforce: sfClient, Chorus: chorusClient,
		Datadog: datadogClients, AWS: awsClient, Azure: azureClient, Databricks: databricksClient, ClickHouse: clickhouseClient,
		Freshworks: freshworksClient, Google: googleClient, Document360: document360Client, Grafana: grafanaClient, Figma: figmaClient,
		Postgres: postgresClient,
	}, databricksAuth
}

func main() {
	ui, err := fs.Sub(uiFS, "ui")
	if err != nil {
		log.Fatalf("console: %v", err)
	}
	if len(os.Args) > 1 && os.Args[1] == "design" {
		if err := console.ServeDesign(ui, os.Args[2:]); err != nil {
			log.Fatalf("design: %v", err)
		}
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	policy, err := dbpolicy.Load(cfg.DatabasePolicy)
	if err != nil {
		log.Fatalf("DATABASE_POLICY: %v", err)
	}

	slackClient := slack.NewClient(cfg.SlackBotToken, cfg.Runtime.SlackAPIURL)
	clients, databricksAuth := connect(cfg, policy, slackClient)
	integrations := api.WatchIntegrations(cfg, slackClient, clients)

	// Every registry below reads and writes the state bucket and keeps only a
	// cache in memory, so any replica can serve any request and a restart loses nothing.
	bootCtx, cancelBoot := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelBoot()
	backend, err := openState(bootCtx, cfg.StateBackendARN)
	if err != nil {
		log.Fatalf("state backend: %v", err)
	}
	log.Printf("State backend: %s (region %s, instance %s)", backend, backend.Region(), store.InstanceID())
	if clients.AWS != nil {
		clients.AWS.Protect(backend.Bucket())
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
		Jira:    clients.Jira,
		SF:      clients.Salesforce,
		Chorus:  clients.Chorus,
		Datadog: clients.Datadog,
		GitHub:  clients.GitHub,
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
	if clients.GitHub != nil {
		pullLister = clients.GitHub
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
	tools.SetDataAccess(newDataAccess(cfg, policy, backend))
	integrations.DescribeTools(tools.Toolbox(), sensitiveIDs)
	logSensitive(sensitiveSet, tools.Toolbox())

	rt, err := orchestrator.New(bootCtx, orchestrator.Deps{
		Config: cfg, State: backend, Slack: slackClient, GitHub: clients.GitHub, Tools: tools, Skills: skillRegistry,
		Memory: userContextStore, Usage: billingStore.Record, Turns: perfStore.RecordTurn, Calls: perfStore.RecordCall,
		Sensitive: sensitive.Union{sensitiveIDs, mcpRegistry}, Databricks: databricksAuth,
	})
	if err != nil {
		log.Fatalf("runtime: %v", err)
	}
	profiles := rt.Planner
	if cfg.Runtime.PlannerProfilesPerHour == 0 {
		profiles = nil
	}
	enricher := orchestrator.NewProfileEnricher(slackClient, profiles)
	if clients.GitHub != nil {
		enricher.ListRepositories(clients.GitHub)
	}
	userContextStore.SetEnricher(enricher)
	billingStore.SetUserNameResolver(enricher.DisplayName)
	userContextStore.SetSummaryBudget(cfg.Runtime.PlannerProfilesPerHour)
	wfRegistry.SetExecutor(rt.Workflows())
	wfRegistry.UseItems(orchestrator.NewItems(clients.Jira, clients.Freshworks, slackClient))
	rt.Sessions.Register(sessions.KindWorkflow, rt.WorkflowHooks())
	dashRegistry.SetPromptRenderer(rt.Dashboards())
	wfRegistry.SetServiceCheck(rt.CheckService)
	dashRegistry.SetServiceCheck(rt.CheckService)

	var projRegistry *projects.Registry
	if cfg.ProjectsEnabled {
		projRegistry = projects.New(projects.Deps{
			Backend: backend,
			GitHub:  clients.GitHub,
			Datadog: clients.Datadog,
			Skills:  skillRegistry.ProjectInstructions,
			SkillKnown: func(id string) bool {
				return slices.ContainsFunc(skillRegistry.Catalog(), func(e skills.Entry) bool { return e.ID == id })
			},
			Slack:      slackClient,
			Connectors: mcpRegistry,
			Tickets:    projects.JiraTickets(clients.Jira),
			Issues:     projects.JiraIssues(clients.Jira),
			Sessions:   rt.Sessions,
			Launcher:   rt.Projects(),
			ConsoleURL: cfg.AppURL,
		})
		rt.Sessions.Register(sessions.KindProject, projRegistry.SessionHooks())
		projRegistry.UseQueue(tasks)
		if err := projRegistry.Load(bootCtx); err != nil {
			log.Fatalf("projects: %v", err)
		}
		defer projRegistry.StopAll()
		log.Printf("Projects: %s%s (%d project(s), sessions run as %q unless a project names another service principal)", backend, projects.Prefix, projRegistry.Count(), projects.DefaultRunAs)
	}

	gitOps := api.GitOps{
		Workflows: gitopssync.Open(backend, clients.GitHub, "workflows", gitopssync.Config(cfg.WorkflowsGitOps), func(c gitopssync.Config) (*gitopssync.Syncer, error) {
			return wfgitops.New(c, clients.GitHub, wfRegistry)
		}),
		Dashboards: gitopssync.Open(backend, clients.GitHub, "dashboards", gitopssync.Config(cfg.DashboardsGitOps), func(c gitopssync.Config) (*gitopssync.Syncer, error) {
			return dashgitops.New(c, clients.GitHub, dashRegistry)
		}),
		Skills: gitopssync.Open(backend, clients.GitHub, "skills", gitopssync.Config(cfg.SkillsGitOps), func(c gitopssync.Config) (*gitopssync.Syncer, error) {
			return skillgitops.New(c, clients.GitHub, skillRegistry)
		}),
	}
	if projRegistry != nil {
		gitOps.Projects = gitopssync.Open(backend, clients.GitHub, "projects", gitopssync.Config(cfg.ProjectsGitOps), func(c gitopssync.Config) (*gitopssync.Syncer, error) {
			return projgitops.New(c, clients.GitHub, projRegistry)
		})
	} else if cfg.ProjectsGitOps.Repo != "" {
		log.Printf("warn: PROJECTS_GITOPS_REPO is set but PROJECTS_ENABLED is not — gitops sync disabled")
	}

	// The shell is public; what it shows comes from the API, which is where access is decided.
	pages, err := console.New(ui, cfg.ProjectsEnabled)
	if err != nil {
		log.Fatalf("console: %v", err)
	}
	consoleAPI := api.New(api.Options{
		Config: cfg, State: backend, Slack: slackClient, GitHub: clients.GitHub, Jira: clients.Jira,
		Access: rt.Access, Audit: rt.Audit, Directory: rt.Directory, Sessions: rt.Sessions, Entry: rt.Entry, Models: rt.Models,
		Toolbox: tools.Toolbox(), Browser: rt.Browser, Downloads: rt.Downloads, Integrations: integrations,
		Workflows: wfRegistry, Dashboards: dashRegistry, Projects: projRegistry, Skills: skillRegistry, Connectors: mcpRegistry,
		Catalog: catalogIndex, GitOps: gitOps, UserContext: userContextStore, UserName: enricher.DisplayName,
		Billing: billingStore, Metrics: perfStore, Pulls: pullLedger, Console: pages,
	})
	tools.SetViewerCheck(consoleAPI.PersonMayView)
	skillRegistry.SetAuthorizer(consoleAPI.RequireRole(access.RoleSkillAdmin))
	mcpRegistry.SetAuthorizer(consoleAPI.RequireRole(access.RoleConnectorAdmin))
	consoleAPI.SetVectorIndex(vectorIndex)
	if vectorErr != nil {
		log.Printf("Vector index disabled, retrying every %s: %v", vectorIndexRetry, vectorErr)
		retryVectorIndex(cfg, func(index *vectors.Index) {
			userContextStore.SetIndex(index)
			catalogIndex.SetIndex(index)
			consoleAPI.SetVectorIndex(index)
		})
	}

	http.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	trusted := ipgate.ParseCIDRs(cfg.TrustedProxyCIDRs)
	ipgate.SetTrustedProxies(trusted)
	ipgate.SetProxySecret(cfg.TrustedProxySecret)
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
			"Set it, and have the auth proxy send it in %s.", cfg.TrustedProxyCIDRs, ipgate.ProxySecretHeader)
	default:
		log.Printf("Identity headers trusted only from %s, with the proxy secret in %s", cfg.TrustedProxyCIDRs, ipgate.ProxySecretHeader)
	}

	uiCIDRs := ipgate.ParseCIDRs(cfg.UIAllowedCIDRs)
	if len(uiCIDRs) > 0 {
		log.Printf("UI IP whitelist enabled: %s", cfg.UIAllowedCIDRs)
	}
	files := httpx.Compress(pages)
	http.Handle("/ui/", files)
	http.Handle("/favicon.svg", files)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/ui/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
	http.Handle("/api/", consoleAPI.Handler())
	consoleAPI.Warm()

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	rt.Start(runCtx)
	safego.Go("slack: listener", rt.Listener.Start)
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
			for _, s := range []*gitopssync.Syncer{gitOps.Workflows, gitOps.Dashboards, gitOps.Projects, gitOps.Skills} {
				if s != nil {
					s.Start(held)
				}
			}
			inflight.StartRecovery(held, recoverySweepInterval)
			userContextStore.StartGC(held, time.Hour)
			rt.Sessions.StartReaper(held, sessionReapInterval)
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
	gatedHandler := ipgate.Gate(uiCIDRs, []string{"/healthz"}, http.DefaultServeMux)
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
			Handler:           rt.Gateway,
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
	rt.Drain()
	consoleAPI.Close()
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
	rt.Stop(stopCtx)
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
