package main

import (
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/apidoc"
	"github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/projects"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/skills"
	"github.com/justmike1/arbetern/workflows"
)

// sessionCookie is the cookie the bundled oauth2-proxy signs people in with.
const sessionCookie = "_oauth2_proxy"

// The answers below are written as maps by their handlers; these types give the API reference their shape.

type meAnswer struct {
	Anonymous bool         `json:"anonymous"`
	Kind      access.Kind  `json:"kind"`
	ID        string       `json:"id"`
	Email     string       `json:"email"`
	Name      string       `json:"name"`
	Groups    []string     `json:"groups"`
	MayUse    bool         `json:"may_use"`
	Reason    string       `json:"reason"`
	Roles     []string     `json:"roles"`
	Access    access.Grant `json:"access"`
	Start     []string     `json:"start"`
	// API is the level an API key holds on each area of this API; a person has none.
	API map[string]access.Action `json:"api,omitempty"`
}

type settingsAnswer struct {
	Header   string `json:"header"`
	Projects bool   `json:"projects"`
}

type sessionsAnswer struct {
	Sessions []sessions.Summary `json:"sessions"`
}

type composeRequest struct {
	Text string `json:"text"`
}

type composeAnswer struct {
	Session string `json:"session"`
	Prompt  string `json:"prompt"`
	Opened  bool   `json:"opened"`
}

type eventsAnswer struct {
	State  sessions.State   `json:"state"`
	Events []sessions.Event `json:"events"`
}

type confirmationsAnswer struct {
	Confirmations []sessions.Confirmation `json:"confirmations"`
}

type inferenceAnswer struct {
	Inference []sessions.Inference `json:"inference"`
}

type confirmationRequest struct {
	Approve bool `json:"approve"`
}

type policyCatalogAnswer struct {
	Tools  []catalogTool     `json:"tools"`
	Labels map[string]string `json:"labels"`
	Groups []slack.Group     `json:"groups,omitempty"`
}

type auditAnswer struct {
	Day     string         `json:"day"`
	Entries []access.Entry `json:"entries"`
}

type gitOpsAnswer struct {
	Enabled bool              `json:"enabled"`
	Status  gitopssync.Status `json:"status"`
}

type gitOpsSyncAnswer struct {
	OK      bool              `json:"ok"`
	Started bool              `json:"started"`
	Status  gitopssync.Status `json:"status"`
}

type searchAnswer struct {
	Query string        `json:"query"`
	Kind  string        `json:"kind"`
	Hits  []catalog.Hit `json:"hits"`
}

var dayParam = apidoc.Param{Name: "day", Doc: "A UTC day as YYYY-MM-DD."}

func automationOps(kind, tag, role string) []apidoc.Op {
	base := "/api/" + kind + "s"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: base + "/_gitops", Tag: tag, Summary: "The state of the sync from the GitOps repository", Answer: gitOpsAnswer{}},
		{Method: http.MethodPost, Path: base + "/_gitops/sync", Tag: tag, Summary: "Start a sync from the GitOps repository now",
			Notes: "Answers at once; follow the sync through the status.", Role: role, Answer: gitOpsSyncAnswer{}, Status: http.StatusAccepted},
		{Method: http.MethodGet, Path: base + "/_search", Tag: tag, Summary: "Search by meaning",
			Query: []apidoc.Param{{Name: "q", Doc: "What to look for, in plain words.", Required: true}, {Name: "label", Doc: "Only under this label."}}, Answer: searchAnswer{}},
	}
}

