package api

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/dbpolicy"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

func hasConfigTables(cfg *config.Config) bool {
	p, err := dbpolicy.Load(cfg.DatabasePolicy)
	return err == nil && p.HasConfigTables()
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
		logger.Warn("the GitHub App's permissions could not be read", logs.ErrAttr(err))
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

// refresh queries each configured integration's API for live permissions.
func (in *Integrations) refresh(cfg *config.Config, slackClient *slack.Client, clients commands.Clients) {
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
		if names := clients.Databricks.Connections(); len(names) > 0 {
			activeDB["Data workspaces"] = strings.Join(names, ", ")
			dbPerms = append(dbPerms, permission{Scope: "databricks-data", Description: "Schemas, tables and aggregates of the data workspaces: every output column an aggregate or a GROUP BY key", Required: false, Granted: new(clients.Databricks.DataReady())})
		}
		if waiting := clients.Databricks.NotConnected(); len(waiting) > 0 {
			activeDB["Not connected yet"] = strings.Join(waiting, ", ")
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

	in.mu.Lock()
	in.cards = result
	in.mu.Unlock()
	logger.Info("integration permissions refreshed")
}
