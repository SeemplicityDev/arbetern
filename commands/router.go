package commands

import (
	"context"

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
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/workflows"
)

// Clients are the integrations the tools reach; a nil one leaves its tools out.
type Clients struct {
	Slack       SlackClient
	GitHub      *github.Client
	Jira        *atlassian.Client
	NVD         *nvd.Client
	Salesforce  *salesforce.Client
	Chorus      *chorus.Client
	Datadog     *datadog.MultiClient
	AWS         *aws.Client
	Azure       *azure.Client
	Databricks  *databricks.Client
	ClickHouse  *clickhouse.Client
	Freshworks  *freshworks.Client
	Google      *google.Client
	Document360 *document360.Client
	Grafana     *grafana.Client
	Figma       *figma.Client
	Postgres    *postgres.Client
}

// Router holds what the tools run against: the integration clients and the registries some tools manage.
type Router struct {
	c          Clients
	pypiClient *pypi.Client
	dashboards *dashboards.Registry
	workflows  *workflows.Registry
	mcp        *mcp.Registry
	catalog    *catalog.Index
	guides     *guides.Library
	appURL     string
	perf       PerfRecorder
	volatile   *volatileStore
	data       *DataAccess
	mayView    ViewerCheck
	sessions   bool
}

// ViewerCheck reports whether the person with the Slack id, empty when nobody is behind a call, is one of an item's viewers.
type ViewerCheck func(ctx context.Context, person string, viewers []string) bool

// NewRouter returns a router over the given clients; appURL is the console's address, used in links.
func NewRouter(c Clients, appURL string) *Router {
	return &Router{c: c, pypiClient: pypi.NewClient(), appURL: appURL, volatile: newVolatileStore()}
}

// SetRegistries lets the dashboard and workflow tools manage those registries.
func (r *Router) SetRegistries(d *dashboards.Registry, w *workflows.Registry) {
	r.dashboards, r.workflows = d, w
}

// SetMCP adds the tools of the registered MCP connectors.
func (r *Router) SetMCP(reg *mcp.Registry) { r.mcp = reg }

// SetPerf records how long tool calls take.
func (r *Router) SetPerf(p PerfRecorder) { r.perf = p }

// SetDataAccess gives the database tools their data policy, guards, masking key and lookup budget.
func (r *Router) SetDataAccess(d *DataAccess) { r.data = d }

// SetCatalog gives the tools search by meaning over workflows and dashboards.
func (r *Router) SetCatalog(c *catalog.Index) { r.catalog = c }

// SetGuides gives sessions arbetern's own guides to read.
func (r *Router) SetGuides(l *guides.Library) { r.guides = l }

// OfferSessions adds the tools that find and read arbetern's own sessions; each call brings the SessionHistory they read through.
func (r *Router) OfferSessions() { r.sessions = true }

// SetViewerCheck lets the dashboard tools show a dashboard that names viewers to those viewers; without it they show it to nobody.
func (r *Router) SetViewerCheck(c ViewerCheck) { r.mayView = c }

func (r *Router) newGeneralHandler() *GeneralHandler {
	return &GeneralHandler{
		slackClient:       r.c.Slack,
		ghClient:          r.c.GitHub,
		jiraClient:        r.c.Jira,
		nvdClient:         r.c.NVD,
		pypiClient:        r.pypiClient,
		sfClient:          r.c.Salesforce,
		chorusClient:      r.c.Chorus,
		datadogClients:    r.c.Datadog,
		awsClient:         r.c.AWS,
		azureClient:       r.c.Azure,
		databricksClient:  r.c.Databricks,
		clickhouseClient:  r.c.ClickHouse,
		freshworksClient:  r.c.Freshworks,
		document360Client: r.c.Document360,
		grafanaClient:     r.c.Grafana,
		figmaClient:       r.c.Figma,
		postgresClient:    r.c.Postgres,
		googleClient:      r.c.Google,
		dashboards:        r.dashboards,
		workflows:         r.workflows,
		mcp:               r.mcp,
		catalog:           r.catalog,
		guides:            r.guides,
		appURL:            r.appURL,
		entrySource:       origin.Slack,
		perf:              r.perf,
		data:              r.data,
		mayView:           r.mayView,
		readsSessions:     r.sessions,
	}
}