func apiOps() []apidoc.Op {
	const consoleTag, sessionsTag, accessTag, stateTag, activityTag = "Console", "Sessions", "Access", "State", "Activity"
	session, apiKey := "/api/sessions/{id}", "/api/access/keys/{id}"
	ops := []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/me", Tag: consoleTag, Summary: "Who you are signed in as, your roles and what the access policy grants you",
			Notes: "Answers without a sign-in too, as {\"anonymous\": true}. Called with an API key, it describes the key.", Answer: meAnswer{}},
		{Method: http.MethodGet, Path: "/api/me/context", Tag: consoleTag, Summary: "What the assistant remembers about you", Answer: commands.UserContextProfile{}},
		{Method: http.MethodGet, Path: "/api/settings", Tag: consoleTag, Summary: "The console's title and which optional pages are on", Notes: "Answers without a sign-in.", Answer: settingsAnswer{}},
		{Method: http.MethodGet, Path: "/api/integrations", Tag: consoleTag, Summary: "What arbetern is connected to, with each integration's permissions and tools", Answer: []integrationView{}},
		{Method: http.MethodGet, Path: "/api/instructions", Tag: consoleTag, Summary: "The global instructions every session runs under", Answer: instructionsAnswer{}},
		{Method: http.MethodGet, Path: "/api/changes", Tag: consoleTag, Summary: "The latest commits to arbetern", Answer: []github.CommitSummary{}},
		{Method: http.MethodGet, Path: "/api/openapi.json", Tag: consoleTag, Summary: "This description of the API, as OpenAPI 3.1", Answer: apidoc.Schema{"type": "object"}},

		{Method: http.MethodGet, Path: "/api/sessions", Tag: sessionsTag, Summary: "The open sessions, or those that ended on a day",
			Query: []apidoc.Param{dayParam}, Answer: sessionsAnswer{}},
		{Method: http.MethodPost, Path: "/api/sessions", Tag: sessionsTag, Summary: "Ask the assistant something in a new session",
			Notes: "Answers 429 when no capacity is left.", Body: composeRequest{}, Answer: composeAnswer{}, Status: http.StatusAccepted},
		{Method: http.MethodGet, Path: session, Tag: sessionsTag, Summary: "Read a session: its state, harness and usage", Answer: sessionView{}},
		{Method: http.MethodGet, Path: session + "/events", Tag: sessionsTag, Summary: "The session's events after a sequence number",
			Query: []apidoc.Param{{Name: "after", Type: "integer", Doc: "The last sequence number already read; 0 reads from the start."}}, Answer: eventsAnswer{}},
		{Method: http.MethodGet, Path: session + "/inference", Tag: sessionsTag, Summary: "How the inference model prepared each request: what it read, what it answered and what the session got",
			Notes: "For the person who opened the session and state viewers. The newest 100 records, oldest first.", Answer: inferenceAnswer{}},
		{Method: http.MethodPost, Path: session + "/prompts", Tag: sessionsTag, Summary: "Send a follow-up to a console session you opened",
			Body: composeRequest{}, Answer: composeAnswer{}, Status: http.StatusAccepted},
		{Method: http.MethodPost, Path: session + "/stop", Tag: sessionsTag, Summary: "Stop the turn in progress",
			Notes: "For the person who opened the session or who asked the current request.", Answer: apidoc.Fields(map[string]string{"stopping": "boolean"})},
		{Method: http.MethodGet, Path: session + "/confirmations", Tag: sessionsTag, Summary: "The writes waiting for their asker to confirm", Answer: confirmationsAnswer{}},
		{Method: http.MethodPost, Path: session + "/confirmations/{confirmation}", Tag: sessionsTag, Summary: "Approve or deny a write",
			Notes: "Only the person it was asked of may answer.", Body: confirmationRequest{}, Answer: sessions.Confirmation{}},

		{Method: http.MethodGet, Path: "/api/pulls", Tag: activityTag, Summary: "Open pull requests arbetern authored", Answer: []github.AutomatedPR{}},
		{Method: http.MethodGet, Path: "/api/tickets", Tag: activityTag, Summary: "Unresolved Jira issues assigned to or reported by arbetern's account", Answer: []atlassian.OwnIssue{}},

		{Method: http.MethodGet, Path: "/api/access/policy", Tag: accessTag, Summary: "The access policy", Role: access.RoleAccessAdmin, Answer: access.Policy{}},
		{Method: http.MethodPut, Path: "/api/access/policy", Tag: accessTag, Summary: "Replace the access policy",
			Notes: "version must be the version the edit started from; a policy saved since answers 409.", Role: access.RoleAccessAdmin, Body: access.Policy{}, Answer: access.Policy{}},
		{Method: http.MethodGet, Path: "/api/access/catalog", Tag: accessTag, Summary: "The tools, capability labels and Slack user groups a policy can name", Role: access.RoleAccessAdmin, Answer: policyCatalogAnswer{}},
		{Method: http.MethodGet, Path: "/api/access/audit", Tag: accessTag, Summary: "Access decisions and policy changes of a day, at most 500",
			Role: access.RoleAccessAdmin, Query: []apidoc.Param{{Name: "day", Doc: "A UTC day as YYYY-MM-DD; today when left out."}}, Answer: auditAnswer{}},
		{Method: http.MethodGet, Path: "/api/access/keys", Tag: accessTag, Summary: "The API keys, and the areas of this API a key can be granted",
			Notes: "Tokens are not part of the answer: only a hash of each is stored.", Role: access.RoleAccessAdmin, Answer: keysAnswer{}},
		{Method: http.MethodPost, Path: "/api/access/keys", Tag: accessTag, Summary: "Create an API key",
			Notes: "The answer carries the token, this once. A key does only what its permissions list.", Role: access.RoleAccessAdmin, Body: keyRequest{}, Answer: createdKey{}, Status: http.StatusCreated},
		{Method: http.MethodGet, Path: apiKey, Tag: accessTag, Summary: "Read one API key", Role: access.RoleAccessAdmin, Answer: access.APIKey{}},
		{Method: http.MethodPatch, Path: apiKey, Tag: accessTag, Summary: "Change, disable or re-enable an API key",
			Notes: "Send only the fields to change; permissions replaces the whole set.", Role: access.RoleAccessAdmin, Body: access.KeyPatch{}, Answer: access.APIKey{}},
		{Method: http.MethodDelete, Path: apiKey, Tag: accessTag, Summary: "Delete an API key", Notes: "Its token stops working.", Role: access.RoleAccessAdmin, Status: http.StatusNoContent},

		{Method: http.MethodGet, Path: "/api/backend", Tag: stateTag, Summary: "Where state is kept and how much of it there is", Role: access.RoleStateViewer, Answer: backendSummary{}},
		{Method: http.MethodGet, Path: "/api/backend/objects", Tag: stateTag, Summary: "Every stored object, up to 20,000", Role: access.RoleStateViewer, Answer: backendObjects{}},
		{Method: http.MethodGet, Path: "/api/backend/object", Tag: stateTag, Summary: "One stored object, secrets masked",
			Notes: "Objects over 1 MiB come back without content.", Role: access.RoleStateViewer,
			Query: []apidoc.Param{{Name: "key", Doc: "The object's key, as listed.", Required: true}}, Answer: backendFile{}},
		{Method: http.MethodGet, Path: "/api/backend/vectors", Tag: stateTag, Summary: "A sample of the vector index", Role: access.RoleStateViewer, Answer: backendVectors{}},
	}
	ops = slices.Concat(ops,
		workflows.APIOps(access.RoleWorkflowAdmin), automationOps(catalog.KindWorkflow, "Workflows", access.RoleWorkflowAdmin),
		dashboards.APIOps(access.RoleDashboardAdmin), automationOps(catalog.KindDashboard, "Dashboards", access.RoleDashboardAdmin),
		projects.APIOps(access.RoleProjectAdmin),
		skills.APIOps(access.RoleSkillAdmin),
		mcp.APIOps(access.RoleConnectorAdmin),
		billing.APIOps(), metrics.APIOps(),
	)
	for i := range ops {
		ops[i].Key = keyNeed(keyRouteOf(ops[i].Method, ops[i].Path))
	}
	return ops
}

