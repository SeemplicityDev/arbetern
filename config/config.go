package config

import (
	_ "embed"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPort = "8080"

	defaultSessionsGatewayPort = "8081"
)

// Credentials are the secrets of the integrations, read from the environment.
type Credentials struct {
	SlackBotToken   string
	SlackAppToken   string
	GitHubToken     string
	AnthropicAPIKey string
	// A GitHub App installation, used for GitHub instead of GitHubToken when set.
	GitHubAppID             string // App ID or client ID.
	GitHubAppInstallationID string // Optional when the App has a single installation.
	GitHubAppPrivateKey     string // PEM, raw or base64-encoded.
	// BedrockAPIKey authenticates the Titan embedder (AWS_BEARER_TOKEN_BEDROCK) instead of the AWS credentials.
	BedrockAPIKey         string
	AtlassianURL          string
	AtlassianEmail        string
	AtlassianAPIToken     string
	AtlassianClientID     string
	AtlassianClientSecret string
	JiraProject           string
	NVDAPIKey             string
	SFConsumerKey         string
	SFConsumerSecret      string
	SFLoginURL            string // defaults to "https://login.salesforce.com"
	ChorusAPIToken        string
	ChorusBaseURL         string // defaults to "https://chorus.ai"
	DDAPIKeyUS            string // Datadog US (datadoghq.com)
	DDAppKeyUS            string
	DDAPIKeyEU            string // Datadog EU (datadoghq.eu)
	DDAppKeyEU            string

	// Azure Cost Management service principal: a client-credentials flow against AAD.
	AzureTenantID          string
	AzureClientID          string
	AzureClientSecret      string
	AzureManagementGroupID string // Optional. Defaults to tenant root MG (= tenant ID) for tenant-wide cost reporting.
	AzureBillingAccountID  string // Optional. EA enrollment number. When set, queries hit billing-account scope (preferred for EA tenants) and AzureManagementGroupID is ignored.

	// Databricks SQL warehouse — OAuth 2.0 machine-to-machine (service
	// principal) against the workspace token endpoint. The host is the
	// workspace URL; the warehouse ID selects the compute that runs queries.
	// With MODEL_PROVIDER=databricks the same principal signs model calls.
	DatabricksHost         string // Default workspace URL, e.g. "https://dbc-1234.cloud.databricks.com".
	DatabricksClientID     string // Service-principal OAuth client ID.
	DatabricksClientSecret string // Service-principal OAuth client secret.
	DatabricksWarehouseID  string // Default SQL warehouse ID that executes statements.
	// Comma-separated extra workspace URLs a single query may be redirected to
	// via databricks_query's host/warehouse_id arguments. Empty pins every
	// query to DatabricksHost.
	DatabricksAllowedHosts string

	// ClickHouse Cloud billing — HTTP Basic auth against the Cloud API
	// (https://api.clickhouse.cloud). The key ID/secret are generated in the
	// ClickHouse Cloud console; the organization ID selects which org the
	// usage-cost report covers.
	ClickHouseKeyID          string // Cloud API key ID (HTTP Basic username).
	ClickHouseKeySecret      string // Cloud API key secret (HTTP Basic password).
	ClickHouseOrganizationID string // Organization ID the report covers.

	// ClickHouse SQL — comma-separated http(s)://user:password@host:port/database URLs, one per server, each with a read-only user.
	ClickHouseQueryDSNs string

	// PostgreSQL — comma-separated postgres://user:password@host:port/database URLs, one per database, each with a read-only role.
	PostgresDSNs string

	// DatabasePolicy is the JSON document of internal/dbpolicy; DatabaseMaskingKey keys the hashes lookups and
	// configuration reads mask with, and without it neither is offered.
	DatabasePolicy     string
	DatabaseMaskingKey string

	// Freshworks suite (read-only). Each product authenticates differently and
	// is configured independently — a product with missing credentials is
	// simply not advertised. Freshdesk uses HTTP Basic (API key as username);
	// Freshchat uses a Bearer JWT; the CRM uses a `Token token=<key>` header.
	FreshdeskDomain     string // Freshdesk host, e.g. "acme.freshdesk.com".
	FreshdeskAPIKey     string // Freshdesk API key (HTTP Basic username).
	FreshchatURL        string // Freshchat API base incl. /v2, e.g. "https://acme-123.freshchat.com/v2".
	FreshchatAPIToken   string // Freshchat API token (Bearer JWT).
	FreshworksCRMDomain string // Freshworks CRM host, e.g. "acme.myfreshworks.com".
	FreshworksCRMAPIKey string // Freshworks CRM API key.

	// Document360 knowledge base (read-only) — a scoped API key against the
	// v3 customer API. The project is discovered when the key sees exactly
	// one; the region selects the API host.
	Document360APIKey    string // Scoped API key (d360_sk_…), sent as X-API-Key.
	Document360ProjectID string // Optional. Project UUID; required only when the key sees several projects.
	Document360Region    string // Optional. API region: eu (default), us or ca.

	// Grafana (read-only) — a service-account token against one instance's HTTP API.
	GrafanaURL                 string // Instance URL, e.g. "https://acme.grafana.net".
	GrafanaServiceAccountToken string // Service-account token (glsa_…), sent as a Bearer token.

	FigmaAPIToken string   // Figma personal or plan access token, sent as X-Figma-Token.
	FigmaTeamIDs  []string // Optional. Team ids or links the folder tools list when a request names no team.

	// BrowserLoginPassword is the password the gateway signs code sessions' browsers in with; see Runtime.BrowserLoginUsername.
	BrowserLoginPassword string

	// DownloadCredentials holds one "host=username:password" per line, which the gateway sends to that download host; see Runtime.DownloadHosts.
	DownloadCredentials string

	// Google Drive / Sheets — a service-account key with the JWT-bearer grant
	// (arbetern is headless, so there is no interactive OAuth flow and no
	// domain-wide delegation; the account acts as itself).
	//
	// Scope comes from the Drive share itself: the connector discovers every
	// folder and shared drive that has been shared with the service account and
	// works across all of them, so granting access is a Drive share with no
	// config change. GoogleDriveFolderIDs is an OPTIONAL tightening — set it to
	// confine the connector to specific folders even when the account can see
	// more.
	GoogleCredentialsJSON string // Service-account key file, base64-encoded (or raw JSON).
	GoogleDriveFolderIDs  string // Optional. Comma-separated folder IDs to confine the connector to.
	GoogleScopes          string // Optional. Defaults to spreadsheets + drive.readonly.
}

