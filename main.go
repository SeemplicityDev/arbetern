package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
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
	"github.com/justmike1/arbetern/guides"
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
	"github.com/justmike1/arbetern/internal/logs"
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

//go:embed README.md docs/*.md
var guidesFS embed.FS

var logger = logs.For("server")

const (
	// stateRefreshInterval is how often each replica reconciles its caches
	// with the state bucket.
	stateRefreshInterval = 30 * time.Second
	sessionReapInterval  = 30 * time.Second
	// subscriptionKeepInterval is how often the leader looks after the subscriptions' pods, which is how long a person waits to see that their token works.
	subscriptionKeepInterval = 15 * time.Second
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
	// shutdownReserve is the part of a shutdown kept for writing what is still in memory, minInProgress what work in
	// progress gets in any case.
	shutdownReserve = time.Minute
	minInProgress   = 30 * time.Second
)

// newDataAccess builds what the database tools share; without a masking key, lookups and configuration reads stay off.
func newDataAccess(cfg *config.Config, policy *dbpolicy.Policy, backend *store.Backend) *commands.DataAccess {
	var masker *masking.Masker
	if cfg.DatabaseMaskingKey != "" {
		var err error
		if masker, err = masking.New([]byte(cfg.DatabaseMaskingKey), policy.MaskingRules()); err != nil {
			logs.Fatal(logger, "DATABASE_MASKING_KEY cannot be used", logs.ErrAttr(err))
		}
	}
	data := commands.NewDataAccess(policy, masker, budget.New(backend, policy.Lookup.RowsPerHour))
	logger.Info("database tools ready", maskingAttr(masker != nil), lookupRowsAttr(policy.Lookup.RowsPerHour), configTablesAttr(len(policy.Config.Tenant)+len(policy.Config.Shared)))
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
			logger.Warn("SENSITIVE_INTEGRATIONS names an integration that is not set up", logs.IntegrationAttr(id))
		}
	}
	logger.Info("sensitive integrations, whose results are kept in memory only", integrationsAttr(ids))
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
	logger.Info("vector index enabled", indexAttr(index.ARN()), logs.MetricAttr(index.Metric()), logs.ModelAttr(embedder.Model()), dimensionsAttr(embedder.Dimensions()))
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
			logger.Warn("vector index still unavailable", logs.ErrAttr(err))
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
		logger.Warn("S3_BACKEND_ARN=memory keeps all state in this process: for local runs only, everything is lost on exit")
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
			logs.Fatal(logger, "GitHub App setup failed", logs.ErrAttr(err))
		}
		logger.Info("authenticating to GitHub as a GitHub App", githubAppAttr(cfg.GitHubAppID))
	case cfg.GitHubToken != "":
		ghClient = github.NewClient(cfg.GitHubToken)
	}

	var jiraClient *atlassian.Client

	if cfg.AtlassianConfigured() {
		if cfg.AtlassianUseOAuth() {
			jiraClient = atlassian.NewOAuthClient(cfg.AtlassianURL, cfg.AtlassianClientID, cfg.AtlassianClientSecret, cfg.JiraProject)
			if jiraClient.Ready() {
				logger.Info("integration enabled", logs.IntegrationAttr("atlassian"), authAttr("oauth"), logs.URLAttr(cfg.AtlassianURL), logs.JiraProjectAttr(cfg.JiraProject))
			} else {
				logger.Info("integration configured, not yet connected: retrying in the background", logs.IntegrationAttr("atlassian"), authAttr("oauth"))
			}
		} else {
			jiraClient = atlassian.NewClient(cfg.AtlassianURL, cfg.AtlassianEmail, cfg.AtlassianAPIToken, cfg.JiraProject)
			logger.Info("integration enabled", logs.IntegrationAttr("atlassian"), authAttr("basic"), logs.URLAttr(cfg.AtlassianURL), logs.JiraProjectAttr(cfg.JiraProject))
		}
	}

	// The NVD API works without a key, at a lower rate limit.
	var nvdClient *nvd.Client
	if cfg.NVDAPIKey != "" {
		nvdClient = nvd.NewClient(cfg.NVDAPIKey)
		logger.Info("integration enabled", logs.IntegrationAttr("nvd"), rateLimitedAttr(false))
	} else {
		nvdClient = nvd.NewClient("")
		logger.Info("integration enabled", logs.IntegrationAttr("nvd"), rateLimitedAttr(true))
	}

	// If the initial OAuth handshake fails the service continues and the client
	// retries in the background every 5 seconds until it connects.
	var sfClient *salesforce.Client
	if cfg.SalesforceConfigured() {
		sfClient = salesforce.NewClient(cfg.SFConsumerKey, cfg.SFConsumerSecret, cfg.SFLoginURL)
		if sfClient.Ready() {
			logger.Info("integration enabled", logs.IntegrationAttr("salesforce"), logs.URLAttr(sfClient.InstanceURL()))
		} else {
			logger.Info("integration configured, not yet connected: retrying in the background", logs.IntegrationAttr("salesforce"))
		}
	}

	var chorusClient *chorus.Client
	if cfg.ChorusConfigured() {
		chorusClient = chorus.NewClient(cfg.ChorusAPIToken, cfg.ChorusBaseURL)
		logger.Info("integration enabled", logs.IntegrationAttr("chorus"))
	}

	// Datadog multi-client — supports both US (datadoghq.com) and EU (datadoghq.eu) sites.
	var datadogClients *datadog.MultiClient
	if cfg.DatadogConfigured() {
		datadogClients = datadog.NewMultiClient(cfg.DDAPIKeyUS, cfg.DDAppKeyUS, cfg.DDAPIKeyEU, cfg.DDAppKeyEU)
		logger.Info("integration enabled", logs.IntegrationAttr("datadog"), logs.SiteAttr(datadogClients.Sites()))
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
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("aws"), logs.ErrAttr(err))
			awsClient = nil
		} else {
			logger.Info("integration enabled", logs.IntegrationAttr("aws"), logs.RegionAttr(awsClient.Region()))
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
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("azure"), logs.ErrAttr(err))
			azureClient = nil
		} else {
			if ba := azureClient.BillingAccountID(); ba != "" {
				logger.Info("integration enabled", logs.IntegrationAttr("azure"), billingAccountAttr(ba), tenantAttr(azureClient.TenantID()))
			} else {
				logger.Info("integration enabled", logs.IntegrationAttr("azure"), managementGroupAttr(azureClient.ManagementGroupID()), tenantAttr(azureClient.TenantID()))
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
		logger.Info("integration enabled", logs.IntegrationAttr("databricks"), logs.URLAttr(databricksClient.Host()), logs.WarehouseAttr(databricksClient.WarehouseID()))
		if err := databricksClient.AddDataWorkspaces(policy.Databricks.Workspaces); err != nil {
			logs.Fatal(logger, "DATABASE_POLICY: databricks.workspaces cannot be used", logs.ErrAttr(err))
		}
	}

	// ClickHouse client — the Cloud usage-cost API (HTTP Basic key ID + secret)
	// and/or read-only SQL on each configured server's HTTP interface. NewClient
	// probes each surface in the background, so each tool becomes available once
	// its first call succeeds. Built when EITHER surface is configured.
	var clickhouseClient *clickhouse.Client
	if cfg.ClickHouseConfigured() || cfg.ClickHouseQueryConfigured() {
		if c, err := clickhouse.NewClient(cfg.ClickHouseKeyID, cfg.ClickHouseKeySecret, cfg.ClickHouseOrganizationID, cfg.ClickHouseQueryDSNs); err != nil {
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("clickhouse"), logs.ErrAttr(err))
		} else {
			clickhouseClient = c
			if cfg.ClickHouseConfigured() {
				logger.Info("integration enabled", logs.IntegrationAttr("clickhouse"), logs.OrganizationAttr(c.OrganizationID()))
			}
			if names := c.Connections(); len(names) > 0 {
				logger.Info("ClickHouse SQL enabled", connectionsAttr(names))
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
		logger.Info("integration enabled", logs.IntegrationAttr("freshworks"), productsAttr(freshworksClient.Products()))
	}

	// Document360 client (read-only) — a scoped API key against the v3
	// customer API. The project is verified or discovered in the background
	// with retries, so the tools appear once the key is accepted.
	var document360Client *document360.Client
	if cfg.Document360Configured() {
		if c, err := document360.NewClient(cfg.Document360APIKey, cfg.Document360ProjectID, cfg.Document360Region); err != nil {
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("document360"), logs.ErrAttr(err))
		} else {
			document360Client = c
			logger.Info("integration enabled", logs.IntegrationAttr("document360"), logs.RegionAttr(c.Region()), logs.NameAttr(c.ProjectLabel()))
		}
	}

	var grafanaClient *grafana.Client
	if cfg.GrafanaConfigured() {
		if c, err := grafana.NewClient(cfg.GrafanaURL, cfg.GrafanaServiceAccountToken); err != nil {
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("grafana"), logs.ErrAttr(err))
		} else {
			grafanaClient = c
			logger.Info("integration enabled", logs.IntegrationAttr("grafana"), logs.URLAttr(c.BaseURL()))
		}
	}

	var figmaClient *figma.Client
	if cfg.FigmaConfigured() {
		if c, err := figma.NewClient(cfg.FigmaAPIToken, cfg.FigmaTeamIDs); err != nil {
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("figma"), logs.ErrAttr(err))
		} else {
			figmaClient = c
			logger.Info("integration enabled", logs.IntegrationAttr("figma"), logs.CountAttr(len(c.Teams())))
		}
	}

	var postgresClient *postgres.Client
	if cfg.PostgresConfigured() {
		if c, err := postgres.NewClient(cfg.PostgresDSNs); err != nil {
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("postgres"), logs.ErrAttr(err))
		} else {
			postgresClient = c
			logger.Info("integration enabled", logs.IntegrationAttr("postgres"), connectionsAttr(c.Connections()))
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
			logger.Warn("integration disabled: its configuration cannot be used", logs.IntegrationAttr("google"), logs.ErrAttr(err))
			googleClient = nil
		} else {
			scope := "all folders shared with the account"
			if pinned := googleClient.PinnedFolders(); len(pinned) > 0 {
				scope = "pinned to " + strings.Join(pinned, ", ")
			}
			logger.Info("integration enabled", logs.IntegrationAttr("google"), logs.ServiceAccountAttr(googleClient.ServiceAccountEmail()), logs.ScopeAttr(scope))

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			roots, verr := googleClient.VerifyAccess(ctx)
			cancel()
			switch {
			case verr != nil:
				logger.Warn("Google Drive access check failed", logs.ErrAttr(verr))
			case len(roots) == 1:
				logger.Info("Google Drive: one folder reachable, which is used automatically", logs.NameAttr(roots[0].Name), logs.FolderAttr(roots[0].ID))
			default:
				names := make([]string, 0, len(roots))
				for _, r := range roots {
					names = append(names, r.Name)
				}
				logger.Info("Google Drive: locations reachable", logs.CountAttr(len(roots)), logs.FoldersAttr(names))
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
	if _, err := logs.Setup(os.Stderr, logs.FromEnv()); err != nil {
		logs.Fatal(logger, "the log settings cannot be used", logs.ErrAttr(err))
	}
	ui, err := fs.Sub(uiFS, "ui")
	if err != nil {
		logs.Fatal(logger, "the console's files cannot be read", logs.ErrAttr(err))
	}
	if len(os.Args) > 1 && os.Args[1] == "design" {
		if err := console.ServeDesign(ui, os.Args[2:]); err != nil {
			logs.Fatal(logger, "the design guide could not be served", logs.ErrAttr(err))
		}
		return
	}

	cfg, err := config.Load()
	if err != nil {
		logs.Fatal(logger, "the configuration cannot be used", logs.ErrAttr(err))
	}

	policy, err := dbpolicy.Load(cfg.DatabasePolicy)
	if err != nil {
		logs.Fatal(logger, "DATABASE_POLICY cannot be used", logs.ErrAttr(err))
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
		logs.Fatal(logger, "the state backend could not be opened", logs.ErrAttr(err))
	}
	logger.Info("state backend ready", logs.ObjectAttr(backend.String()), logs.RegionAttr(backend.Region()), logs.InstanceAttr(store.InstanceID()))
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
	logger.Info("user-context store ready", logs.ObjectAttr(backend.String()+"user-context/"), ttlAttr(commands.UserContextTTL), semanticAttr(userContextStore.Semantic()))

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
		logs.Fatal(logger, "dashboards could not be loaded", logs.ErrAttr(err))
	}
	defer dashRegistry.StopAll()

	wfRegistry := workflows.New(backend, nil)
	wfRegistry.UseQueue(tasks)
	wfRegistry.UseJournal(inflight)
	if err := wfRegistry.LoadAll(bootCtx); err != nil {
		logs.Fatal(logger, "workflows could not be loaded", logs.ErrAttr(err))
	}
	defer wfRegistry.StopAll()

	catalogIndex := catalog.New(backend, wfRegistry, dashRegistry)
	catalogIndex.SetIndex(vectorIndex)

	billingStore, err := billing.New(bootCtx, backend)
	if err != nil {
		logs.Fatal(logger, "the usage store could not be opened", logs.ErrAttr(err))
	}
	logger.Info("usage store ready", logs.ObjectAttr(backend.String()+"billing/"), logs.MonthsAttr(billingStore.Months()))
	billingStop := make(chan struct{})
	billingDone := billingStore.StartFlusher(billingStop)
	billing.StartPriceSync(billingStop)

	// Kept apart from the usage ledger on purpose: it records no requester, channel or owner.
	perfStore, err := metrics.New(bootCtx, backend)
	if err != nil {
		logs.Fatal(logger, "the performance store could not be opened", logs.ErrAttr(err))
	}
	logger.Info("performance store ready", logs.ObjectAttr(backend.String()+"metrics/"), logs.MonthsAttr(perfStore.Months()))
	perfStop := make(chan struct{})
	perfDone := perfStore.StartFlusher(perfStop)
	perfStore.SetQueueStats(func() any { return tasks.Stats() })
	perfStore.SetDependencies(func() any { return llm.Dependencies() })
	recordsStop := make(chan struct{})
	var plansDone, clientsDone <-chan struct{}

	var pullLister pullstats.Lister
	if clients.GitHub != nil {
		pullLister = clients.GitHub
	}
	pullLedger, err := pullstats.New(bootCtx, backend, pullLister, pullSyncInterval)
	if err != nil {
		logs.Fatal(logger, "the pull request ledger could not be opened", logs.ErrAttr(err))
	}
	logger.Info("pull request ledger ready", logs.ObjectAttr(backend.String()+pullstats.Prefix), logs.CountAttr(pullLedger.Count()), logs.IntervalAttr(pullSyncInterval))

	skillRegistry, err := skills.New(bootCtx, backend)
	if err != nil {
		logs.Fatal(logger, "skills could not be loaded", logs.ErrAttr(err))
	}
	logger.Info("skills store ready", logs.ObjectAttr(backend.String()+"skills/"), logs.CountAttr(skillRegistry.Count()))
	mcpRegistry, err := mcp.New(bootCtx, backend)
	if err != nil {
		logs.Fatal(logger, "MCP connectors could not be loaded", logs.ErrAttr(err))
	}
	logger.Info("MCP connectors store ready", logs.ObjectAttr(backend.String()+"mcp/"), logs.CountAttr(mcpRegistry.Count()))
	mcp.SetAllowedEnv(cfg.MCPAllowedEnv)
	if len(cfg.MCPAllowedEnv) > 0 {
		logger.Info("MCP connectors may expand MCP_* and the listed variables", variablesAttr(cfg.MCPAllowedEnv))
	}

	library, err := guides.Load(guidesFS, "README.md", "docs/*.md")
	if err != nil {
		logs.Fatal(logger, "arbetern's own guides could not be read", logs.ErrAttr(err))
	}
	tools := commands.NewRouter(clients, cfg.AppURL)
	tools.SetGuides(library)
	tools.OfferSessions()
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
		logs.Fatal(logger, "the session runtime could not be put together", logs.ErrAttr(err))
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
			Posted:     rt.Posted,
		})
		rt.Sessions.Register(sessions.KindProject, projRegistry.SessionHooks())
		projRegistry.UseQueue(tasks)
		if err := projRegistry.Load(bootCtx); err != nil {
			logs.Fatal(logger, "projects could not be loaded", logs.ErrAttr(err))
		}
		defer projRegistry.StopAll()
		logger.Info("projects ready", logs.ObjectAttr(backend.String()+projects.Prefix), logs.CountAttr(projRegistry.Count()), logs.RunAsAttr(projects.DefaultRunAs))
	}

	rt.UseRecords(wfRegistry, projRegistry)
	if rt.Subscriptions != nil {
		plansDone = rt.Subscriptions.StartFlusher(recordsStop)
	}
	if rt.MCPGateway != nil {
		clientsDone = rt.MCPGateway.StartFlusher(recordsStop)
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
		logger.Warn("PROJECTS_GITOPS_REPO is set but PROJECTS_ENABLED is not, so projects are not synced from git")
	}

	// The shell is public; what it shows comes from the API, which is where access is decided.
	pages, err := console.New(ui, cfg.ProjectsEnabled)
	if err != nil {
		logs.Fatal(logger, "the console could not be prepared", logs.ErrAttr(err))
	}
	consoleAPI := api.New(api.Options{
		Config: cfg, State: backend, Slack: slackClient, GitHub: clients.GitHub, Jira: clients.Jira,
		Access: rt.Access, Audit: rt.Audit, Directory: rt.Directory, Sessions: rt.Sessions, Entry: rt.Entry, Models: rt.Models,
		Toolbox: tools.Toolbox(), Browser: rt.Browser, Downloads: rt.Downloads, Integrations: integrations,
		Workflows: wfRegistry, Dashboards: dashRegistry, Projects: projRegistry, Skills: skillRegistry, Connectors: mcpRegistry,
		Catalog: catalogIndex, GitOps: gitOps, UserContext: userContextStore, UserName: enricher.DisplayName, Subscriptions: rt.Subscriptions, Gateway: rt.MCPGateway,
		Billing: billingStore, Metrics: perfStore, Pulls: pullLedger, Console: pages,
	})
	tools.SetViewerCheck(consoleAPI.PersonMayView)
	skillRegistry.SetAuthorizer(consoleAPI.RequireRole(access.RoleSkillAdmin))
	mcpRegistry.SetAuthorizer(consoleAPI.RequireRole(access.RoleConnectorAdmin))
	consoleAPI.SetVectorIndex(vectorIndex)
	if vectorErr != nil {
		logger.Warn("vector index disabled, trying again later", logs.IntervalAttr(vectorIndexRetry), logs.ErrAttr(vectorErr))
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
		logger.Warn("TRUSTED_PROXY_CIDRS is not set, so no console request carries an identity and the console API answers 401: set it to the address range your auth proxy connects from")
		if strings.TrimSpace(cfg.UIAllowedCIDRs) != "" && cfg.TrustedProxySecret == "" {
			logger.Warn("TRUSTED_PROXY_CIDRS is not set, so the UI_ALLOWED_CIDRS gate reads the first X-Forwarded-For entry, which a client can set: set it to your load balancer's address range to take the real client from the rightmost untrusted hop instead")
		}
	case cfg.TrustedProxySecret == "":
		logger.Info("identity headers are trusted only from the listed ranges", cidrsAttr(cfg.TrustedProxyCIDRs))
		logger.Warn("TRUSTED_PROXY_SECRET is not set, so any peer in the trusted ranges can claim any identity and any client address: set it, and have the auth proxy send it in the named header", cidrsAttr(cfg.TrustedProxyCIDRs), logs.HeaderAttr(ipgate.ProxySecretHeader))
	default:
		logger.Info("identity headers are trusted only from the listed ranges, with the proxy secret in the named header", cidrsAttr(cfg.TrustedProxyCIDRs), logs.HeaderAttr(ipgate.ProxySecretHeader))
	}

	uiCIDRs := ipgate.ParseCIDRs(cfg.UIAllowedCIDRs)
	if len(uiCIDRs) > 0 {
		logger.Info("the console and the API are open only to the listed ranges", cidrsAttr(cfg.UIAllowedCIDRs))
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

	// runCtx ends with the first word of a shutdown, servingCtx once the last answer is out.
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	servingCtx, cancelServing := context.WithCancel(context.Background())
	defer cancelServing()
	rt.Start(servingCtx)
	safego.Go("slack: listener", func() { rt.Listener.Run(runCtx) })
	logger.Info("listening for mentions, thread replies and direct messages over Socket Mode")

	tasks.Start(runCtx)
	logger.Info("deferred work ready", logs.ObjectAttr(backend.String()+"queue/"), topicsAttr(tasks.Topics()))
	logger.Info("in-flight journal ready", logs.ObjectAttr(backend.String()+journal.Prefix), kindsAttr(inflight.Kinds()))

	// Every replica keeps its caches in step with the bucket so console reads and tool calls see what other replicas wrote.
	refreshers := []func(context.Context, time.Duration){
		wfRegistry.StartRefresh, dashRegistry.StartRefresh,
		skillRegistry.StartRefresh, mcpRegistry.StartRefresh,
		billingStore.StartRefresh, perfStore.StartRefresh, pullLedger.StartRefresh,
	}
	if projRegistry != nil {
		refreshers = append(refreshers, projRegistry.StartRefresh)
	}
	if rt.Subscriptions != nil {
		refreshers = append(refreshers, rt.Subscriptions.StartRefresh)
	}
	if rt.MCPGateway != nil {
		refreshers = append(refreshers, rt.MCPGateway.StartRefresh)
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
			logger.Info("this replica is scheduling", logs.InstanceAttr(store.InstanceID()))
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
			if rt.Subscriptions != nil {
				rt.Subscriptions.StartKeeper(held, subscriptionKeepInterval)
			}
			if rt.MCPGateway != nil {
				rt.MCPGateway.StartSweep(held, time.Hour)
			}
			catalogIndex.StartSync(held, catalogSyncInterval)
			pullLedger.StartSync(held)
			<-held.Done()
			wfRegistry.StopAll()
			dashRegistry.StopAll()
			if projRegistry != nil {
				projRegistry.StopAll()
			}
			logger.Info("this replica stopped scheduling", logs.InstanceAttr(store.InstanceID()))
		})
	})

	logger.Info("server starting", logs.AddrAttr(":"+cfg.Port))

	// A new endpoint is locked down by UI_ALLOWED_CIDRS unless it is exempted here.
	gatedHandler := ipgate.Gate(uiCIDRs, []string{"/healthz"}, http.DefaultServeMux)
	if len(uiCIDRs) > 0 {
		logger.Info("the address gate is on for every path but /healthz")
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
			logs.Fatal(logger, "the console server failed", logs.ErrAttr(err))
		}
	}()
	for name, s := range servers {
		safego.Go(name, func() {
			logger.Info("listening", logs.NameAttr(name), logs.AddrAttr(s.Addr))
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logs.Fatal(logger, "a server failed", logs.NameAttr(name), logs.ErrAttr(err))
			}
		})
	}

	sig := <-shutdown
	inProgress := max(cfg.Runtime.ShutdownGrace-shutdownReserve, minInProgress)
	logger.Info("shutting down: work in progress may finish, new work goes to the other replicas", signalAttr(sig.String()), logs.DurationAttr(inProgress))

	// A model can think for many minutes before it answers, and an answer that is cut off is paid for and starts over.
	finishCtx, cancelFinish := context.WithTimeout(context.Background(), inProgress)
	defer cancelFinish()
	cancelRun()
	// Hand the scheduling lease over right away rather than letting it expire.
	cancelLeader()
	rt.Drain()
	consoleAPI.Close()
	var finishing sync.WaitGroup
	for name, s := range servers {
		finishing.Go(func() {
			if err := s.Shutdown(finishCtx); err != nil {
				logger.Warn("a server did not shut down cleanly", logs.NameAttr(name), logs.ErrAttr(err))
			}
		})
	}
	// Whatever does not land in time is recorded in the journal and picked up after the restart.
	finishing.Go(func() { tasks.Drain(finishCtx) })
	finishing.Go(func() { rt.Entry.Drain(finishCtx) })
	finishing.Go(func() {
		// Once the schedule is handed over no further run starts here.
		select {
		case <-leaderDone:
		case <-finishCtx.Done():
		}
		wfRegistry.Drain(finishCtx)
	})
	consoleCtx, cancelConsole := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelConsole()
	// Not fatal: the lease, the work in progress and the unwritten records below still have to be seen to.
	if err := srv.Shutdown(consoleCtx); err != nil {
		logger.Warn("the console server did not shut down cleanly", logs.ErrAttr(err))
	}
	select {
	case <-leaderDone:
	case <-time.After(10 * time.Second):
	}
	finishing.Wait()
	cancelServing()
	stopCtx, cancelStop := context.WithTimeout(context.Background(), 15*time.Second)
	rt.Stop(stopCtx)
	cancelStop()
	// The final flushes start as soon as their stop channels close, so they share one deadline.
	close(billingStop)
	close(perfStop)
	close(recordsStop)
	flushed := time.After(30 * time.Second)
	for _, done := range []<-chan struct{}{billingDone, perfDone, plansDone, clientsDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-flushed:
		}
	}
	logger.Info("server stopped")
}

