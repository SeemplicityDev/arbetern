package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/backend"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/inbox"
	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/apidoc"
	"github.com/justmike1/arbetern/internal/gitopssync"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/queue"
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

type meContextAnswer struct {
	commands.UserContextProfile
	Anonymous bool `json:"anonymous,omitempty"`
}

type settingsAnswer struct {
	Header        string `json:"header"`
	Projects      bool   `json:"projects"`
	Subscriptions bool   `json:"subscriptions"`
	Gateway       bool   `json:"gateway"`
	// Version is the build the server runs; Desktop says whether the desktop app may connect and which one.
	Version string          `json:"version"`
	Desktop desktopSettings `json:"desktop"`
}

type sessionsAnswer struct {
	Sessions []sessions.Summary `json:"sessions"`
	// Shared are the sessions other people shared with the caller.
	Shared []sessions.Summary `json:"shared"`
}

type composeRequest struct {
	Text string `json:"text"`
	// Model is the ID of the model a new session runs on, from /api/models; left out, the inference model picks one for the request.
	Model string `json:"model,omitempty"`
	// Skills are the IDs of the only skills a new session gets, from /api/skills; left out, the inference model picks them for the request.
	Skills []string `json:"skills,omitempty"`
}

type modelOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type modelsAnswer struct {
	Models []modelOption `json:"models"`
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

// sessionFrames is what each frame of a session's stream carries, by the name of its event.
type sessionFrames struct {
	Session       liveSession         `json:"session"`
	Events        eventsFrame         `json:"events"`
	Confirmations confirmationsAnswer `json:"confirmations"`
	Presence      rosterAnswer        `json:"presence"`
	Bye           byeFrame            `json:"bye"`
}

// inboxFrames is the same for the stream of a person's notices.
type inboxFrames struct {
	Ready  readyFrame   `json:"ready"`
	Notice inbox.Notice `json:"notice"`
	Bye    byeFrame     `json:"bye"`
}

type eventsFrame struct {
	Events []sessions.Event `json:"events"`
}

type byeFrame struct {
	Reason string `json:"reason"`
}

type readyFrame struct {
	Latest int64 `json:"latest"`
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
	Enabled bool               `json:"enabled"`
	Status  *gitopssync.Status `json:"status,omitempty"`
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

// performanceSummary is metrics.Summary as it is served: the store holds Queue and Deps untyped, and main fills them with these lists.
type performanceSummary struct {
	metrics.Summary
	Queue []queue.TopicStat `json:"queue,omitempty"`
	Deps  []llm.Health      `json:"deps,omitempty"`
}

var dayParam = apidoc.Param{Name: "day", Doc: "A UTC day as YYYY-MM-DD."}

func gitOpsOps(kindPlural, tag, role string) []apidoc.Op {
	status := "/api/" + kindPlural + "/_gitops"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: status, Tag: tag, Summary: "The state of the sync from the GitOps repository", Answer: gitOpsAnswer{}},
		{Method: http.MethodPost, Path: status + "/sync", Tag: tag, Summary: "Start a sync from the GitOps repository now",
			Notes: "Answers at once; follow the sync through the status.", Role: role, Answer: gitOpsSyncAnswer{}, Status: http.StatusAccepted},
	}
}

func automationOps(kind, tag, role string) []apidoc.Op {
	return append(gitOpsOps(kind+"s", tag, role),
		apidoc.Op{Method: http.MethodGet, Path: "/api/" + kind + "s/_search", Tag: tag, Summary: "Search by meaning",
			Query: []apidoc.Param{{Name: "q", Doc: "What to look for, in plain words.", Required: true}, {Name: "label", Doc: "Only under this label."}}, Answer: searchAnswer{}})
}