// Config bundles every setting the app reads on startup.
type Config struct {
	Credentials
	Runtime Runtime

	Port           string
	UIAllowedCIDRs string
	// TrustedProxyCIDRs lists the peers whose X-Forwarded-For and
	// X-Auth-Request-Email headers are believed. Leave empty only where
	// nothing but a trusted proxy can reach the pod.
	TrustedProxyCIDRs string
	// TrustedProxySecret, when set, must also arrive in X-Arbetern-Proxy-Secret before those headers are believed.
	TrustedProxySecret string
	AppURL             string

	// AWSRegion controls where Cost Explorer SigV4 calls are signed. Empty
	// falls back to the aws package default (us-east-1, where the CE
	// endpoint lives). Cost Explorer and Athena use the AWS_INTEGRATION_*
	// keys when they are set; S3 and everything else use the standard AWS SDK
	// chain — env vars (AWS_ACCESS_KEY_ID + AWS_SECRET_ACCESS_KEY), a shared
	// profile (AWS_PROFILE), or EKS IRSA (AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN).
	AWSRegion  string
	AWSEnabled bool // set true when AWS credentials appear present (enables the cost-explorer tools).

	// AWSIntegration* sign Cost Explorer and Athena; the S3 tools, state bucket and vector index keep the default chain.
	AWSIntegrationAccessKeyID     string
	AWSIntegrationSecretAccessKey string
	AWSIntegrationSessionToken    string

	// BedrockRegion is apart from AWSRegion because the embedding model is not offered in every region.
	BedrockRegion string

	// Sovereign-cloud overrides for Azure Cost Management; the public-cloud endpoints when unset.
	AzureAuthorityHost  string
	AzureManagementHost string

	// StateBackendARN names the S3 bucket, and optional key prefix, that holds
	// every piece of service state: arn:aws:s3:::bucket[/prefix],
	// s3://bucket[/prefix] or bucket[/prefix]. Set from S3_BACKEND_ARN.
	StateBackendARN string

	// VectorsIndexARN is an optional S3 Vectors index that turns the per-user
	// context into a semantic memory. EmbeddingModel produces its vectors;
	// EmbeddingDimensions must match the index and defaults per model.
	VectorsIndexARN     string
	EmbeddingModel      string
	EmbeddingDimensions int

	// MCPAllowedEnv names the environment variables an MCP connector header
	// may expand, on top of the always-available MCP_* namespace.
	MCPAllowedEnv []string

	// GitOps sync: when WorkflowsGitOpsRepo is set, arbetern reconciles
	// workflow JSON descriptors from a remote GitHub repo into the local
	// registry. See docs/WORKFLOWS_GITOPS.md.
	WorkflowsGitOpsOwner    string
	WorkflowsGitOpsRepo     string        // required to enable
	WorkflowsGitOpsBranch   string        // empty == repo default branch
	WorkflowsGitOpsBasePath string        // defaults to "arbetern/workflows"
	WorkflowsGitOpsInterval time.Duration // defaults to 5m, minimum 30s
	WorkflowsGitOpsPrune    bool

	// GitOps sync: same model as workflows, but for dashboards. The base
	// path defaults to "arbetern/dashboards".
	DashboardsGitOpsOwner    string
	DashboardsGitOpsRepo     string
	DashboardsGitOpsBranch   string
	DashboardsGitOpsBasePath string
	DashboardsGitOpsInterval time.Duration
	DashboardsGitOpsPrune    bool

	// ProjectsEnabled turns on projects: standing goals that sessions pursue unattended.
	ProjectsEnabled bool
}