func maskingAttr(on bool) slog.Attr { return slog.Bool("masking", on) }

func lookupRowsAttr(perHour int) slog.Attr { return slog.Int("lookup_rows_per_hour", perHour) }

func configTablesAttr(n int) slog.Attr { return slog.Int("configuration_tables", n) }

func integrationsAttr(ids []string) slog.Attr { return slog.Any("integrations", ids) }

func indexAttr(arn string) slog.Attr { return slog.String("index", arn) }

func dimensionsAttr(n int) slog.Attr { return slog.Int("dimensions", n) }

func githubAppAttr(id string) slog.Attr { return slog.String("github_app", id) }

func authAttr(scheme string) slog.Attr { return slog.String("auth", scheme) }

func rateLimitedAttr(yes bool) slog.Attr { return slog.Bool("rate_limited", yes) }

func billingAccountAttr(id string) slog.Attr { return slog.String("billing_account", id) }

func managementGroupAttr(id string) slog.Attr { return slog.String("management_group", id) }

func tenantAttr(id string) slog.Attr { return slog.String("tenant", id) }

func connectionsAttr(names []string) slog.Attr { return slog.Any("connections", names) }

func productsAttr(names []string) slog.Attr { return slog.Any("products", names) }

func ttlAttr(d time.Duration) slog.Attr { return slog.Duration("ttl", d) }

func semanticAttr(on bool) slog.Attr { return slog.Bool("semantic", on) }

func variablesAttr(names []string) slog.Attr { return slog.Any("variables", names) }

func cidrsAttr(list string) slog.Attr { return slog.String("cidrs", list) }

func topicsAttr(names []string) slog.Attr { return slog.Any("topics", names) }

func kindsAttr(names []string) slog.Attr { return slog.Any("kinds", names) }

func signalAttr(name string) slog.Attr { return slog.String("signal", name) }
