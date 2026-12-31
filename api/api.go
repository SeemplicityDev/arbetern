// Package api is the console's API: who a request comes from and what it may do, every route under /api/, and the
// reference that describes them.
package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/backend"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/inbox"
	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/apidoc"
	"github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/internal/vectors"
	"github.com/justmike1/arbetern/live"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/mcpgateway"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/preferences"
	"github.com/justmike1/arbetern/projects"
	"github.com/justmike1/arbetern/pullstats"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/skills"
	"github.com/justmike1/arbetern/subscriptions"
	"github.com/justmike1/arbetern/workflows"
)

// Options is what the API is made of; GitHub, Jira and Projects are nil where the deployment has none.
type Options struct {
	Config *config.Config
	State  *store.Backend
	Slack  *slack.Client
	GitHub *github.Client
	Jira   *atlassian.Client

	Access    *access.Engine
	Audit     *access.Audit
	Directory *slack.Directory
	Sessions  *sessions.Controller
	Entry     *entry.Entry
	Models    *llm.Roster
	Toolbox   *commands.Toolbox
	// Browser and Downloads report whether code sessions have a browser and downloads, which the access policy then governs.
	Browser   bool
	Downloads bool

	Integrations *Integrations
	Workflows    *workflows.Registry
	Dashboards   *dashboards.Registry
	Projects     *projects.Registry
	Skills       *skills.Registry
	Connectors   *mcp.Registry
	Catalog      *catalog.Index
	GitOps       GitOps
	UserContext  *commands.UserContextStore
	// UserName is the name to show for a Slack user, "" while it is not known.
	UserName func(id string) string
	// Subscriptions are the plans people connected; nil where the deployment offers none.
	Subscriptions *subscriptions.Registry
	// Gateway answers people's own MCP clients; nil where the deployment has none.
	Gateway *mcpgateway.Gateway
	Billing *billing.Store
	Metrics *metrics.Store
	Pulls   *pullstats.Store
	// Console serves the console's files, which a signed-in device reads through the API.
	Console http.Handler
}

// GitOps is the syncer of each kind, nil for a kind that is not synced from git.
type GitOps struct {
	Workflows, Dashboards, Projects, Skills *gitopssync.Syncer
}

// API serves everything under /api/.
type API struct {
	o         Options
	access    *access.Engine
	audit     *access.Audit
	directory *slack.Directory
	ctrl      *sessions.Controller
	entry     *entry.Entry
	models    *llm.Roster
	toolbox   *commands.Toolbox
	state     *backend.View
	activity  activity

	sessionLists *dayCache[[]sessions.Summary]
	auditDays    *dayCache[[]access.Entry]
	organization *ttlcache.Cache[*commands.OrganizationContext]
	about        *ttlcache.Cache[*commands.OrganizationAbout]

	// rooms serve the live streams of sessions, inbox holds each person's notices, joins dedupes the join audit.
	rooms *live.Rooms
	inbox *inbox.Store
	joins joinLog

	preferences *preferences.Store

	// shareDM tells a person in Slack that a session was shared with them; nil when that is off.
	shareDM func(slackID string, s *sessions.Session, by access.Principal)
	desktop struct {
		minVersion              string
		refreshIdle, refreshMax time.Duration
		attempts                attemptLimiter
	}
	browser   bool
	downloads bool
}

// slackText escapes what Slack reads as markup in text that is not ours.
var slackText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// New returns the API and has it follow the console's sessions, so people get their notices.
func New(o Options) *API {
	rc := o.Config.Runtime
	a := &API{
		o: o, access: o.Access, audit: o.Audit, directory: o.Directory, ctrl: o.Sessions, entry: o.Entry, models: o.Models, toolbox: o.Toolbox,
		browser: o.Browser, downloads: o.Downloads, inbox: inbox.New(o.State), preferences: preferences.New(o.State),
		rooms: live.NewRooms(o.Sessions, o.State, live.Config{}),
	}
	a.desktop.minVersion, a.desktop.refreshIdle, a.desktop.refreshMax = rc.DesktopMinVersion, rc.DesktopRefreshIdle, rc.DesktopRefreshMax
	a.state = backend.New(o.State, a.hasRole(access.RoleStateViewer))
	a.activity = a.newActivity()
	a.watchConsole()
	if appURL := strings.TrimRight(o.Config.AppURL, "/"); rc.SessionsShareDM && appURL != "" {
		a.shareDM = func(slackID string, s *sessions.Session, by access.Principal) {
			safego.Go("share: tell in Slack", func() {
				text := fmt.Sprintf("%s shared a session with you: *%s*\n<%s/ui/session/%s|Open it in the console>",
					slackText.Replace(cmp.Or(by.Name, by.Email, "Someone")), slackText.Replace(cmp.Or(s.Title, "untitled")), appURL, s.ID)
				if _, err := o.Slack.PostMessage(slackID, text); err != nil {
					logger.Warn("a person was not told about a shared session", logs.UserAttr(slackID), logs.ErrAttr(err))
				}
			})
		}
	}
	o.Pulls.SetNameResolver(a.originName)
	return a
}