// GitHubAppConfigured returns true when arbetern authenticates to GitHub as a GitHub App.
func (c *Config) GitHubAppConfigured() bool {
	return c.GitHubAppID != "" && strings.TrimSpace(c.GitHubAppPrivateKey) != ""
}

// GitHubConfigured returns true when a GitHub App or a token gives arbetern GitHub access.
func (c *Config) GitHubConfigured() bool {
	return c.GitHubAppConfigured() || c.GitHubToken != ""
}

// GitHubAppInstallation returns the configured installation ID, or 0 to use the App's only installation.
func (c *Config) GitHubAppInstallation() int64 {
	n, _ := strconv.ParseInt(c.GitHubAppInstallationID, 10, 64)
	return n
}

// AtlassianConfigured returns true when Atlassian credentials are present.
// Supports both Basic Auth (email + API token) and OAuth 2.0 (client ID + secret).
func (c *Config) AtlassianConfigured() bool {
	if c.AtlassianURL == "" {
		return false
	}
	return (c.AtlassianEmail != "" && c.AtlassianAPIToken != "") || (c.AtlassianClientID != "" && c.AtlassianClientSecret != "")
}

// AtlassianUseOAuth returns true when OAuth 2.0 client credentials are configured.
func (c *Config) AtlassianUseOAuth() bool {
	return c.AtlassianClientID != "" && c.AtlassianClientSecret != ""
}

// SalesforceConfigured returns true when Salesforce consumer credentials are present.
func (c *Config) SalesforceConfigured() bool {
	return c.SFConsumerKey != "" && c.SFConsumerSecret != ""
}

// ChorusConfigured returns true when a Chorus API token is present.
func (c *Config) ChorusConfigured() bool {
	return c.ChorusAPIToken != ""
}

// DatadogConfigured returns true when at least one Datadog site (US or EU) has credentials.
func (c *Config) DatadogConfigured() bool {
	return c.DatadogUSConfigured() || c.DatadogEUConfigured()
}

// DatadogUSConfigured returns true when US Datadog credentials are present.
func (c *Config) DatadogUSConfigured() bool {
	return c.DDAPIKeyUS != "" && c.DDAppKeyUS != ""
}

