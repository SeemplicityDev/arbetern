package commands

// Tool name identifiers.
//
// Each tool's wire name (the string the model sees and calls) is declared here
// EXACTLY ONCE as a typed constant, then referenced everywhere else:
//   - the tool definitions and the dispatch switch in the file of its integration (Name: …, case …)
//   - the policy map toolPolicies and the console's catalogue map toolIntegration
//
// This makes the names behave like a compile-checked enum: a typo becomes a
// build error instead of a tool that silently cannot be called.
const (
	// GitHub.
	ToolListOrgRepos           = "list_org_repos"
	ToolListUserRepos          = "list_user_repos"
	ToolListRepoTeams          = "list_repo_teams"
	ToolListRepoTeamsBulk      = "list_repo_teams_bulk"
	ToolGetFilesBulk           = "get_files_bulk"
	ToolGetFileContent         = "get_file_content"
	ToolGetRepoDefaultBranch   = "get_repo_default_branch"
	ToolGetAuthenticatedUser   = "get_authenticated_user"
	ToolResolveOwner           = "resolve_owner"
	ToolSearchFiles            = "search_files"
	ToolListDirectory          = "list_directory"
	ToolCommitFiles            = "commit_files"
	ToolModifyFile             = "modify_file"
	ToolCreateFile             = "create_file"
	ToolDeleteFile             = "delete_file"
	ToolMoveFile               = "move_file"
	ToolRegexReplaceFile       = "regex_replace_file"
	ToolGetPullRequest         = "get_pull_request"
	ToolGetPullRequestComments = "get_pull_request_comments"
	ToolListPullRequests       = "list_pull_requests"
	ToolSearchPullRequests     = "search_pull_requests"
	ToolFindOpenPullRequests   = "find_open_pull_requests"
	ToolListCommits            = "list_commits"
	ToolGetCommit              = "get_commit"
	ToolSearchCode             = "search_code"
	ToolSearchCodeOrg          = "search_code_org"
	ToolGetWorkflowRun         = "get_workflow_run"
	ToolRerunFailedJobs        = "rerun_failed_jobs"
	ToolRerunWorkflow          = "rerun_workflow"
	ToolClosePullRequest       = "close_pull_request"
	ToolDeleteBranch           = "delete_branch"
	ToolOpenPullRequest        = "open_pull_request"
	ToolCommentOnPullRequest   = "comment_on_pull_request"
	ToolReplyToReviewComment   = "reply_to_review_comment"
	ToolResolveReviewThreads   = "resolve_review_threads"
	ToolUpdatePullRequest      = "update_pull_request"

	// Slack.
	ToolFetchChannelContext       = "fetch_channel_context"
	ToolReplyInThread             = "reply_in_thread"
	ToolPostSlackMessage          = "post_slack_message"
	ToolSlackConversationsHistory = "slack_conversations_history"
	ToolSlackConversationsReplies = "slack_conversations_replies"
	ToolUploadSnippet             = "upload_snippet"
	ToolUploadAggregateCSV        = "upload_aggregate_csv"
	ToolFetchThreadContext        = "fetch_thread_context"
	ToolGetSlackUserInfo          = "get_slack_user_info"
	ToolLookupSlackUser           = "lookup_slack_user"

	// NVD.
	ToolLookupCVE = "lookup_cve"
	ToolSearchCVE = "search_cve"

	ToolPyPIRelease = "pypi_release"

	// Salesforce.
	ToolSalesforceQuery    = "salesforce_query"
	ToolSalesforceDescribe = "salesforce_describe"

	// Chorus.
	ToolChorusListConversations        = "chorus_list_conversations"
	ToolChorusGetConversation          = "chorus_get_conversation"
	ToolChorusCreateSalesQualification = "chorus_create_sales_qualification"
	ToolChorusGetSalesQualification    = "chorus_get_sales_qualification"
	ToolChorusWritebackCRM             = "chorus_writeback_crm"

	// Atlassian (Jira + Confluence, shared client).
	ToolCreateJiraTicket       = "create_jira_ticket"
	ToolListJiraProjects       = "list_jira_projects"
	ToolSearchJiraIssues       = "search_jira_issues"
	ToolGetJiraIssue           = "get_jira_issue"
	ToolGetJiraLabelAuthor     = "get_jira_label_author"
	ToolUpdateJiraIssue        = "update_jira_issue"
	ToolTransitionJiraIssue    = "transition_jira_issue"
	ToolAssignJiraActiveSprint = "assign_jira_active_sprint"
	ToolAssignJiraNextSprint   = "assign_jira_next_sprint"
	ToolAssignJiraTeam         = "assign_jira_team"
	ToolAddJiraComment         = "add_jira_comment"
	ToolListJiraComments       = "list_jira_comments"
	ToolGetJiraComment         = "get_jira_comment"
	ToolLinkJiraIssues         = "link_jira_issues"
	ToolResolveJiraUser        = "resolve_jira_user"
	ToolResolveJiraTeam        = "resolve_jira_team"
	ToolGetJiraDashboard       = "get_jira_dashboard"
	ToolGetJiraFilter          = "get_jira_filter"
	ToolSearchConfluencePages  = "search_confluence_pages"
	ToolGetConfluencePage      = "get_confluence_page"
	ToolListConfluenceSpaces   = "list_confluence_spaces"
	ToolCreateConfluencePage   = "create_confluence_page"

	// Datadog.
	ToolDatadogSearchLogs     = "datadog_search_logs"
	ToolDatadogLogsAggregate  = "datadog_logs_aggregate"
	ToolDatadogListMonitors   = "datadog_list_monitors"
	ToolDatadogGetMonitor     = "datadog_get_monitor"
	ToolDatadogListHosts      = "datadog_list_hosts"
	ToolDatadogGetDashboard   = "datadog_get_dashboard"
	ToolDatadogListDashboards = "datadog_list_dashboards"
	ToolDatadogQueryMetrics   = "datadog_query_metrics"
	ToolDatadogDBMTopQueries  = "datadog_dbm_top_queries"
	ToolDatadogDBMSamples     = "datadog_dbm_samples"
	ToolDatadogGetOnCall      = "datadog_get_on_call"
	ToolDatadogCreatePage     = "datadog_create_page"

	// AWS.
	ToolAWSGetCostAndUsage     = "aws_get_cost_and_usage"
	ToolAWSGetCostForecast     = "aws_get_cost_forecast"
	ToolAWSListDimensionValues = "aws_list_dimension_values"
	ToolAWSS3PutObject         = "aws_s3_put_object"
	ToolAWSS3GetObject         = "aws_s3_get_object"
	ToolAWSS3ListObjects       = "aws_s3_list_objects"
	ToolAWSAthenaQuery         = "aws_athena_query"
	ToolAWSAthenaSchema        = "aws_athena_schema"
	ToolAWSAthenaCatalogs      = "aws_athena_catalogs"

	// Azure.
	ToolAzureGetCostAndUsage     = "azure_get_cost_and_usage"
	ToolAzureGetCostForecast     = "azure_get_cost_forecast"
	ToolAzureListDimensionValues = "azure_list_dimension_values"

	// Databricks.
	ToolDatabricksQuery     = "databricks_query"
	ToolDatabricksSchema    = "databricks_schema"
	ToolDatabricksAggregate = "databricks_aggregate"

	// ClickHouse.
	ToolClickHouseUsageCost   = "clickhouse_usage_cost"
	ToolClickHouseSchema      = "clickhouse_schema"
	ToolClickHouseAggregate   = "clickhouse_aggregate"
	ToolClickHouseLookup      = "clickhouse_lookup"
	ToolClickHouseSlowQueries = "clickhouse_slow_queries"
	ToolClickHouseEstimate    = "clickhouse_estimate"

	// PostgreSQL.
	ToolPostgresSchema    = "postgres_schema"
	ToolPostgresAggregate = "postgres_aggregate"
	ToolPostgresLookup    = "postgres_lookup"
	ToolPostgresConfig    = "postgres_config"

	// Freshworks (Freshdesk / Freshchat / CRM).
	ToolFreshdeskListTickets             = "freshdesk_list_tickets"
	ToolFreshdeskGetTicket               = "freshdesk_get_ticket"
	ToolFreshdeskSearchTickets           = "freshdesk_search_tickets"
	ToolFreshdeskFindAgent               = "freshdesk_find_agent"
	ToolFreshdeskListTicketFields        = "freshdesk_list_ticket_fields"
	ToolFreshdeskAddNote                 = "freshdesk_add_note"
	ToolFreshdeskAddTags                 = "freshdesk_add_tags"
	ToolFreshchatGetConversation         = "freshchat_get_conversation"
	ToolFreshchatGetConversationMessages = "freshchat_get_conversation_messages"
	ToolFreshworksCRMSearch              = "freshworks_crm_search"
	ToolFreshworksCRMGetContact          = "freshworks_crm_get_contact"
	ToolFreshworksCRMGetDeal             = "freshworks_crm_get_deal"

	// Document360 (knowledge base, read-only).
	ToolDocument360ListWorkspaces = "document360_list_workspaces"
	ToolDocument360Search         = "document360_search"
	ToolDocument360ListCategories = "document360_list_categories"
	ToolDocument360ListArticles   = "document360_list_articles"
	ToolDocument360GetArticle     = "document360_get_article"

	// Grafana (read-only).
	ToolGrafanaSearchDashboards         = "grafana_search_dashboards"
	ToolGrafanaSearchFolders            = "grafana_search_folders"
	ToolGrafanaGetDashboardSummary      = "grafana_get_dashboard_summary"
	ToolGrafanaGetDashboardPanelQueries = "grafana_get_dashboard_panel_queries"
	ToolGrafanaGetDashboardProperty     = "grafana_get_dashboard_property"
	ToolGrafanaListDatasources          = "grafana_list_datasources"
	ToolGrafanaRunPanelQuery            = "grafana_run_panel_query"
	ToolGrafanaGetAnnotations           = "grafana_get_annotations"
	ToolGrafanaGetSQLSchema             = "grafana_get_sql_schema"
	ToolGrafanaQuerySQL                 = "grafana_query_sql"
	ToolGrafanaSearchLogs               = "grafana_search_logs"
	ToolGrafanaQueryMetrics             = "grafana_query_metrics"
	ToolGrafanaSearchTraces             = "grafana_search_traces"

	// Figma (read-only).
	ToolFigmaGetFile         = "figma_get_file"
	ToolFigmaGetNodes        = "figma_get_nodes"
	ToolFigmaRenderNodes     = "figma_render_nodes"
	ToolFigmaGetComments     = "figma_get_comments"
	ToolFigmaGetComponents   = "figma_get_components"
	ToolFigmaListFolders     = "figma_list_folders"
	ToolFigmaListFolderFiles = "figma_list_folder_files"

	// Google Drive / Sheets.
	ToolSheetsAppendRow  = "sheets_append_row"
	ToolSheetsReadRange  = "sheets_read_range"
	ToolSheetsGetInfo    = "sheets_get_spreadsheet_info"
	ToolDriveFindFile    = "drive_find_file"
	ToolDriveListFolders = "drive_list_folders"
	ToolDriveReadFile    = "drive_read_file"
	ToolDriveCopyFile    = "drive_copy_file"

	// Universal utility (no integration card).
	ToolHTTPGet = "http_get"

	// Workflows and dashboards.
	ToolListWorkflows   = "list_workflows"
	ToolFindWorkflow    = "find_workflow"
	ToolCreateDashboard = "create_dashboard"
	ToolFindDashboard   = "find_dashboard"
	ToolListDashboards  = "list_dashboards"
	ToolDeleteDashboard = "delete_dashboard"

	// arbetern's own guides.
	ToolReadPlatformGuide = "read_platform_guide"

	// arbetern's own sessions.
	ToolFindSessions = "find_sessions"
	ToolReadSession  = "read_session"
)

