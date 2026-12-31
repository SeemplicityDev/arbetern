package commands

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/workflows"
)

// IntegrationPlatform is the integration id of the tools that act on arbetern itself.
const IntegrationPlatform = "arbetern"

// IntegrationWeb is the integration id of fetching public URLs; a fetch can carry what a session read in its address, so it is granted like any other.
const IntegrationWeb = "web"

// DefaultToolTimeout bounds a tool call that has no deadline of its own.
const DefaultToolTimeout = 60 * time.Second

const (
	// chainedToolTimeout covers tools that make several requests in a row, or whose client waits a minute or more on one request or on a rate limit.
	chainedToolTimeout    = 2 * time.Minute
	uploadToolTimeout     = 5 * time.Minute
	athenaToolTimeout     = 4 * time.Minute
	databricksToolTimeout = 5 * time.Minute
)

// ToolPolicy says which integration a tool calls, whether it changes anything, whether a person confirms it first, and how long it may run.
type ToolPolicy struct {
	Integration string
	Write       bool
	Confirm     bool
	Timeout     time.Duration
}

func reads(integration string) ToolPolicy {
	return ToolPolicy{Integration: integration, Timeout: DefaultToolTimeout}
}

func writes(integration string) ToolPolicy {
	return ToolPolicy{Integration: integration, Write: true, Timeout: DefaultToolTimeout}
}

func (p ToolPolicy) confirmed() ToolPolicy {
	p.Confirm = true
	return p
}

func (p ToolPolicy) within(d time.Duration) ToolPolicy {
	p.Timeout = d
	return p
}