// DatadogEUConfigured returns true when EU Datadog credentials are present.
func (c *Config) DatadogEUConfigured() bool {
	return c.DDAPIKeyEU != "" && c.DDAppKeyEU != ""
}

// AWSConfigured returns true when at least one of the canonical AWS
// credential sources appears to be set. This is a hint to the integration
// wiring only; the aws package still does a real STS-style probe on
// NewClient, so a "yes" here does not guarantee working credentials.
func (c *Config) AWSConfigured() bool {
	return c.AWSEnabled
}

// AzureCostConfigured returns true when the Azure service-principal
// values required for Cost Management calls (tenant, client, secret) are
// present. AzureManagementGroupID is optional and defaults to the tenant
// root management group; sovereign-cloud host overrides are also optional.
func (c *Config) AzureCostConfigured() bool {
	return c.AzureTenantID != "" && c.AzureClientID != "" &&
		c.AzureClientSecret != ""
}

// DatabricksConfigured returns true when the Databricks workspace host and the
// service-principal OAuth credentials are present. DatabricksWarehouseID is
// optional: when it is unset the client picks a warehouse the principal can use
// in whichever workspace a query targets. The first real query is still the
// authoritative health check.
func (c *Config) DatabricksConfigured() bool {
	return c.DatabricksHost != "" && c.DatabricksClientID != "" &&
		c.DatabricksClientSecret != ""
}

// DatabricksAllowedHostList splits DatabricksAllowedHosts into individual
// workspace URLs, dropping blanks. The client validates each before use.
func (c *Config) DatabricksAllowedHostList() []string {
	var out []string
	for _, h := range strings.Split(c.DatabricksAllowedHosts, ",") {
		if h = strings.TrimSpace(h); h != "" {
			out = append(out, h)
		}
	}
	return out
}

// ClickHouseConfigured returns true when the ClickHouse Cloud API key ID, key
// secret and organization ID are all present. The first real request is the
// authoritative health check.
func (c *Config) ClickHouseConfigured() bool {
	return c.ClickHouseKeyID != "" && c.ClickHouseKeySecret != "" &&
		c.ClickHouseOrganizationID != ""
}

// ClickHouseQueryConfigured returns true when a ClickHouse SQL connection URL is set.
func (c *Config) ClickHouseQueryConfigured() bool {
	return strings.TrimSpace(c.ClickHouseQueryDSNs) != ""
}

// PostgresConfigured returns true when a PostgreSQL connection URL is set.
func (c *Config) PostgresConfigured() bool {
	return strings.TrimSpace(c.PostgresDSNs) != ""
}

// FreshdeskConfigured returns true when the Freshdesk domain and API key are
// both present.
func (c *Config) FreshdeskConfigured() bool {
	return c.FreshdeskDomain != "" && c.FreshdeskAPIKey != ""
}

// FreshchatConfigured returns true when the Freshchat URL and token are both
// present.
func (c *Config) FreshchatConfigured() bool {
	return c.FreshchatURL != "" && c.FreshchatAPIToken != ""
}

// FreshworksCRMConfigured returns true when the Freshworks CRM domain and API
// key are both present.
func (c *Config) FreshworksCRMConfigured() bool {
	return c.FreshworksCRMDomain != "" && c.FreshworksCRMAPIKey != ""
}

// FreshworksConfigured returns true when at least one Freshworks product
// (Freshdesk, Freshchat, or CRM) has its credentials present.
func (c *Config) FreshworksConfigured() bool {
	return c.FreshdeskConfigured() || c.FreshchatConfigured() || c.FreshworksCRMConfigured()
}

// Document360Configured returns true when the API key is present. The project
// ID and region are optional; the first real request is the authoritative
// health check.
func (c *Config) Document360Configured() bool {
	return strings.TrimSpace(c.Document360APIKey) != ""
}

// GrafanaConfigured returns true when both the instance URL and the token are present.
func (c *Config) GrafanaConfigured() bool {
	return strings.TrimSpace(c.GrafanaURL) != "" && strings.TrimSpace(c.GrafanaServiceAccountToken) != ""
}

// FigmaConfigured returns true when the access token is present.
func (c *Config) FigmaConfigured() bool {
	return strings.TrimSpace(c.FigmaAPIToken) != ""
}