// SetVectorIndex gives the State page the vector index once it is open.
func (a *API) SetVectorIndex(index *vectors.Index) { a.state.SetIndex(index) }

// Close ends the live streams, which would hold a shutdown open.
func (a *API) Close() { a.rooms.Close() }

// Handler is every route under /api/, behind the gate.
func (a *API) Handler() http.Handler {
	mux := apidoc.NewMux()
	a.registerRoutes(mux)
	a.registerDesktop(mux, a.o.Console)
	mux.HandleFunc("GET /api/openapi.json", serveOpenAPI(mux, a.o.Config.ProjectsEnabled))
	mux.HandleFunc("GET /api/me/context", a.handleContext)
	mux.HandleFunc("/api/settings", a.handleSettings)
	mux.HandleFunc("/api/integrations", a.handleIntegrations)
	a.registerActivity(mux)
	a.state.RegisterRoutes(mux)

	a.o.Dashboards.RegisterRoutes(mux, a.startGate(access.RoleDashboardAdmin, func(label, id string) (string, bool) {
		d, ok := a.o.Dashboards.Get(label, id)
		if !ok {
			return "", false
		}
		return d.ServiceName(), true
	}), a.callerMayView)
	a.o.Workflows.RegisterRoutes(mux, a.startGate(access.RoleWorkflowAdmin, func(label, id string) (string, bool) {
		w, ok := a.o.Workflows.Get(label, id)
		if !ok {
			return "", false
		}
		return w.ServiceName(), true
	}), a.actor)
	a.o.Billing.RegisterRoutes(mux)
	a.o.Metrics.RegisterRoutes(mux)
	a.o.Pulls.RegisterRoutes(mux)
	a.o.Skills.RegisterRoutes(mux, a.actor)
	a.o.Connectors.RegisterRoutes(mux, a.actor)
	if a.o.Projects != nil {
		a.o.Projects.RegisterRoutes(mux, a.RequireRole(access.RoleProjectAdmin), a.actor)
	} else {
		projects.RegisterDisabledRoutes(mux)
	}

	a.registerGitOps(mux, "workflows", access.RoleWorkflowAdmin, a.o.GitOps.Workflows)
	a.registerGitOps(mux, "dashboards", access.RoleDashboardAdmin, a.o.GitOps.Dashboards)
	if a.o.Projects != nil {
		a.registerGitOps(mux, "projects", access.RoleProjectAdmin, a.o.GitOps.Projects)
	}
	a.registerGitOps(mux, "skills", access.RoleSkillAdmin, a.o.GitOps.Skills)
	a.registerSearch(mux)
	checkCatalog(mux)

	shared := map[string]func(context.Context) error{
		"workflows": a.o.Workflows.CatchUp, "dashboards": a.o.Dashboards.CatchUp, "skills": a.o.Skills.CatchUp, "mcp": a.o.Connectors.CatchUp,
		"access": a.access.CatchUp, "me": a.access.Refresh, "context": a.contextCatchUp,
	}
	if a.o.Projects != nil {
		shared["projects"] = a.o.Projects.CatchUp
	}
	if a.o.Subscriptions != nil {
		shared["subscriptions"] = a.o.Subscriptions.CatchUp
	}
	return httpx.Compress(a.gate(httpx.Conditional(catchUp(mux, shared))))
}

func (a *API) registerGitOps(mux httpx.Router, kindPlural, role string, s *gitopssync.Syncer) {
	gitopssync.RegisterRoutes(mux, kindPlural, a.RequireRole(role), gitopssync.SharedStatus(a.o.State, kindPlural, func() any {
		if s == nil {
			return nil
		}
		return s.Status()
	}), func(ctx context.Context) error {
		if s == nil {
			return gitopssync.ErrDisabled
		}
		return s.SyncNow(ctx)
	})
}

func apiError(w http.ResponseWriter, status int, msg string) {
	httpx.WriteJSON(w, status, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || json.Unmarshal(body, v) != nil {
		apiError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func (a *API) caller(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	p, ok := a.principalOf(r)
	if !ok {
		apiError(w, http.StatusUnauthorized, signInFirst)
	}
	return p, ok
}

func (a *API) writer(w http.ResponseWriter, r *http.Request) (access.Principal, bool) {
	if err := httpx.CheckSameOrigin(r); err != nil {
		apiError(w, http.StatusForbidden, err.Error())
		return access.Principal{}, false
	}
	return a.caller(w, r)
}