// toolIntegration maps a tool to the integration card that lists it in the console.
// What a caller may reach is decided by toolPolicies, not here.
var toolIntegration = map[string]string{
	// GitHub.
	ToolListOrgRepos:           integrationGitHub,
	ToolListUserRepos:          integrationGitHub,
	ToolListRepoTeams:          integrationGitHub,
	ToolListRepoTeamsBulk:      integrationGitHub,
	ToolGetFilesBulk:           integrationGitHub,
	ToolGetFileContent:         integrationGitHub,
	ToolGetRepoDefaultBranch:   integrationGitHub,
	ToolGetAuthenticatedUser:   integrationGitHub,
	ToolResolveOwner:           integrationGitHub,
	ToolSearchFiles:            integrationGitHub,
	ToolListDirectory:          integrationGitHub,
	ToolCommitFiles:            integrationGitHub,
	ToolModifyFile:             integrationGitHub,
	ToolCreateFile:             integrationGitHub,
	ToolDeleteFile:             integrationGitHub,
	ToolMoveFile:               integrationGitHub,
	ToolRegexReplaceFile:       integrationGitHub,
	ToolGetPullRequest:         integrationGitHub,
	ToolGetPullRequestComments: integrationGitHub,
	ToolListPullRequests:       integrationGitHub,
	ToolListCommits:            integrationGitHub,
	ToolGetCommit:              integrationGitHub,
	ToolSearchPullRequests:     integrationGitHub,
	ToolFindOpenPullRequests:   integrationGitHub,
	ToolSearchCode:             integrationGitHub,
	ToolSearchCodeOrg:          integrationGitHub,
	ToolGetWorkflowRun:         integrationGitHub,
	ToolRerunFailedJobs:        integrationGitHub,
	ToolRerunWorkflow:          integrationGitHub,
	ToolClosePullRequest:       integrationGitHub,
	ToolDeleteBranch:           integrationGitHub,
	ToolOpenPullRequest:        integrationGitHub,
	ToolCommentOnPullRequest:   integrationGitHub,
	ToolReplyToReviewComment:   integrationGitHub,
	ToolResolveReviewThreads:   integrationGitHub,
	ToolUpdatePullRequest:      integrationGitHub,

	// Slack.
	ToolFetchChannelContext:       integrationSlack,
	ToolReplyInThread:             integrationSlack,
	ToolPostSlackMessage:          integrationSlack,
	ToolSlackConversationsHistory: integrationSlack,
	ToolSlackConversationsReplies: integrationSlack,
	ToolUploadSnippet:             integrationSlack,
	ToolUploadAggregateCSV:        integrationSlack,
	ToolFetchThreadContext:        integrationSlack,
	ToolGetSlackUserInfo:          integrationSlack,
	ToolLookupSlackUser:           integrationSlack,

	// NVD.
	ToolLookupCVE: integrationNVD,
	ToolSearchCVE: integrationNVD,

	ToolPyPIRelease: integrationPyPI,

	// Salesforce.
	ToolSalesforceQuery:    integrationSalesforce,
	ToolSalesforceDescribe: integrationSalesforce,

	// Chorus.
	ToolChorusListConversations:        integrationChorus,
	ToolChorusGetConversation:          integrationChorus,
	ToolChorusCreateSalesQualification: integrationChorus,
	ToolChorusGetSalesQualification:    integrationChorus,
	ToolChorusWritebackCRM:             integrationChorus,

	// Atlassian (Jira + Confluence).
	ToolCreateJiraTicket:       integrationAtlassian,
	ToolListJiraProjects:       integrationAtlassian,
	ToolSearchJiraIssues:       integrationAtlassian,
	ToolGetJiraIssue:           integrationAtlassian,
	ToolGetJiraLabelAuthor:     integrationAtlassian,
	ToolUpdateJiraIssue:        integrationAtlassian,
	ToolTransitionJiraIssue:    integrationAtlassian,
	ToolAssignJiraActiveSprint: integrationAtlassian,
	ToolAssignJiraNextSprint:   integrationAtlassian,
	ToolAssignJiraTeam:         integrationAtlassian,
	ToolAddJiraComment:         integrationAtlassian,
	ToolListJiraComments:       integrationAtlassian,
	ToolGetJiraComment:         integrationAtlassian,
	ToolLinkJiraIssues:         integrationAtlassian,
	ToolResolveJiraUser:        integrationAtlassian,
	ToolResolveJiraTeam:        integrationAtlassian,
	ToolGetJiraDashboard:       integrationAtlassian,
	ToolGetJiraFilter:          integrationAtlassian,
	ToolSearchConfluencePages:  integrationAtlassian,
	ToolGetConfluencePage:      integrationAtlassian,
	ToolListConfluenceSpaces:   integrationAtlassian,
	ToolCreateConfluencePage:   integrationAtlassian,

	// Datadog.
	ToolDatadogSearchLogs:     integrationDatadog,
	ToolDatadogLogsAggregate:  integrationDatadog,
	ToolDatadogListMonitors:   integrationDatadog,
	ToolDatadogGetMonitor:     integrationDatadog,
	ToolDatadogListHosts:      integrationDatadog,
	ToolDatadogGetDashboard:   integrationDatadog,
	ToolDatadogListDashboards: integrationDatadog,
	ToolDatadogQueryMetrics:   integrationDatadog,
	ToolDatadogDBMTopQueries:  integrationDatadog,
	ToolDatadogDBMSamples:     integrationDatadog,
	ToolDatadogGetOnCall:      integrationDatadog,
	ToolDatadogCreatePage:     integrationDatadog,

	// AWS.
	ToolAWSGetCostAndUsage:     integrationAWS,
	ToolAWSGetCostForecast:     integrationAWS,
	ToolAWSListDimensionValues: integrationAWS,
	ToolAWSS3PutObject:         integrationAWS,
	ToolAWSS3GetObject:         integrationAWS,
	ToolAWSS3ListObjects:       integrationAWS,
	ToolAWSAthenaQuery:         integrationAWS,
	ToolAWSAthenaSchema:        integrationAWS,
	ToolAWSAthenaCatalogs:      integrationAWS,

	// Azure.
	ToolAzureGetCostAndUsage:     integrationAzure,
	ToolAzureGetCostForecast:     integrationAzure,
	ToolAzureListDimensionValues: integrationAzure,

	// Databricks: any read-only SQL, and what the data workspaces return under its own grant.
	ToolDatabricksQuery:     integrationDatabricks,
	ToolDatabricksSchema:    integrationDatabricksData,
	ToolDatabricksAggregate: integrationDatabricksData,

	// ClickHouse: Cloud usage cost, and each kind of SQL read under its own grant.
	ToolClickHouseUsageCost:   integrationClickHouse,
	ToolClickHouseSchema:      integrationClickHouse,
	ToolClickHouseAggregate:   integrationClickHouse,
	ToolClickHouseLookup:      integrationClickHouseLookup,
	ToolClickHouseSlowQueries: integrationClickHouseDiagnose,
	ToolClickHouseEstimate:    integrationClickHouseDiagnose,

	// PostgreSQL: each kind of read under its own grant.
	ToolPostgresSchema:    integrationPostgres,
	ToolPostgresAggregate: integrationPostgres,
	ToolPostgresLookup:    integrationPostgresLookup,
	ToolPostgresConfig:    integrationPostgresConfig,

	// Freshworks (Freshdesk / Freshchat / CRM).
	ToolFreshdeskListTickets:             integrationFreshworks,
	ToolFreshdeskGetTicket:               integrationFreshworks,
	ToolFreshdeskSearchTickets:           integrationFreshworks,
	ToolFreshdeskFindAgent:               integrationFreshworks,
	ToolFreshdeskListTicketFields:        integrationFreshworks,
	ToolFreshdeskAddNote:                 integrationFreshworks,
	ToolFreshdeskAddTags:                 integrationFreshworks,
	ToolFreshchatGetConversation:         integrationFreshworks,
	ToolFreshchatGetConversationMessages: integrationFreshworks,
	ToolFreshworksCRMSearch:              integrationFreshworks,
	ToolFreshworksCRMGetContact:          integrationFreshworks,
	ToolFreshworksCRMGetDeal:             integrationFreshworks,

	// Document360 (knowledge base, read-only).
	ToolDocument360ListWorkspaces: integrationDocument360,
	ToolDocument360Search:         integrationDocument360,
	ToolDocument360ListCategories: integrationDocument360,
	ToolDocument360ListArticles:   integrationDocument360,
	ToolDocument360GetArticle:     integrationDocument360,

	// Grafana (read-only).
	ToolGrafanaSearchDashboards:         integrationGrafana,
	ToolGrafanaSearchFolders:            integrationGrafana,
	ToolGrafanaGetDashboardSummary:      integrationGrafana,
	ToolGrafanaGetDashboardPanelQueries: integrationGrafana,
	ToolGrafanaGetDashboardProperty:     integrationGrafana,
	ToolGrafanaListDatasources:          integrationGrafana,
	ToolGrafanaRunPanelQuery:            integrationGrafana,
	ToolGrafanaGetAnnotations:           integrationGrafana,
	ToolGrafanaGetSQLSchema:             integrationGrafana,
	ToolGrafanaQuerySQL:                 integrationGrafana,
	ToolGrafanaSearchLogs:               integrationGrafana,
	ToolGrafanaQueryMetrics:             integrationGrafana,
	ToolGrafanaSearchTraces:             integrationGrafana,

	// Figma (read-only).
	ToolFigmaGetFile:         integrationFigma,
	ToolFigmaGetNodes:        integrationFigma,
	ToolFigmaRenderNodes:     integrationFigma,
	ToolFigmaGetComments:     integrationFigma,
	ToolFigmaGetComponents:   integrationFigma,
	ToolFigmaListFolders:     integrationFigma,
	ToolFigmaListFolderFiles: integrationFigma,

	// Google Drive / Sheets.
	ToolSheetsAppendRow:  integrationGoogle,
	ToolSheetsReadRange:  integrationGoogle,
	ToolSheetsGetInfo:    integrationGoogle,
	ToolDriveFindFile:    integrationGoogle,
	ToolDriveListFolders: integrationGoogle,
	ToolDriveReadFile:    integrationGoogle,
	ToolDriveCopyFile:    integrationGoogle,
}