// GoogleConfigured returns true when the service-account key is present. The
// folder IDs are optional: with none set, the connector adopts whatever has been
// shared with the service account, which is the intended way to run it. The
// first real Drive call is the authoritative health check.
func (c *Config) GoogleConfigured() bool {
	return strings.TrimSpace(c.GoogleCredentialsJSON) != ""
}

func Load() (*Config, error) {
	cfg := &Config{
		Credentials: Credentials{
			SlackBotToken:          os.Getenv("SLACK_BOT_TOKEN"),
			SlackAppToken:          os.Getenv("SLACK_APP_TOKEN"),
			GitHubToken:            os.Getenv("GITHUB_TOKEN"),
			AnthropicAPIKey:        strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")),
			BedrockAPIKey:          os.Getenv("AWS_BEARER_TOKEN_BEDROCK"),
			AtlassianURL:           os.Getenv("ATLASSIAN_URL"),
			AtlassianEmail:         os.Getenv("ATLASSIAN_EMAIL"),
			AtlassianAPIToken:      os.Getenv("ATLASSIAN_API_TOKEN"),
			AtlassianClientID:      os.Getenv("ATLASSIAN_CLIENT_ID"),
			AtlassianClientSecret:  os.Getenv("ATLASSIAN_CLIENT_SECRET"),
			JiraProject:            os.Getenv("JIRA_PROJECT"),
			NVDAPIKey:              os.Getenv("NVD_API_KEY"),
			SFConsumerKey:          os.Getenv("SF_CONSUMER_KEY"),
			SFConsumerSecret:       os.Getenv("SF_CONSUMER_SECRET"),
			SFLoginURL:             os.Getenv("SF_LOGIN_URL"),
			ChorusAPIToken:         os.Getenv("CHORUS_API_TOKEN"),
			ChorusBaseURL:          os.Getenv("CHORUS_BASE_URL"),
			DDAPIKeyUS:             os.Getenv("DD_API_KEY_US"),
			DDAppKeyUS:             os.Getenv("DD_APP_KEY_US"),
			DDAPIKeyEU:             os.Getenv("DD_API_KEY_EU"),
			DDAppKeyEU:             os.Getenv("DD_APP_KEY_EU"),
			AzureTenantID:          os.Getenv("AZURE_TENANT_ID"),
			AzureClientID:          os.Getenv("AZURE_CLIENT_ID"),
			AzureClientSecret:      os.Getenv("AZURE_CLIENT_SECRET"),
			AzureManagementGroupID: os.Getenv("AZURE_MANAGEMENT_GROUP_ID"),
			AzureBillingAccountID:  os.Getenv("AZURE_BILLING_ACCOUNT_ID"),
			DatabricksHost:         os.Getenv("DATABRICKS_HOST"),

			GitHubAppID:             strings.TrimSpace(os.Getenv("GITHUB_APP_ID")),
			GitHubAppInstallationID: strings.TrimSpace(os.Getenv("GITHUB_APP_INSTALLATION_ID")),
			GitHubAppPrivateKey:     os.Getenv("GITHUB_APP_PRIVATE_KEY"),

			ClickHouseQueryDSNs:    os.Getenv("CLICKHOUSE_QUERY_DSNS"),
			PostgresDSNs:           os.Getenv("POSTGRES_DSNS"),
			DatabasePolicy:         os.Getenv("DATABASE_POLICY"),
			DatabaseMaskingKey:     os.Getenv("DATABASE_MASKING_KEY"),
			DatabricksClientID:     os.Getenv("DATABRICKS_CLIENT_ID"),
			DatabricksClientSecret: os.Getenv("DATABRICKS_CLIENT_SECRET"),
			DatabricksWarehouseID:  os.Getenv("DATABRICKS_WAREHOUSE_ID"),
			DatabricksAllowedHosts: os.Getenv("DATABRICKS_ALLOWED_HOSTS"),

			ClickHouseKeyID:          os.Getenv("CLICKHOUSE_KEY_ID"),
			ClickHouseKeySecret:      os.Getenv("CLICKHOUSE_KEY_SECRET"),
			ClickHouseOrganizationID: os.Getenv("CLICKHOUSE_ORGANIZATION_ID"),

			FreshdeskDomain:     os.Getenv("FRESHDESK_DOMAIN"),
			FreshdeskAPIKey:     os.Getenv("FRESHDESK_API_KEY"),
			FreshchatURL:        os.Getenv("FRESHCHAT_URL"),
			FreshchatAPIToken:   os.Getenv("FRESHCHAT_API_TOKEN"),
			FreshworksCRMDomain: os.Getenv("FRESHWORKS_CRM_DOMAIN"),
			FreshworksCRMAPIKey: os.Getenv("FRESHWORKS_CRM_API_KEY"),

			Document360APIKey:    os.Getenv("DOCUMENT360_API_KEY"),
			Document360ProjectID: os.Getenv("DOCUMENT360_PROJECT_ID"),
			Document360Region:    os.Getenv("DOCUMENT360_REGION"),

			GrafanaURL:                 os.Getenv("GRAFANA_URL"),
			GrafanaServiceAccountToken: os.Getenv("GRAFANA_SERVICE_ACCOUNT_TOKEN"),

			FigmaAPIToken: os.Getenv("FIGMA_API_TOKEN"),
			FigmaTeamIDs:  splitList(os.Getenv("FIGMA_TEAM_IDS")),

			BrowserLoginPassword: os.Getenv("BROWSER_LOGIN_PASSWORD"),
			DownloadCredentials:  os.Getenv("DOWNLOAD_CREDENTIALS"),

			GoogleCredentialsJSON: os.Getenv("GOOGLE_CREDENTIALS_JSON"),
			GoogleDriveFolderIDs:  os.Getenv("GOOGLE_DRIVE_FOLDER_IDS"),
			GoogleScopes:          os.Getenv("GOOGLE_SCOPES"),
		},

		Port:               os.Getenv("PORT"),
		UIAllowedCIDRs:     os.Getenv("UI_ALLOWED_CIDRS"),
		TrustedProxyCIDRs:  os.Getenv("TRUSTED_PROXY_CIDRS"),
		TrustedProxySecret: strings.TrimSpace(os.Getenv("TRUSTED_PROXY_SECRET")),
		AppURL:             os.Getenv("APP_URL"),
		AWSRegion:          os.Getenv("AWS_REGION"),
		BedrockRegion:      strings.TrimSpace(os.Getenv("BEDROCK_REGION")),

		AWSIntegrationAccessKeyID:     strings.TrimSpace(os.Getenv("AWS_INTEGRATION_ACCESS_KEY_ID")),
		AWSIntegrationSecretAccessKey: strings.TrimSpace(os.Getenv("AWS_INTEGRATION_SECRET_ACCESS_KEY")),
		AWSIntegrationSessionToken:    strings.TrimSpace(os.Getenv("AWS_INTEGRATION_SESSION_TOKEN")),
		AzureAuthorityHost:            os.Getenv("AZURE_AUTHORITY_HOST"),
		AzureManagementHost:           os.Getenv("AZURE_MANAGEMENT_HOST"),
		StateBackendARN:               strings.TrimSpace(os.Getenv("S3_BACKEND_ARN")),
		VectorsIndexARN:               strings.TrimSpace(os.Getenv("S3_VECTORS_INDEX_ARN")),
		EmbeddingModel:                strings.TrimSpace(os.Getenv("EMBEDDING_MODEL")),
		MCPAllowedEnv:                 splitList(os.Getenv("MCP_ALLOWED_ENV")),

		WorkflowsGitOpsOwner:    os.Getenv("WORKFLOWS_GITOPS_OWNER"),
		WorkflowsGitOpsRepo:     os.Getenv("WORKFLOWS_GITOPS_REPO"),
		WorkflowsGitOpsBranch:   os.Getenv("WORKFLOWS_GITOPS_BRANCH"),
		WorkflowsGitOpsBasePath: os.Getenv("WORKFLOWS_GITOPS_BASE_PATH"),
		WorkflowsGitOpsPrune:    strings.EqualFold(strings.TrimSpace(os.Getenv("WORKFLOWS_GITOPS_PRUNE")), "true"),

		DashboardsGitOpsOwner:    os.Getenv("DASHBOARDS_GITOPS_OWNER"),
		DashboardsGitOpsRepo:     os.Getenv("DASHBOARDS_GITOPS_REPO"),
		DashboardsGitOpsBranch:   os.Getenv("DASHBOARDS_GITOPS_BRANCH"),
		DashboardsGitOpsBasePath: os.Getenv("DASHBOARDS_GITOPS_BASE_PATH"),
		DashboardsGitOpsPrune:    strings.EqualFold(strings.TrimSpace(os.Getenv("DASHBOARDS_GITOPS_PRUNE")), "true"),

		ProjectsEnabled: strings.EqualFold(strings.TrimSpace(os.Getenv("PROJECTS_ENABLED")), "true"),
	}
	if s := strings.TrimSpace(os.Getenv("WORKFLOWS_GITOPS_INTERVAL")); s != "" {
		if d, err := time.ParseDuration(s); err == nil {
			cfg.WorkflowsGitOpsInterval = d
		} else {
			return nil, fmt.Errorf("invalid WORKFLOWS_GITOPS_INTERVAL %q: %w", s, err)
		}
	}
	if s := strings.TrimSpace(os.Getenv("DASHBOARDS_GITOPS_INTERVAL")); s != "" {
		if d, err := time.ParseDuration(s); err == nil {
			cfg.DashboardsGitOpsInterval = d
		} else {
			return nil, fmt.Errorf("invalid DASHBOARDS_GITOPS_INTERVAL %q: %w", s, err)
		}
	}
	// AWS credentials can arrive via several standard channels. We set
	// AWSEnabled when any of them is present; the real credential probe
	// happens in aws.NewClient.
	cfg.AWSEnabled = cfg.AWSIntegrationAccessKeyID != "" ||
		os.Getenv("AWS_ACCESS_KEY_ID") != "" ||
		os.Getenv("AWS_PROFILE") != "" ||
		os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE") != "" ||
		os.Getenv("AWS_ROLE_ARN") != "" ||
		os.Getenv("AWS_SHARED_CREDENTIALS_FILE") != ""

	if cfg.SlackBotToken == "" {
		return nil, fmt.Errorf("SLACK_BOT_TOKEN is required")
	}
	if cfg.StateBackendARN == "" {
		return nil, fmt.Errorf("S3_BACKEND_ARN is required")
	}
	if s := strings.TrimSpace(os.Getenv("EMBEDDING_DIMENSIONS")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid EMBEDDING_DIMENSIONS %q: must be a positive integer", s)
		}
		cfg.EmbeddingDimensions = n
	}

	if err := cfg.validateGitHubApp(); err != nil {
		return nil, err
	}
	if cfg.Port == "" {
		cfg.Port = defaultPort
	}
	var err error
	if cfg.Runtime, err = loadRuntime(); err != nil {
		return nil, err
	}
	if err := cfg.validateRuntime(); err != nil {
		return nil, err
	}
	if cfg.ProjectsEnabled && !cfg.GitHubConfigured() {
		return nil, fmt.Errorf("PROJECTS_ENABLED needs GitHub access (GITHUB_APP_ID and GITHUB_APP_PRIVATE_KEY, or GITHUB_TOKEN): projects open pull requests")
	}

	return cfg, nil
}

func (c *Config) validateGitHubApp() error {
	switch {
	case c.GitHubAppID == "" && strings.TrimSpace(c.GitHubAppPrivateKey) == "" && c.GitHubAppInstallationID == "":
		return nil
	case !c.GitHubAppConfigured():
		return fmt.Errorf("GITHUB_APP_ID and GITHUB_APP_PRIVATE_KEY must be set together")
	case c.GitHubAppInstallationID != "" && c.GitHubAppInstallation() <= 0:
		return fmt.Errorf("invalid GITHUB_APP_INSTALLATION_ID %q: must be a positive integer", c.GitHubAppInstallationID)
	}
	return nil
}

// splitList splits a comma-separated value into its trimmed, non-empty items.
func splitList(v string) []string {
	var out []string
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