// Ops describes every operation of the API.
func Ops() []apidoc.Op {
	const consoleTag, sessionsTag, accessTag, activityTag, desktopTag, contextTag, subscriptionsTag, gatewayTag = "Console", "Sessions", "Access", "Activity", "Desktop app", "Context", "Subscriptions", "Gateway"
	session, key := "/api/sessions/{id}", "/api/access/keys/{id}"
	afterParam := apidoc.Param{Name: "after", Type: "integer", Doc: "The last sequence number already received; a reconnect sends it as Last-Event-ID instead."}
	ops := []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/me", Tag: consoleTag, Summary: "Who you are signed in as, your roles and what the access policy grants you",
			Notes: "Answers without a sign-in too, as {\"anonymous\": true}. Called with an API key, it describes the key.", Answer: meAnswer{}},
		{Method: http.MethodGet, Path: "/api/me/context", Tag: consoleTag, Summary: "What the assistant remembers about you",
			Answer: meContextAnswer{}},
		{Method: http.MethodGet, Path: "/api/settings", Tag: consoleTag, Summary: "The console's title, the server's build, which optional pages are on and whether the desktop app may connect",
			Notes: "Answers without a sign-in.", Answer: settingsAnswer{}},
		{Method: http.MethodGet, Path: "/api/directory", Tag: consoleTag, Summary: "Find who a session can be shared with",
			Notes: "Slack user groups by name; a person by email address or Slack id.", Query: []apidoc.Param{{Name: "q", Doc: "A group name, an email address or a Slack user id.", Required: true}}, Answer: directoryAnswer{}},
		{Method: http.MethodGet, Path: "/api/directory/names", Tag: consoleTag, Summary: "The names the console shows for Slack users and user groups",
			Notes: "Ids the directory cannot name are left out.", Query: []apidoc.Param{{Name: "ids", Doc: fmt.Sprintf("Up to %d Slack user or user group ids, separated by commas.", maxDirectoryNames), Required: true}}, Answer: namesAnswer{}},
		{Method: http.MethodGet, Path: "/api/me/preferences", Tag: consoleTag, Summary: "The theme and mode you picked for the console",
			Notes: "A field you never picked is left out.", Answer: preferences.Console{}},
		{Method: http.MethodPatch, Path: "/api/me/preferences", Tag: consoleTag, Summary: "Pick the console's theme or mode, for every browser you sign in from",
			Notes: "Send only the field you change. The modes are light, dark and system.", Body: preferences.Change{}, Answer: preferences.Console{}},
		{Method: http.MethodGet, Path: "/api/me/confirmations", Tag: consoleTag, Summary: "The writes that wait for your answer, from every session, oldest first",
			Notes: "Each says until when it can be answered. The session's title and kind are given when you may open the session.", Answer: askedOfMeAnswer{}},
		{Method: http.MethodGet, Path: "/api/me/stream", Tag: consoleTag, Summary: "Your notices as Server-Sent Events: a session shared with you, a write to approve, an answer to your request",
			Notes: "Frames: ready, notice, bye; the answer says what each one carries. The stream ends after a few minutes; reconnect with Last-Event-ID.", Query: []apidoc.Param{afterParam}, Answer: inboxFrames{}},
		{Method: http.MethodGet, Path: "/api/integrations", Tag: consoleTag, Summary: "What arbetern is connected to, with each integration's permissions and tools", Answer: []integrationView{}},
		{Method: http.MethodGet, Path: "/api/instructions", Tag: consoleTag, Summary: "The global instructions every session runs under", Answer: instructionsAnswer{}},
		{Method: http.MethodGet, Path: "/api/changes", Tag: consoleTag, Summary: "The latest commits to arbetern", Answer: []github.CommitSummary{}},
		{Method: http.MethodGet, Path: "/api/openapi.json", Tag: consoleTag, Summary: "This description of the API, as OpenAPI 3.1", Answer: apidoc.Schema{"type": "object"}},

		{Method: http.MethodGet, Path: "/api/sessions", Tag: sessionsTag, Summary: "The open sessions, or those that ended on a day: yours, and those shared with you",
			Query: []apidoc.Param{dayParam}, Answer: sessionsAnswer{}},
		{Method: http.MethodPost, Path: "/api/sessions", Tag: sessionsTag, Summary: "Ask the assistant something in a new session",
			Notes: fmt.Sprintf("Name up to %d skills and the session gets exactly those; one you may not use answers 400. Answers 429 when no capacity is left.", harness.MaxSkills),
			Body:  composeRequest{}, Answer: composeAnswer{}, Status: http.StatusAccepted},
		{Method: http.MethodGet, Path: "/api/models", Tag: sessionsTag, Summary: "The models a new session can be asked to run on", Answer: modelsAnswer{}},
		{Method: http.MethodGet, Path: session, Tag: sessionsTag, Summary: "Read a session: its state, harness and usage",
			Notes:  "posts are the Slack threads it wrote in besides the one it answers in, draws_on the ids of the sessions whose work it was shown, and shown what those had used.",
			Answer: sessionView{}},
		{Method: http.MethodGet, Path: session + "/events", Tag: sessionsTag, Summary: "The session's events after a sequence number",
			Query: []apidoc.Param{{Name: "after", Type: "integer", Doc: "The last sequence number already read; 0 reads from the start."}}, Answer: eventsAnswer{}},
		{Method: http.MethodGet, Path: session + "/inference", Tag: sessionsTag, Summary: "How the inference model prepared each request: what it read, what it answered and what the session got",
			Notes: "For the person who opened the session and state viewers. The newest 100 records, oldest first.", Answer: inferenceAnswer{}},
		{Method: http.MethodGet, Path: session + "/attachments/{name}", Tag: sessionsTag, Summary: "Download a file the session handed over",
			Notes: "The session's record lists its files under attachments, each with the time it is kept until; after that the answer is 404. " +
				"A picture or a video is answered to open in place, every other file as a download. A Range header reads a part.",
			Answer: apidoc.Schema{"type": "string", "format": "binary"}},
		{Method: http.MethodPost, Path: session + "/prompts", Tag: sessionsTag, Summary: "Send a request to an open console session",
			Notes: "For the person who opened it and its collaborators; the turn runs for whoever sends it. A session keeps the model and the skills it started with, so naming either is refused. Answers 409 once the session has ended.",
			Body:  composeRequest{}, Answer: composeAnswer{}, Status: http.StatusAccepted},
		{Method: http.MethodDelete, Path: session + "/prompts/{key}", Tag: sessionsTag, Summary: "Withdraw a request that still waits for its turn",
			Notes: "For whoever sent it, and for the session's opener. Console sessions only.", Answer: withdrawAnswer{}},
		{Method: http.MethodGet, Path: session + "/share", Tag: sessionsTag, Summary: "Who a session is shared with, and what each person's own access lets them be in it",
			Notes: "For the person who opened the session.", Answer: shareAnswer{}},
		{Method: http.MethodPut, Path: session + "/share", Tag: sessionsTag, Summary: "Replace who a console session is shared with",
			Notes: fmt.Sprintf("For the person who opened the session, with at most %d people and groups. ", sessions.MaxShare) +
				"Name a person as user:<Slack id> or email:<address>, a Slack user group as group:<id>. " +
				"A viewer must be able to read everything the session has used; a collaborator must cover all of it. " +
				"One that has read a private session of somebody else, or a Slack thread, answers 409.",
			Body: shareRequest{}, Answer: shareAnswer{}},
		{Method: http.MethodGet, Path: session + "/stream", Tag: sessionsTag, Summary: "Follow a session as Server-Sent Events",
			Notes: "Frames: session, events, confirmations, presence, bye; the answer says what each one carries. The stream ends after a few minutes; reconnect with Last-Event-ID.",
			Query: []apidoc.Param{afterParam}, Answer: sessionFrames{}},
		{Method: http.MethodPost, Path: session + "/presence", Tag: sessionsTag, Summary: "Say whether you are here, away or drafting in a session you follow",
			Body: presenceRequest{}, Status: http.StatusNoContent},
		{Method: http.MethodPost, Path: session + "/stop", Tag: sessionsTag, Summary: "Stop the turn in progress",
			Notes: "For the person who opened the session or who asked the current request.", Answer: apidoc.Fields(map[string]string{"stopping": "boolean"})},
		{Method: http.MethodGet, Path: session + "/confirmations", Tag: sessionsTag, Summary: "The writes waiting for their asker to confirm", Answer: confirmationsAnswer{}},
		{Method: http.MethodPost, Path: session + "/confirmations/{confirmation}", Tag: sessionsTag, Summary: "Approve or deny a write",
			Notes: "Only the person it was asked of may answer.", Body: confirmationRequest{}, Answer: sessions.Confirmation{}},

		{Method: http.MethodGet, Path: "/api/context", Tag: contextTag, Summary: "What arbetern remembers of the organization, with the channels and the people it remembers",
			Notes: "The organization's summary, counts, repositories and what an admin wrote about it are for everyone. Channels that are not public are listed for state viewers only, and each person says whether you may open their profile.", Answer: contextAnswer{}},
		{Method: http.MethodPut, Path: "/api/context/organization", Tag: contextTag, Summary: "Write what every session is told about the organization",
			Notes: fmt.Sprintf("At most %d characters; new sessions are told it within a minute. Name the text it replaces by its edited_at: when another text is stored by then, the answer is 409 and nothing is written.", commands.OrganizationAboutMax),
			Role:  access.RoleAccessAdmin, Body: organizationAboutRequest{}, Answer: commands.OrganizationAbout{}},
		{Method: http.MethodDelete, Path: "/api/context/organization", Tag: contextTag, Summary: "Remove what sessions are told about the organization",
			Notes: "Answers 409 when the stored text is not the one named.",
			Query: []apidoc.Param{{Name: "replaces", Doc: "The edited_at of the text to remove.", Required: true}},
			Role:  access.RoleAccessAdmin, Status: http.StatusNoContent},
		{Method: http.MethodGet, Path: "/api/context/requests", Tag: contextTag, Summary: "The newest remembered requests, newest first",
			Notes: "Your own and those asked in public channels; every one of them for state viewers.", Answer: contextRequestsAnswer{}},
		{Method: http.MethodGet, Path: "/api/context/channels/{id}", Tag: contextTag, Summary: "What arbetern remembers of one Slack channel: its summary, its counts and what was asked there",
			Notes: "A channel that is not public answers 403 to everyone but state viewers.", Answer: commands.ChannelContext{}},
		{Method: http.MethodGet, Path: "/api/context/people/{id}", Tag: contextTag, Summary: "What arbetern remembers of one person",
			Notes: "For state viewers, and for the person themselves.", Answer: commands.UserContextProfile{}},

		{Method: http.MethodGet, Path: "/api/subscriptions", Tag: subscriptionsTag, Summary: "The subscriptions you connected, how far each plan is used, and the providers you can connect one to",
			Notes: "used is a share from 0 to 1, as the provider last reported it. days counts what arbetern asked of the plan in the last 30 days, and fell_back the calls that went to the deployment's own model provider instead.", Answer: subscriptionsAnswer{}},
		{Method: http.MethodPut, Path: "/api/subscriptions/{provider}", Tag: subscriptionsTag, Summary: "Connect your plan at a provider with a token, in place of the one connected before",
			Notes: "The token is kept in the Secret of the pod it starts and is never part of an answer. The subscription serves your sessions once its first call has worked. " +
				"A token that someone else connected answers 409, and a deployment without room for another subscription 429.",
			Body: subscriptionRequest{}, Answer: subscriptions.View{}},
		{Method: http.MethodDelete, Path: "/api/subscriptions/{provider}", Tag: subscriptionsTag, Summary: "Disconnect your subscription at a provider", Notes: "Removes its pod, its token and its usage.", Status: http.StatusNoContent},
		{Method: http.MethodGet, Path: "/api/subscriptions/people", Tag: subscriptionsTag, Summary: "Everyone's subscriptions, how far each plan is used, and how many there may be", Role: access.RoleAccessAdmin, Answer: everySubscriptionAnswer{}},
		{Method: http.MethodDelete, Path: "/api/subscriptions/people/{person}/{provider}", Tag: subscriptionsTag, Summary: "Remove somebody's subscription", Role: access.RoleAccessAdmin,
			Notes: "Removes its pod, its token and its usage. The person's sessions go on with the deployment's own model provider.", Status: http.StatusNoContent},

		{Method: http.MethodGet, Path: "/api/gateway", Tag: gatewayTag, Summary: "What an MCP client you connect can read, and the clients you connected with what they called",
			Notes: "withheld lists the integrations you may read that no client gets, because their data is marked sensitive. days and sources count the calls of the last 30 days.", Answer: gatewayAnswer{}},
		{Method: http.MethodPost, Path: mcpPath, Tag: gatewayTag, Summary: "The address MCP clients connect to",
			Notes: "Speaks the Model Context Protocol over Streamable HTTP and offers only what reads. It takes the OAuth header of a signed-in browser and refuses API keys and desktop devices, with 400 and the reason, since that is what clients show. " +
				"With tools=" + mcpgateway.OnRequest + " the tools of the integrations are left out of the tool list, and two tools describe and call them.",
			Query: []apidoc.Param{{Name: "tools", Doc: mcpgateway.OnRequest + " for a client or a model without room for every tool", Type: "string"}}},
		{Method: http.MethodPost, Path: "/api/gateway/header", Tag: gatewayTag, Summary: "The OAuth header your browser is signed in with",
			Notes: "Whoever holds it acts as you in the whole console until your sign-in expires. Handing it out is recorded in the audit log.", Answer: signInHeader{}},
		{Method: http.MethodGet, Path: "/api/gateway/people", Tag: gatewayTag, Summary: "Everyone who connected an MCP client, and what their clients called", Role: access.RoleAccessAdmin, Answer: everyGatewayAnswer{}},

		{Method: http.MethodPost, Path: "/api/desktop/authorizations", Tag: desktopTag, Summary: "Let the desktop app sign in as you",
			Notes: "Called by the console's own page from a signed-in browser. The answer redirects to the app on 127.0.0.1 with a one-time code.",
			Body:  authorizationRequest{}, Answer: authorizationAnswer{}},
		{Method: http.MethodPost, Path: "/api/desktop/token", Tag: desktopTag, Summary: "Exchange a one-time code, or a refresh token, for a device's tokens",
			Notes: "Answers without a sign-in: the code with its PKCE verifier, or the refresh token, is the credential.", Body: deviceTokenRequest{}, Answer: deviceTokenAnswer{}},
		{Method: http.MethodPost, Path: "/api/desktop/revoke", Tag: desktopTag, Summary: "Sign a device out", Notes: "Answers without a sign-in.", Body: deviceRevokeRequest{}, Status: http.StatusNoContent},
		{Method: http.MethodGet, Path: "/api/desktop/devices", Tag: desktopTag, Summary: "The devices linked to your sign-in",
			Query: []apidoc.Param{{Name: "all", Doc: "1 lists everyone's devices, for access admins."}}, Answer: devicesAnswer{}},
		{Method: http.MethodDelete, Path: "/api/desktop/devices/{id}", Tag: desktopTag, Summary: "Remove a linked device", Notes: "Yours, or anyone's for access admins. Its tokens stop working.", Status: http.StatusNoContent},
		{Method: http.MethodGet, Path: "/api/desktop/ui/{path...}", Tag: desktopTag, Summary: "The console's own files, for a signed-in device", Answer: apidoc.Schema{"type": "string"}},
		{Method: http.MethodGet, Path: "/api/desktop/favicon.svg", Tag: desktopTag, Summary: "The console's icon, for a signed-in device", Answer: apidoc.Schema{"type": "string"}},

		{Method: http.MethodGet, Path: "/api/pulls", Tag: activityTag, Summary: "Open pull requests arbetern authored", Answer: []github.AutomatedPR{}},
		{Method: http.MethodGet, Path: "/api/tickets", Tag: activityTag, Summary: "Unresolved Jira issues assigned to or reported by arbetern's account", Answer: []atlassian.OwnIssue{}},

		{Method: http.MethodGet, Path: "/api/access/policy", Tag: accessTag, Summary: "The access policy", Role: access.RoleAccessAdmin, Answer: access.Policy{}},
		{Method: http.MethodPut, Path: "/api/access/policy", Tag: accessTag, Summary: "Replace the access policy",
			Notes: "version must be the version the edit started from; a policy saved since answers 409.", Role: access.RoleAccessAdmin, Body: access.Policy{}, Answer: access.Policy{}},
		{Method: http.MethodGet, Path: "/api/access/catalog", Tag: accessTag, Summary: "The tools, capability labels and Slack user groups a policy can name", Role: access.RoleAccessAdmin, Answer: policyCatalogAnswer{}},
		{Method: http.MethodGet, Path: "/api/access/audit", Tag: accessTag, Summary: "The audit log of one day, at most its newest 500 entries",
			Role: access.RoleAccessAdmin, Query: []apidoc.Param{{Name: "day", Doc: "A UTC day as YYYY-MM-DD; today when left out."}}, Answer: auditAnswer{}},
		{Method: http.MethodGet, Path: "/api/access/keys", Tag: accessTag, Summary: "The API keys, and the areas of this API a key can be granted",
			Notes: "Tokens are not part of the answer: only a hash of each is stored.", Role: access.RoleAccessAdmin, Answer: keysAnswer{}},
		{Method: http.MethodPost, Path: "/api/access/keys", Tag: accessTag, Summary: "Create an API key",
			Notes: "The answer carries the token, this once. A key does only what its permissions list.", Role: access.RoleAccessAdmin, Body: keyRequest{}, Answer: createdKey{}, Status: http.StatusCreated},
		{Method: http.MethodGet, Path: key, Tag: accessTag, Summary: "Read one API key", Role: access.RoleAccessAdmin, Answer: access.APIKey{}},
		{Method: http.MethodPatch, Path: key, Tag: accessTag, Summary: "Change, disable or re-enable an API key",
			Notes: "Send only the fields to change; permissions replaces the whole set.", Role: access.RoleAccessAdmin, Body: access.KeyPatch{}, Answer: access.APIKey{}},
		{Method: http.MethodDelete, Path: key, Tag: accessTag, Summary: "Delete an API key", Notes: "Its token stops working.", Role: access.RoleAccessAdmin, Status: http.StatusNoContent},
	}
	ops = slices.Concat(ops,
		workflows.APIOps(access.RoleWorkflowAdmin), automationOps(catalog.KindWorkflow, "Workflows", access.RoleWorkflowAdmin),
		dashboards.APIOps(access.RoleDashboardAdmin), automationOps(catalog.KindDashboard, "Dashboards", access.RoleDashboardAdmin),
		projects.APIOps(access.RoleProjectAdmin), gitOpsOps("projects", "Projects", access.RoleProjectAdmin),
		skills.APIOps(access.RoleSkillAdmin), gitOpsOps("skills", "Skills", access.RoleSkillAdmin),
		mcp.APIOps(access.RoleConnectorAdmin),
		pullstats.APIOps(), billing.APIOps(), metrics.APIOps(performanceSummary{}), backend.APIOps(access.RoleStateViewer),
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
	projectsDoc := "Standing goals: sessions keep fixing what a signal finds in one repository or several, and follow the pull requests."
	if !projectsOn {
		projectsDoc = "Not enabled in this deployment: every call answers 503."
	}
	return apidoc.Info{
		Title:   "arbetern console API",
		Version: buildVersion(),
		Doc: "Everything the console shows and does goes through this API, with the access of whoever calls it. " +
			"Inside the browser the session cookie is sent with every call; a script sends an API key, or that cookie.",
		Cookie: sessionCookie,
		Tags: []apidoc.Tag{
			{Name: "Console", Doc: "Who you are and what this deployment is connected to."},
			{Name: "Sessions", Doc: "Every request runs as a session in its own pod. You see the sessions you opened and those shared with you; state viewers see all."},
			{Name: "Workflows", Doc: "Scheduled and event-driven runs, addressed by label and id."},
			{Name: "Dashboards", Doc: "Recurring data snapshots and prompt-rendered reports, addressed by label and id."},
			{Name: "Projects", Doc: projectsDoc},
			{Name: "Skills", Doc: "Instructions a session can be offered on top of the global ones."},
			{Name: "Connectors", Doc: "MCP servers whose tools sessions can be offered."},
			{Name: "Context", Doc: "What arbetern remembers: of the organization, of each Slack channel and of each person. Closed to API keys, and read-only but for what an access admin writes about the organization."},
			{Name: "Activity", Doc: "Pull requests and Jira tickets arbetern works on."},
			{Name: "Usage", Doc: "Estimated model spend and response times."},
			{Name: "Access", Doc: "The access policy, the API keys and the audit log."},
			{Name: "Subscriptions", Doc: "People's own plans at AI providers, which their sessions run on. Closed to API keys. Where the deployment does not offer them, every call answers 503."},
			{Name: "Gateway", Doc: "arbetern as an MCP server for people's own clients, such as Claude Code. Closed to API keys. Where the deployment does not have it, every call answers 503."},
			{Name: "Desktop app", Doc: "How the desktop app signs in as a person, and the devices linked that way. Closed to API keys."},
			{Name: "State", Doc: "A read-only view of the state bucket and the vector index."},
		},
	}
}