func keyNeed(route keyRoute) string {
	switch {
	case route.open:
		return "any enabled key"
	case route.area == "":
		return ""
	case route.start:
		return fmt.Sprintf("%s on %s, or a service it may start", route.level, route.area)
	}
	return fmt.Sprintf("%s on %s", route.level, route.area)
}

func apiInfo(projectsOn bool) apidoc.Info {
	version := "dev"
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				version = s.Value[:7]
			}
		}
	}
	projectsDoc := "Standing goals: sessions keep fixing what a signal finds in a repository and follow the pull requests."
	if !projectsOn {
		projectsDoc = "Not enabled in this deployment: every call answers 503."
	}
	return apidoc.Info{
		Title:   "arbetern console API",
		Version: version,
		Doc: "Everything the console shows and does goes through this API, with the access of whoever calls it. " +
			"Inside the browser the session cookie is sent with every call; a script sends an API key, or that cookie.",
		Cookie: sessionCookie,
		Tags: []apidoc.Tag{
			{Name: "Console", Doc: "Who you are and what this deployment is connected to."},
			{Name: "Sessions", Doc: "Every request runs as a session in its own pod. You see the sessions you opened; state viewers see all."},
			{Name: "Workflows", Doc: "Scheduled and event-driven runs, addressed by label and id."},
			{Name: "Dashboards", Doc: "Recurring data snapshots and prompt-rendered reports, addressed by label and id."},
			{Name: "Projects", Doc: projectsDoc},
			{Name: "Skills", Doc: "Instructions a session can be offered on top of the global ones."},
			{Name: "Connectors", Doc: "MCP servers whose tools sessions can be offered."},
			{Name: "Activity", Doc: "Pull requests and Jira tickets arbetern works on."},
			{Name: "Usage", Doc: "Estimated model spend and response times."},
			{Name: "Access", Doc: "The access policy, the API keys and the audit log."},
			{Name: "State", Doc: "A read-only view of the state bucket and the vector index."},
		},
	}
}

func serveOpenAPI(mux *apidoc.Mux, projectsOn bool) http.HandlerFunc {
	// Built on first use: routes are still being registered when this handler is.
	doc := sync.OnceValue(func() map[string]any {
		return apidoc.Document(apiInfo(projectsOn), apiOps(), mux.Patterns())
	})
	return func(w http.ResponseWriter, _ *http.Request) { httpx.WriteJSON(w, http.StatusOK, doc()) }
}

func checkAPICatalog(mux *apidoc.Mux) {
	ops, patterns := apiOps(), mux.Patterns()
	for _, p := range apidoc.Uncovered(ops, patterns) {
		log.Printf("WARNING: route %q is missing from the API reference (apidocs.go)", p)
	}
	for _, op := range apidoc.Unregistered(ops, patterns) {
		log.Printf("WARNING: the API reference lists %s, which no route serves", op)
	}
	for _, op := range ops {
		if op.Key == "" && !closedToKeys(op.Path) {
			log.Printf("WARNING: %s %s is closed to every API key: give its path an area in keyRouteAreas (identity.go)", op.Method, op.Path)
		}
	}
}

// closedToKeys reports the paths no key is meant to reach: access management, and the per-person memory a key has none of.
func closedToKeys(path string) bool {
	return strings.HasPrefix(path, "/api/access/") || strings.HasPrefix(path, "/api/me/")
}
