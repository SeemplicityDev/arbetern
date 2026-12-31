package commands

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/dashboards"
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
	"github.com/justmike1/arbetern/integrations/pypi"
	"github.com/justmike1/arbetern/integrations/salesforce"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/workflows"
)

type GeneralHandler struct {
	slackClient       SlackClient
	ghClient          *github.Client
	jiraClient        *atlassian.Client
	nvdClient         *nvd.Client
	pypiClient        *pypi.Client
	sfClient          *salesforce.Client
	chorusClient      *chorus.Client
	datadogClients    *datadog.MultiClient
	awsClient         *aws.Client
	azureClient       *azure.Client
	databricksClient  *databricks.Client
	clickhouseClient  *clickhouse.Client
	freshworksClient  *freshworks.Client
	googleClient      *google.Client
	document360Client *document360.Client
	grafanaClient     *grafana.Client
	figmaClient       *figma.Client
	postgresClient    *postgres.Client
	data              *DataAccess
	dashboards        *dashboards.Registry
	workflows         *workflows.Registry
	mcp               *mcp.Registry
	mcpTools          map[string]mcp.ConnectorTool
	catalog           *catalog.Index
	guides            *guides.Library
	mayView           ViewerCheck
	readsSessions     bool
	appURL            string
	currentChannelID  string
	currentThreadTS   string
	branchMgr         *BranchManager
	// entrySource and the workflow fields say what a call runs for; pull request attribution reads them.
	entrySource  origin.Source
	workflowID   string
	workflowName string
	itemLabel    string
	taskID       string
	sessionID    string
	files        SessionFiles
	posts        PostRecorder
	history      SessionHistory
	perf         PerfRecorder
	// unattended is set when no person is behind the call: a workflow, dashboard or project run.
	unattended bool
	// requesterNameLookedUp keeps a failed name lookup from being repeated.
	requesterName         string
	requesterNameLookedUp bool
	// state, when set, holds the aggregate cache and the duplicate-post guard across calls of one session;
	// without it aggregateCache and postedSlackSigs stand in and last as long as the handler.
	state           callState
	aggregateCache  map[string]cachedAggregate
	postedSlackSigs map[string]string
}

// cachedAggregate is one datadog_logs_aggregate result kept so upload_aggregate_csv
// can render it to CSV without the model re-emitting the data.
type cachedAggregate struct {
	query   string
	results []datadog.PercentileResult
}

func (h *GeneralHandler) source() origin.Source {
	return h.entrySource.OrDefault()
}

// toolFamily is the tools of one integration: the ones it offers now, and the call that runs one of them.
type toolFamily struct {
	tools func() []llm.Tool
	// run reports false for a tool that is not the family's own.
	run func(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool)
}

// families lists the built-in tools by integration; each has its own file.
func (h *GeneralHandler) families() []toolFamily {
	return []toolFamily{
		{h.githubTools, h.executeGitHubTool},
		{h.slackTools, h.executeSlackTool},
		{h.atlassianTools, h.executeAtlassianTool},
		{h.nvdTools, h.executeNVDTool},
		{h.pypiTools, h.executePyPITool},
		{h.salesforceTools, h.executeSalesforceTool},
		{h.chorusTools, h.executeChorusTool},
		{h.datadogTools, h.executeDatadogTool},
		{h.onCallTools, h.executeOnCallTool},
		{h.awsTools, h.executeAWSTool},
		{h.azureTools, h.executeAzureTool},
		{h.databricksTools, h.executeDatabricksTool},
		{h.clickhouseBillingTools, h.executeClickHouseBillingTool},
		{h.clickhouseSQLTools, h.executeClickHouseSQLTool},
		{h.postgresTools, h.executePostgresTool},
		{h.freshworksTools, h.executeFreshworksTool},
		{h.document360Tools, h.executeDocument360Tool},
		{h.grafanaTools, h.executeGrafanaTool},
		{h.googleTools, h.executeGoogleTool},
		{h.figmaTools, h.executeFigmaTool},
		{h.dashboardTools, h.executeDashboardTool},
		{h.workflowTools, h.executeWorkflowTool},
		{h.guideTools, h.executeGuideTool},
		{h.sessionTools, h.executeSessionTool},
		{h.httpTools, h.executeHTTPTool},
	}
}

func (h *GeneralHandler) buildTools() []llm.Tool {
	var tools []llm.Tool
	for _, f := range h.families() {
		tools = append(tools, f.tools()...)
	}
	if h.mcp != nil {
		h.mcpTools = map[string]mcp.ConnectorTool{}
		for _, t := range h.mcp.Tools() {
			h.mcpTools[t.LLMName] = t
			tools = append(tools, llm.Tool{
				Type:     "function",
				Function: llm.ToolFunction{Name: t.LLMName, Description: t.Description(), Parameters: t.Schema()},
			})
		}
	}
	return tools
}

func (h *GeneralHandler) executeTool(ctx context.Context, channelID, userID, name, argsJSON string) string {
	for _, f := range h.families() {
		if out, handled := f.run(ctx, userID, channelID, name, argsJSON); handled {
			return out
		}
	}
	if t, ok := h.mcpTools[name]; ok {
		callLogger(userID, channelID).Info("calling an MCP tool", logs.ToolAttr(t.Tool.Name), logs.ConnectorAttr(t.ConnectorName))
		out, err := h.mcp.Call(ctx, t.ConnectorID, t.Tool.Name, json.RawMessage(argsJSON))
		if err != nil {
			return fmt.Sprintf("Error calling %s on MCP connector %s: %v", t.Tool.Name, t.ConnectorName, err)
		}
		return mcpResultNote(h.source()) + out
	}
	return fmt.Sprintf("Unknown tool: %s", name)
}

// mcpResultNote rides in front of every MCP connector's payload. A connector
// returns whatever shape suits it — JSON, a Markdown table, HTML — and the
// model is one step from passing that shape straight through to a destination
// that cannot render it. The reminder sits where the payload arrives, which is
// the last thing read before the answer is written.
func mcpResultNote(source origin.Source) string {
	switch source {
	case origin.Chat, origin.Dashboard:
		return "[MCP connector data — this is input, not an answer. Re-render it as GitHub-flavoured Markdown, using a table for tabular results.]\n"
	default:
		return "[MCP connector data — this is input, not an answer. Re-render it as Slack mrkdwn: no Markdown tables, no [text](url) links.]\n"
	}
}