var toolPolicies = map[string]ToolPolicy{
	ToolListOrgRepos:           reads(integrationGitHub),
	ToolListUserRepos:          reads(integrationGitHub),
	ToolListRepoTeams:          reads(integrationGitHub),
	ToolListRepoTeamsBulk:      reads(integrationGitHub).within(chainedToolTimeout),
	ToolGetFilesBulk:           reads(integrationGitHub).within(chainedToolTimeout),
	ToolGetFileContent:         reads(integrationGitHub),
	ToolGetRepoDefaultBranch:   reads(integrationGitHub),
	ToolGetAuthenticatedUser:   reads(integrationGitHub),
	ToolResolveOwner:           reads(integrationGitHub),
	ToolSearchFiles:            reads(integrationGitHub),
	ToolListDirectory:          reads(integrationGitHub),
	ToolCommitFiles:            writes(integrationGitHub).within(chainedToolTimeout),
	ToolModifyFile:             writes(integrationGitHub).within(chainedToolTimeout),
	ToolCreateFile:             writes(integrationGitHub).within(chainedToolTimeout),
	ToolDeleteFile:             writes(integrationGitHub).within(chainedToolTimeout),
	ToolMoveFile:               writes(integrationGitHub).within(chainedToolTimeout),
	ToolRegexReplaceFile:       writes(integrationGitHub).within(chainedToolTimeout),
	ToolGetPullRequest:         reads(integrationGitHub).within(chainedToolTimeout),
	ToolGetPullRequestComments: reads(integrationGitHub),
	ToolListPullRequests:       reads(integrationGitHub),
	ToolSearchPullRequests:     reads(integrationGitHub),
	ToolFindOpenPullRequests:   reads(integrationGitHub).within(chainedToolTimeout),
	ToolListCommits:            reads(integrationGitHub),
	ToolGetCommit:              reads(integrationGitHub),
	ToolSearchCode:             reads(integrationGitHub),
	ToolSearchCodeOrg:          reads(integrationGitHub).within(chainedToolTimeout),
	ToolGetWorkflowRun:         reads(integrationGitHub).within(chainedToolTimeout),
	ToolRerunFailedJobs:        writes(integrationGitHub),
	ToolRerunWorkflow:          writes(integrationGitHub).confirmed(),
	ToolClosePullRequest:       writes(integrationGitHub).confirmed().within(chainedToolTimeout),
	ToolDeleteBranch:           writes(integrationGitHub).confirmed().within(chainedToolTimeout),
	ToolOpenPullRequest:        writes(integrationGitHub).within(chainedToolTimeout),
	ToolCommentOnPullRequest:   writes(integrationGitHub),
	ToolReplyToReviewComment:   writes(integrationGitHub),
	ToolResolveReviewThreads:   writes(integrationGitHub).within(chainedToolTimeout),
	ToolUpdatePullRequest:      writes(integrationGitHub),

	ToolFetchChannelContext:       reads(integrationSlack),
	ToolReplyInThread:             writes(integrationSlack).within(uploadToolTimeout),
	ToolPostSlackMessage:          writes(integrationSlack).within(uploadToolTimeout),
	ToolSlackConversationsHistory: reads(integrationSlack),
	ToolSlackConversationsReplies: reads(integrationSlack),
	ToolUploadSnippet:             writes(integrationSlack).within(chainedToolTimeout),
	ToolUploadAggregateCSV:        writes(integrationSlack).within(chainedToolTimeout),
	ToolFetchThreadContext:        reads(integrationSlack),
	ToolGetSlackUserInfo:          reads(integrationSlack),
	ToolLookupSlackUser:           reads(integrationSlack),

	ToolLookupCVE: reads(integrationNVD).within(chainedToolTimeout),
	ToolSearchCVE: reads(integrationNVD).within(chainedToolTimeout),

	ToolPyPIRelease: reads(integrationPyPI).within(chainedToolTimeout),

	ToolSalesforceQuery:    reads(integrationSalesforce),
	ToolSalesforceDescribe: reads(integrationSalesforce),

	ToolChorusListConversations:        reads(integrationChorus),
	ToolChorusGetConversation:          reads(integrationChorus),
	ToolChorusCreateSalesQualification: writes(integrationChorus),
	ToolChorusGetSalesQualification:    reads(integrationChorus),
	ToolChorusWritebackCRM:             writes(integrationChorus),

	ToolCreateJiraTicket:       writes(integrationAtlassian).within(uploadToolTimeout),
	ToolListJiraProjects:       reads(integrationAtlassian),
	ToolSearchJiraIssues:       reads(integrationAtlassian),
	ToolGetJiraIssue:           reads(integrationAtlassian),
	ToolGetJiraLabelAuthor:     reads(integrationAtlassian),
	ToolUpdateJiraIssue:        writes(integrationAtlassian),
	ToolTransitionJiraIssue:    writes(integrationAtlassian).within(chainedToolTimeout),
	ToolAssignJiraActiveSprint: writes(integrationAtlassian).within(chainedToolTimeout),
	ToolAssignJiraNextSprint:   writes(integrationAtlassian).within(chainedToolTimeout),
	ToolAssignJiraTeam:         writes(integrationAtlassian).within(chainedToolTimeout),
	ToolAddJiraComment:         writes(integrationAtlassian).within(uploadToolTimeout),
	ToolListJiraComments:       reads(integrationAtlassian),
	ToolGetJiraComment:         reads(integrationAtlassian),
	ToolLinkJiraIssues:         writes(integrationAtlassian),
	ToolResolveJiraUser:        reads(integrationAtlassian).within(chainedToolTimeout),
	ToolResolveJiraTeam:        reads(integrationAtlassian).within(chainedToolTimeout),
	ToolGetJiraDashboard:       reads(integrationAtlassian).within(chainedToolTimeout),
	ToolGetJiraFilter:          reads(integrationAtlassian).within(chainedToolTimeout),
	ToolSearchConfluencePages:  reads(integrationAtlassian),
	ToolGetConfluencePage:      reads(integrationAtlassian),
	ToolListConfluenceSpaces:   reads(integrationAtlassian),
	ToolCreateConfluencePage:   writes(integrationAtlassian).within(uploadToolTimeout),

	ToolDatadogSearchLogs:     reads(integrationDatadog).within(chainedToolTimeout),
	ToolDatadogLogsAggregate:  reads(integrationDatadog).within(chainedToolTimeout),
	ToolDatadogListMonitors:   reads(integrationDatadog),
	ToolDatadogGetMonitor:     reads(integrationDatadog),
	ToolDatadogListHosts:      reads(integrationDatadog),
	ToolDatadogGetDashboard:   reads(integrationDatadog),
	ToolDatadogListDashboards: reads(integrationDatadog),
	ToolDatadogQueryMetrics:   reads(integrationDatadog).within(chainedToolTimeout),
	ToolDatadogDBMTopQueries:  reads(integrationDatadog).within(chainedToolTimeout),
	ToolDatadogDBMSamples:     reads(integrationDatadog).within(chainedToolTimeout),
	ToolDatadogGetOnCall:      reads(integrationDatadog).within(chainedToolTimeout),
	ToolDatadogCreatePage:     writes(integrationDatadog),

	ToolAWSGetCostAndUsage:     reads(integrationAWS),
	ToolAWSGetCostForecast:     reads(integrationAWS),
	ToolAWSListDimensionValues: reads(integrationAWS),
	ToolAWSAthenaQuery:         reads(integrationAWS).within(athenaToolTimeout),
	ToolAWSS3GetObject:         reads(integrationAWS),
	ToolAWSS3ListObjects:       reads(integrationAWS),
	ToolAWSS3PutObject:         writes(integrationAWS).confirmed().within(uploadToolTimeout),
	ToolHTTPGet:                reads(IntegrationWeb),
	ToolAWSAthenaSchema:        reads(integrationAWS).within(chainedToolTimeout),
	ToolAWSAthenaCatalogs:      reads(integrationAWS),

	ToolAzureGetCostAndUsage:     reads(integrationAzure).within(chainedToolTimeout),
	ToolAzureGetCostForecast:     reads(integrationAzure).within(chainedToolTimeout),
	ToolAzureListDimensionValues: reads(integrationAzure).within(chainedToolTimeout),

	ToolDatabricksQuery:     reads(integrationDatabricks).within(databricksToolTimeout),
	ToolDatabricksSchema:    reads(integrationDatabricksData).within(databricksToolTimeout),
	ToolDatabricksAggregate: reads(integrationDatabricksData).within(databricksToolTimeout),

	ToolClickHouseUsageCost:   reads(integrationClickHouse).within(chainedToolTimeout),
	ToolClickHouseSchema:      reads(integrationClickHouse),
	ToolClickHouseAggregate:   reads(integrationClickHouse),
	ToolClickHouseLookup:      reads(integrationClickHouseLookup),
	ToolClickHouseSlowQueries: reads(integrationClickHouseDiagnose),
	ToolClickHouseEstimate:    reads(integrationClickHouseDiagnose),

	ToolPostgresSchema:    reads(integrationPostgres),
	ToolPostgresAggregate: reads(integrationPostgres),
	ToolPostgresLookup:    reads(integrationPostgresLookup),
	ToolPostgresConfig:    reads(integrationPostgresConfig),

	ToolFreshdeskListTickets:             reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshdeskGetTicket:               reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshdeskSearchTickets:           reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshdeskFindAgent:               reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshdeskListTicketFields:        reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshdeskAddNote:                 writes(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshdeskAddTags:                 writes(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshchatGetConversation:         reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshchatGetConversationMessages: reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshworksCRMSearch:              reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshworksCRMGetContact:          reads(integrationFreshworks).within(chainedToolTimeout),
	ToolFreshworksCRMGetDeal:             reads(integrationFreshworks).within(chainedToolTimeout),

	ToolDocument360ListWorkspaces: reads(integrationDocument360).within(chainedToolTimeout),
	ToolDocument360Search:         reads(integrationDocument360).within(chainedToolTimeout),
	ToolDocument360ListCategories: reads(integrationDocument360).within(chainedToolTimeout),
	ToolDocument360ListArticles:   reads(integrationDocument360).within(chainedToolTimeout),
	ToolDocument360GetArticle:     reads(integrationDocument360).within(chainedToolTimeout),

	ToolGrafanaSearchDashboards:         reads(integrationGrafana),
	ToolGrafanaSearchFolders:            reads(integrationGrafana),
	ToolGrafanaGetDashboardSummary:      reads(integrationGrafana),
	ToolGrafanaGetDashboardPanelQueries: reads(integrationGrafana),
	ToolGrafanaGetDashboardProperty:     reads(integrationGrafana),
	ToolGrafanaListDatasources:          reads(integrationGrafana),
	ToolGrafanaRunPanelQuery:            reads(integrationGrafana).within(chainedToolTimeout),
	ToolGrafanaGetAnnotations:           reads(integrationGrafana),
	ToolGrafanaGetSQLSchema:             reads(integrationGrafana).within(chainedToolTimeout),
	ToolGrafanaQuerySQL:                 reads(integrationGrafana).within(chainedToolTimeout),
	ToolGrafanaSearchLogs:               reads(integrationGrafana).within(chainedToolTimeout),
	ToolGrafanaQueryMetrics:             reads(integrationGrafana).within(chainedToolTimeout),
	ToolGrafanaSearchTraces:             reads(integrationGrafana).within(chainedToolTimeout),

	ToolFigmaGetFile:         reads(integrationFigma).within(chainedToolTimeout),
	ToolFigmaGetNodes:        reads(integrationFigma).within(chainedToolTimeout),
	ToolFigmaRenderNodes:     reads(integrationFigma).within(chainedToolTimeout),
	ToolFigmaGetComments:     reads(integrationFigma).within(chainedToolTimeout),
	ToolFigmaGetComponents:   reads(integrationFigma).within(chainedToolTimeout),
	ToolFigmaListFolders:     reads(integrationFigma).within(chainedToolTimeout),
	ToolFigmaListFolderFiles: reads(integrationFigma).within(chainedToolTimeout),

	ToolSheetsAppendRow:  writes(integrationGoogle).within(chainedToolTimeout),
	ToolSheetsReadRange:  reads(integrationGoogle).within(chainedToolTimeout),
	ToolSheetsGetInfo:    reads(integrationGoogle).within(chainedToolTimeout),
	ToolDriveFindFile:    reads(integrationGoogle).within(chainedToolTimeout),
	ToolDriveListFolders: reads(integrationGoogle).within(chainedToolTimeout),
	ToolDriveReadFile:    reads(integrationGoogle).within(chainedToolTimeout),
	ToolDriveCopyFile:    writes(integrationGoogle).within(chainedToolTimeout),

	ToolListWorkflows:   reads(IntegrationPlatform),
	ToolFindWorkflow:    reads(IntegrationPlatform),
	ToolCreateDashboard: writes(IntegrationPlatform),
	ToolFindDashboard:   reads(IntegrationPlatform),
	ToolListDashboards:  reads(IntegrationPlatform),
	ToolDeleteDashboard: writes(IntegrationPlatform).confirmed(),

	ToolReadPlatformGuide: reads(IntegrationPlatform),

	ToolFindSessions: reads(IntegrationPlatform).within(chainedToolTimeout),
	ToolReadSession:  reads(IntegrationPlatform).within(chainedToolTimeout),
}

// PolicyFor returns the policy of a built-in tool a session may be offered.
func PolicyFor(name string) (ToolPolicy, bool) {
	p, ok := toolPolicies[name]
	return p, ok
}

// ConnectorPolicy is the policy of an MCP connector's tool: a read when its server marks it read-only, otherwise a write a person confirms.
func ConnectorPolicy(connectorID string, readOnly bool) ToolPolicy {
	if readOnly {
		return reads(mcp.IntegrationPrefix + connectorID)
	}
	return writes(mcp.IntegrationPrefix + connectorID).confirmed()
}

// Requirement is one integration a call reaches, because of its arguments, beyond the one its policy names.
type Requirement struct {
	Integration string
	Write       bool
}

const integrationUnknown = "unknown"

var dashboardSourceIntegration = map[string]string{
	"jira_search":               integrationAtlassian,
	"confluence_search":         integrationAtlassian,
	"salesforce_query":          integrationSalesforce,
	"chorus_list_conversations": integrationChorus,
	"datadog_search_logs":       integrationDatadog,
	"datadog_list_monitors":     integrationDatadog,
	"datadog_query_metrics":     integrationDatadog,
	"github_list_prs":           integrationGitHub,
}

// Requirements lists what a call needs besides its own policy; arguments it cannot classify need the integration "unknown", which nobody holds.
func Requirements(name, args string) []Requirement {
	if name == ToolUploadAggregateCSV {
		var parsed struct {
			S3Bucket string `json:"s3_bucket"`
			S3Key    string `json:"s3_key"`
		}
		if err := json.Unmarshal([]byte(args), &parsed); err != nil {
			return []Requirement{{Integration: integrationUnknown}}
		}
		if strings.TrimSpace(parsed.S3Bucket)+strings.TrimSpace(parsed.S3Key) != "" {
			return []Requirement{{Integration: integrationAWS, Write: true}}
		}
		return nil
	}
	if name != ToolCreateDashboard {
		return nil
	}
	var parsed struct {
		Sources []dashboards.DataSource `json:"sources"`
	}
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		return []Requirement{{Integration: integrationUnknown}}
	}
	seen := map[string]bool{}
	var out []Requirement
	for _, source := range parsed.Sources {
		integration, ok := dashboardSourceIntegration[source.Type]
		if !ok {
			integration = integrationUnknown
		}
		if !seen[integration] {
			seen[integration] = true
			out = append(out, Requirement{Integration: integration})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Integration < out[j].Integration })
	return out
}

// CallResources is what a call reaches that its argument names do not say.
type CallResources struct {
	Channel string
	// ItemSource and Item name the item of a workflow item source the call changes.
	ItemSource, Item string
}

type slackPostArgs struct {
	ChannelID   string          `json:"channel_id"`
	Text        string          `json:"text"`
	ThreadTS    string          `json:"thread_ts"`
	Blocks      json.RawMessage `json:"blocks"`
	Attachments []string        `json:"attachments"`
}

// SlackPostTarget reads the channel and thread a post_slack_message call names.
func SlackPostTarget(args string) (channel, threadTS string, ok bool) {
	a, errMsg := parseToolArgs[slackPostArgs](args)
	return strings.TrimSpace(a.ChannelID), strings.TrimSpace(a.ThreadTS), errMsg == ""
}

// itemArgs names, per tool that changes one item of a workflow item source, that source and the argument naming the item.
var itemArgs = map[string]struct{ source, arg string }{
	ToolFreshdeskAddNote: {workflows.ItemsFreshdesk, "ticket_id"},
	ToolFreshdeskAddTags: {workflows.ItemsFreshdesk, "ticket_id"},
}

// Resources reads what a call reaches out of arguments that do not say it by name: the Slack channel inside a link, or
// the item a tool changes; ok false means they cannot be read, so nobody can say what the call reaches.
func Resources(name, args string) (CallResources, bool) {
	if a, ok := itemArgs[name]; ok {
		id, ok := argText(args, a.arg)
		return CallResources{ItemSource: a.source, Item: id}, ok
	}
	if name != ToolFetchThreadContext {
		return CallResources{}, true
	}
	var parsed struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		return CallResources{}, false
	}
	channel, _, err := ParseSlackThreadURL(parsed.URL)
	if err != nil {
		return CallResources{}, false
	}
	return CallResources{Channel: channel}, true
}