func serveOpenAPI(mux *apidoc.Mux, projectsOn bool) http.HandlerFunc {
	// Built on first use: routes are still being registered when this handler is.
	doc := sync.OnceValue(func() map[string]any {
		return apidoc.Document(apiInfo(projectsOn), Ops(), mux.Patterns())
	})
	return func(w http.ResponseWriter, _ *http.Request) { httpx.WriteJSON(w, http.StatusOK, doc()) }
}

func checkCatalog(mux *apidoc.Mux) {
	ops, patterns := Ops(), mux.Patterns()
	for _, p := range apidoc.Uncovered(ops, patterns) {
		logger.Warn("a route is missing from the API reference", logs.PathAttr(p))
	}
	for _, op := range apidoc.Unregistered(ops, patterns) {
		logger.Warn("the API reference lists an operation that no route serves", logs.OperationAttr(fmt.Sprint(op)))
	}
	for _, op := range ops {
		if op.Key == "" && !closedToKeys(op.Path) {
			logger.Warn("a route is closed to every API key: give its path an area", logs.MethodAttr(op.Method), logs.PathAttr(op.Path))
		}
	}
}

// closedToKeys reports the paths no key is meant to reach: access management, what belongs to a person (memory, notices,
// devices, subscriptions, MCP clients), what is remembered of everyone and the directory people share sessions from.
func closedToKeys(path string) bool {
	for _, prefix := range []string{"/api/access/", "/api/me/", "/api/desktop/", "/api/directory", "/api/context", "/api/subscriptions", "/api/gateway"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}
