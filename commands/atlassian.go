package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/integrations/atlassian"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) atlassianTools() []llm.Tool {
	var tools []llm.Tool
	if h.jiraClient != nil && h.jiraClient.Ready() {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolCreateJiraTicket,
				Description: "Create a Jira ticket (issue). Use this when the user asks to create a ticket, task, story, or bug from the conversation content (e.g., a test plan, action item, or bug report). Populate the summary and description from the relevant content discussed in the conversation. IMPORTANT: Format the description using markdown — use # for headers, - for bullet lists, 1) for numbered lists, **bold** for emphasis, and `code` for inline code. Structure the ticket professionally with clear sections (e.g., ## Context, ## Scope, ## Acceptance Criteria). If the user asks to assign the ticket to a person, use the assignee field — or pass account_id directly when you already have the Jira accountId from resolve_jira_user (skips the fuzzy name search). If the user asks to assign to a team, use the team field. Set use_active_sprint=true to drop the new ticket into the project's currently active sprint, or use_next_sprint=true for the next sprint. Use fields for arbitrary Jira fields like priority or custom fields (e.g. {\"priority\":{\"name\":\"High\"}}); typed parameters above always win on conflict.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"summary":{"type":"string","description":"Short one-line title for the ticket."},
						"description":{"type":"string","description":"Detailed, well-structured description using markdown formatting. Use ## for section headers, - for bullet points, 1) for numbered steps, **bold** for key terms, and backticks for code references. Organize into clear sections like Context, Scope, Test Plan, Acceptance Criteria, References, etc."},
						"issue_type":{"type":"string","description":"Issue type: 'Task', 'Bug', 'Story', 'Epic', etc. Default: 'Task'."},
						"labels":{"type":"array","items":{"type":"string"},"description":"Optional labels to apply to the ticket (e.g. ['qa','automated-test'])."},
						"assignee":{"type":"string","description":"Name of the person to assign the ticket to (e.g. 'Ada', 'John Smith'). The system will search for a matching Jira user. Ignored when account_id is set."},
						"account_id":{"type":"string","description":"Jira accountId of the assignee (e.g. '712020:abc-def'). When set, skips the fuzzy name search performed for 'assignee'. Get one via resolve_jira_user."},
						"team":{"type":"string","description":"Name of the team to assign the ticket to (e.g. 'Application', 'DevOps', 'Payments'). The system will search for a matching Jira team."},
						"use_active_sprint":{"type":"boolean","description":"When true, drop the new ticket into the project's currently active sprint (if a scrum board with an active sprint exists). When there is none, the ticket is created outside a sprint and the result says so."},
						"use_next_sprint":{"type":"boolean","description":"When true, put the new ticket in the project's next sprint: the first future sprint after the active one. Do not combine with use_active_sprint. When there is none, the ticket is created outside a sprint and the result says so."},
						"fields":{"type":"object","additionalProperties":true,"description":"Arbitrary Jira fields to set at create time (e.g. {\"priority\":{\"name\":\"High\"}}, {\"components\":[{\"name\":\"API\"}]}, custom fields like {\"customfield_10010\":\"value\"}). Typed parameters above (summary, description, issue_type, labels, assignee/account_id) always win on conflict."},
						` + attachmentsParam("Each is uploaded to the new ticket as an attachment.") + `
					},
					"required":["summary","description"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListJiraProjects,
				Description: "List all Jira projects visible to the bot. Use this to discover available project keys before creating a ticket.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSearchJiraIssues,
				Description: "Search for Jira issues using JQL (Jira Query Language). IMPORTANT: Jira Cloud does NOT reliably support searching by display name. Before searching by assignee, you MUST first call resolve_jira_user to get the user's Jira account ID, then use that account ID in JQL (e.g. assignee = 'accountId'). Common JQL examples: 'assignee = \"712020:abc-def\" AND status = \"In Progress\"', 'project = ENG AND status = \"To Do\"'. When searching for a specific user's tickets: 1) call get_slack_user_info to get their real name, 2) call resolve_jira_user with that name to get the Jira account ID, 3) use the account ID in the JQL query.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"jql":{"type":"string","description":"JQL query string (e.g. 'assignee = \"John Doe\" AND status = \"In Progress\" ORDER BY updated DESC')"},
						"max_results":{"type":"integer","description":"Maximum number of results to return (default: 20, max: 50)"},
						"fields":{"type":"array","items":{"type":"string"},"description":"Up to 10 extra fields to show for each issue, by field id or name (e.g. 'customfield_10001', 'Story Points', 'duedate'). Select and user fields show their display values, multi-value fields a JSON list of them."}
					},
					"required":["jql"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetJiraIssue,
				Description: "Get full details of a specific Jira issue by its key (e.g. 'ENG-123'). Returns summary, description, status, assignee, priority, labels, and more.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123', 'PROJ-456')"},
						"fields":{"type":"array","items":{"type":"string"},"description":"Up to 10 extra fields to show, by field id or name (e.g. 'customfield_10001', 'Story Points', 'duedate'). Select and user fields show their display values, multi-value fields a JSON list of them."}
					},
					"required":["issue_key"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetJiraLabelAuthor,
				Description: "Determine WHO added (or removed) a label on a Jira issue, read deterministically from the issue changelog/history. This is the ONLY reliable way to attribute a label to a person — the issue's reporter and assignee do NOT reveal who applied a label. Returns each label change in chronological order with the Jira user who made it (display name, account ID, email), and identifies the most recent person who added the label. Use this before stating 'label added by <person>' in any summary.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123', 'PROJ-456')"},
						"label":{"type":"string","description":"The exact label to attribute (e.g. 'arbetern'). Omit to list changes for all labels."}
					},
					"required":["issue_key"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolUpdateJiraIssue,
				Description: "Update an existing Jira issue in one write: summary, description, labels, priority, assignee, and any other field by id or name, such as a custom select field or the Team field. Fields left out are untouched. List fields (labels, multi-selects, checkboxes, components, versions, multi-user pickers) are merged: values are added or removed and the issue keeps its other values; a list is never replaced. A value a field does not allow, such as a name missing from a select field's options, is refused with the allowed or closest values, and nothing is changed. The result lists each edited field as Jira holds it after the write, with its value before; check it to verify the write. Format a new description in markdown — # for headers, - for bullet lists, 1) for numbered lists, **bold** for emphasis — with clear sections.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')"},
						"summary":{"type":"string","description":"New summary/title. Set it only to change it."},
						"description":{"type":"string","description":"New description in markdown; replaces the whole description. Structure it with clear sections like ## Context, ## Requirements, ## Acceptance Criteria."},
						"labels":{"type":"array","items":{"type":"string"},"description":"Labels to add. The issue keeps its other labels, and a label it already has is left as is. Jira labels cannot contain spaces."},
						"remove_labels":{"type":"array","items":{"type":"string"},"description":"Labels to remove."},
						"priority":{"type":"string","description":"New priority by name (e.g. 'High')."},
						"account_id":{"type":"string","description":"Jira accountId of the new assignee, from resolve_jira_user. To unassign, pass fields {\"assignee\": null}."},
						"fields":{"type":"object","additionalProperties":true,"description":"Any other fields to change, keyed by field id (e.g. 'customfield_10010') or exact field name. A list field takes {\"add\": [...], \"remove\": [...]}; a plain value or list is added. Any other field takes its new value, or null to clear it. Select options, priorities, components and versions may be given by name (e.g. 'Acme') or as Jira objects ({\"value\": \"Acme\"}, {\"name\": \"High\"}, {\"id\": \"10200\"}); a cascading select takes {\"value\": \"<parent>\", \"child\": {\"value\": \"<child>\"}}. User fields take an accountId, a Team field takes the team UUID from resolve_jira_team, and rich-text fields take markdown. Example: {\"customfield_10010\": {\"add\": [{\"value\": \"Acme\"}]}, \"customfield_10011\": \"<team uuid>\", \"duedate\": \"2026-12-31\"}."}
					},
					"required":["issue_key"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolTransitionJiraIssue,
				Description: "Change a Jira issue's status (e.g. To Do → In Progress, Done or Won't Do) through one of the workflow transitions open to it now. Nothing changes when the issue is already in that status. When no transition fits, the error lists the ones available from the current status; call again with one of them.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')."},
						"status":{"type":"string","description":"The status to move the issue to (e.g. 'In Progress', 'Done'), or the name of the transition to take."},
						"resolution":{"type":"string","description":"Optional resolution to set with the transition (e.g. Won't Do, Duplicate), for a workflow where that is a resolution of a done status rather than a status of its own. Only a transition whose screen shows the resolution field accepts it; Jira refuses it on any other."}
					},
					"required":["issue_key","status"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAssignJiraActiveSprint,
				Description: "Move an existing Jira issue into the project's currently active sprint, overriding any prior (stale/closed) sprint value. No-op when the issue is already in the active sprint. Returns an informative message when no scrum board or active sprint exists for the project. Sprint field is the only thing mutated — summary, description, status, assignee are untouched.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')."},
						"project":{"type":"string","description":"Optional project key. Defaults to the issue's project (derived from issue_key prefix) when omitted."},
						"board_id":{"type":"integer","description":"Optional scrum board id whose sprints to use. Without it the project's scrum boards are read in order, which is ambiguous when several teams run boards on one project."}
					},
					"required":["issue_key"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAssignJiraNextSprint,
				Description: "Move an existing Jira issue into the project's next sprint: the first future sprint on the board running the active sprint, or the first future sprint when none is active. Use this when the user asks for next sprint; assign_jira_active_sprint is for the current one. Overrides any prior sprint value and is a no-op when the issue is already there. Returns an informative message when the project has no future sprint. Sprint field is the only thing mutated — summary, description, status, assignee are untouched.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')."},
						"project":{"type":"string","description":"Optional project key. Defaults to the issue's project (derived from issue_key prefix) when omitted."},
						"board_id":{"type":"integer","description":"Optional scrum board id whose sprints to use. Without it the project's scrum boards are read in order, which is ambiguous when several teams run boards on one project."}
					},
					"required":["issue_key"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAssignJiraTeam,
				Description: "Assign an existing Jira issue to a team by team UUID. The Jira Teams integration uses UUIDs (NOT display names) — call resolve_jira_team first to obtain the UUID. Team field is the only thing mutated — summary, description, status, assignee, sprint are untouched. No-op (returns success) when the team is already set to the requested UUID.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')."},
						"team_id":{"type":"string","description":"Team UUID (from resolve_jira_team). Display names are NOT accepted."}
					},
					"required":["issue_key","team_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAddJiraComment,
				Description: "Post a comment on a Jira issue. The body is rendered from markdown to ADF (Atlassian Document Format) automatically — supports # headers, - bullets, 1) ordered lists, **bold**, `code`, and [text](url) links. To @-mention a Jira user so they get a real notification (not just a plain-text string), use the syntax `@[Display Name](accountId)` — e.g. `@[Jane Doe](712020:abc-def-...)`. ALWAYS call resolve_jira_user first to get the accountId; never invent or guess it, and never write a bare `@Name` because it will be posted as inert plain text. Use when the user asks to comment on, reply to, or annotate a ticket.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')."},
						"body":{"type":"string","description":"Comment body in markdown. Will be converted to ADF before posting."},
						` + attachmentsParam("Each is uploaded to the issue as an attachment, and the comment names them.") + `
					},
					"required":["issue_key","body"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListJiraComments,
				Description: "List the most recent comments on a Jira issue, newest first, each with its id and cut at 800 characters; get_jira_comment reads one whole. Use to summarize discussion on a ticket or pull recent context before replying.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')."},
						"limit":{"type":"integer","description":"Max comments to return (default 20, max 100)."}
					},
					"required":["issue_key"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetJiraComment,
				Description: "Read one comment of a Jira issue whole, by the id list_jira_comments gives. Use it when a comment holds more than its listed part, such as a pasted plan or log.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"issue_key":{"type":"string","description":"Jira issue key (e.g. 'ENG-123')."},
						"comment_id":{"type":"string","description":"The comment's id, as list_jira_comments shows it in brackets."}
					},
					"required":["issue_key","comment_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolLinkJiraIssues,
				Description: "Create a typed link between two Jira issues. The 'link_type' is the relationship name as it appears in Jira (e.g. 'Relates', 'Blocks', 'Causes', 'Duplicates', 'Cloners'). The inward issue is the source of the relationship and the outward issue is the target — e.g. for 'Blocks', inward_key blocks outward_key.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"inward_key":{"type":"string","description":"Source issue key (e.g. 'ENG-123')."},
						"outward_key":{"type":"string","description":"Target issue key (e.g. 'ENG-456')."},
						"link_type":{"type":"string","description":"Link type as shown in Jira (e.g. 'Relates', 'Blocks', 'Causes', 'Duplicates')."}
					},
					"required":["inward_key","outward_key","link_type"]
				}`),
			},
		})
	}
	// Jira user resolution tool — resolves a person's name/email to their Jira account ID.
	if h.jiraClient != nil && h.jiraClient.Ready() {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolResolveJiraUser,
				Description: "Search for a Jira user by name and/or email and return their account ID. IMPORTANT: Jira Cloud JQL does NOT reliably support searching by display name (e.g. assignee = 'Jane Doe' may return zero results). You MUST call this tool first to get the user's Jira account ID, then use that account ID in JQL queries (e.g. assignee = 'accountId'). This is the ONLY reliable way to find issues by assignee in Jira Cloud. ALWAYS pass both name AND email (from get_slack_user_info) for best results — email-based search is the most reliable.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"name":{"type":"string","description":"The person's display name (e.g. 'Jane Doe', 'John Smith')"},
						"email":{"type":"string","description":"The person's email address (most reliable for Jira lookup). Get this from get_slack_user_info."}
					},
					"required":["name"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolResolveJiraTeam,
				Description: "Resolve a Jira team name to its UUID and JQL clause name. The Jira Teams integration field uses UUIDs, NOT display names, in JQL. You MUST call this tool first when searching for a team's tickets — it returns the JQL clause (e.g. 'Team[Team]') and team UUID. Then use the result in JQL like: '\"Team[Team]\" = \"<uuid>\"'. Example: resolve_jira_team({\"team_name\": \"DevOps\"}) → clause='Team[Team]', uuid='d6c2ac7c-...', then search with JQL '\"Team[Team]\" = \"d6c2ac7c-...\" AND status = \"In Progress\"'.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"team_name":{"type":"string","description":"The team name to resolve (e.g. 'DevOps', 'Platforms', 'Remediation')"}
					},
					"required":["team_name"]
				}`),
			},
		})

		// Dashboard & filter tools.
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetJiraDashboard,
				Description: "Fetch a Jira dashboard by its numeric ID, including its name, owner, and all configured gadgets. Use this when a user shares a dashboard URL like https://org.atlassian.net/jira/dashboards/10014 — extract the numeric ID from the URL. Returns dashboard metadata and a list of gadgets with their titles and positions.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"dashboard_id":{"type":"string","description":"Numeric dashboard ID (e.g. '10014'). Extract from a dashboard URL: /jira/dashboards/<id>"}
					},
					"required":["dashboard_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetJiraFilter,
				Description: "Fetch a Jira saved filter by its numeric ID and optionally execute its JQL to return matching issues. Use this when a user shares a filter URL like https://org.atlassian.net/issues/?filter=11901 — extract the numeric ID. Returns the filter name, owner, JQL query, and (if run_jql is true) the issues matching that JQL.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"filter_id":{"type":"string","description":"Numeric filter ID (e.g. '11901'). Extract from a filter URL: /issues/?filter=<id>"},
						"run_jql":{"type":"boolean","description":"If true, also execute the filter's JQL and return the matching issues (default: true)"},
						"max_results":{"type":"integer","description":"Maximum issues to return when run_jql is true (default: 20, max: 50)"}
					},
					"required":["filter_id"]
				}`),
			},
		})

		// Confluence tools — share the same Atlassian client as Jira.
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSearchConfluencePages,
				Description: "Search Confluence pages using CQL (Confluence Query Language). Useful for finding documentation, runbooks, architecture decision records, and knowledge-base articles. Common CQL examples: 'text ~ \"deployment guide\"', 'space = DEV AND title ~ \"runbook\"', 'label = \"architecture\" AND type = page'. Returns page IDs, titles, and links — use get_confluence_page to fetch the full content of a matching page.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"cql":{"type":"string","description":"CQL query (e.g. 'text ~ \"kubernetes\" AND space = ENG')"},
						"limit":{"type":"integer","description":"Max results (default 10, max 25)"}
					},
					"required":["cql"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolGetConfluencePage,
				Description: "Retrieve a Confluence page. Accepts a numeric page ID, a full Confluence page URL, or a Confluence short/tiny link (e.g. https://site.atlassian.net/wiki/x/AQAF3Q). Returns the page title, a web link and the body in storage/XHTML format. A long body comes in parts: each part ends with the characters it holds and, while the page goes on, the offset_chars that reads the next part. What is past a part's end is not missing; read on before concluding something is not on the page. Use search_confluence_pages first if you need to find a page by title or content.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"page_id":{"type":"string","description":"Confluence page ID (numeric), full page URL, or tiny/short link URL (e.g. 'https://site.atlassian.net/wiki/x/AQAF3Q')"},
						"offset_chars":{"type":"integer","description":"Characters of the body to skip, to read on from where an earlier part ended. Pass the offset_chars that part gave."},
						"max_chars":{"type":"integer","description":"Most characters of the body returned (default 12000, at most 50000)."}
					},
					"required":["page_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolListConfluenceSpaces,
				Description: "List all Confluence spaces visible to the bot. Useful for discovering available spaces before searching for pages. Returns space keys, names, and types.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolCreateConfluencePage,
				Description: "Create a new Confluence page in a specified space. Use this when the user asks to create documentation, write a guide, or generate a wiki page. The body should be in Confluence storage format (XHTML). You can use basic HTML tags: <h1>-<h6> for headings, <p> for paragraphs, <ul>/<ol>/<li> for lists, <table>/<tr>/<th>/<td> for tables, <code> for inline code, <ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[...]]></ac:plain-text-body></ac:structured-macro> for code blocks, <strong> for bold, <em> for italic, and <a href=\"url\">text</a> for links.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"space_key":{"type":"string","description":"Confluence space key (e.g. 'DO', 'ENG'). Use list_confluence_spaces to discover available spaces."},
						"title":{"type":"string","description":"Page title."},
						"body":{"type":"string","description":"Page body in Confluence storage format (XHTML). Use HTML tags for formatting."},
						"parent_id":{"type":"string","description":"Optional parent page ID to nest under. Use search_confluence_pages or get_confluence_page to find the parent page ID."},
						` + attachmentsParam("Each is uploaded to the new page as an attachment.") + `
					},
					"required":["space_key","title","body"]
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executeAtlassianTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolCreateJiraTicket:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Project         string                 `json:"project"`
			Summary         string                 `json:"summary"`
			Description     string                 `json:"description"`
			IssueType       string                 `json:"issue_type"`
			Labels          []string               `json:"labels"`
			Assignee        string                 `json:"assignee"`
			AccountID       string                 `json:"account_id"`
			Team            string                 `json:"team"`
			UseActiveSprint bool                   `json:"use_active_sprint"`
			UseNextSprint   bool                   `json:"use_next_sprint"`
			Fields          map[string]interface{} `json:"fields"`
			Attachments     []string               `json:"attachments"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.UseActiveSprint && args.UseNextSprint {
			return "Error: set use_active_sprint or use_next_sprint, not both.", true
		}
		files, errMsg := h.pickFiles(ctx, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		args.Description = h.mark(userID).SignMarkdown(args.Description)
		if h.currentChannelID != "" && h.currentThreadTS != "" {
			if permalink, err := h.slackClient.GetPermalink(h.currentChannelID, h.currentThreadTS); err == nil && permalink != "" {
				args.Description += fmt.Sprintf(" | [Slack message](%s)", permalink)
			}
		}

		// Resolve assignee. Prefer an explicit account_id (skips fuzzy search
		// and any silent mismatches); fall back to name-based search otherwise.
		var assigneeID string
		if args.AccountID != "" {
			assigneeID = args.AccountID
			callLogger(userID, channelID).Info("using the assignee account id that was given", accountAttr(assigneeID))
		} else if args.Assignee != "" {
			project := args.Project
			users, err := h.jiraClient.SearchAssignableUsers(args.Assignee, project)
			if err != nil {
				callLogger(userID, channelID).Warn("Jira user search failed", logs.QueryAttr(args.Assignee), logs.ErrAttr(err))
			} else if len(users) > 0 {
				best, isGood := atlassian.BestUserMatch(users, args.Assignee)
				if isGood {
					assigneeID = best.AccountID
					callLogger(userID, channelID).Info("assignee resolved to a Jira user", logs.QueryAttr(args.Assignee), logs.NameAttr(best.DisplayName), accountAttr(assigneeID))
				} else {
					callLogger(userID, channelID).Info("Jira user search found nobody who matches well", logs.QueryAttr(args.Assignee), logs.CountAttr(len(users)), logs.NameAttr(users[0].DisplayName))
				}
			} else {
				callLogger(userID, channelID).Info("no Jira user found", logs.QueryAttr(args.Assignee))
			}
		}

		// Resolve team name independently.
		var teamFieldID string
		var teamID string
		var teamDisplayName string
		if args.Team != "" {
			fid, tid, dname, err := h.jiraClient.ResolveTeam(args.Team)
			if err != nil {
				callLogger(userID, channelID).Warn("Jira team could not be resolved", logs.QueryAttr(args.Team), logs.ErrAttr(err))
			} else {
				teamFieldID = fid
				teamID = tid
				teamDisplayName = dname
				callLogger(userID, channelID).Info("Jira team resolved", logs.QueryAttr(args.Team), teamAttr(teamDisplayName), logs.FieldAttr(teamFieldID))
			}
		}

		// The reporter is the person who asked. An unattended run has nobody, so
		// Jira defaults the reporter to the Arbetern service account.
		var reporterID, reporterName string
		if !h.unattended {
			reporterID, reporterName = h.resolveRequesterReporter(userID)
			if reporterID != "" {
				callLogger(userID, channelID).Info("setting the Jira reporter to the requester", logs.NameAttr(reporterName), accountAttr(reporterID))
			} else {
				callLogger(userID, channelID).Info("the requester could not be resolved to a Jira account, so the reporter is the service account")
			}
		}

		createInput := atlassian.CreateIssueInput{
			Project:     args.Project,
			Summary:     args.Summary,
			Description: args.Description,
			IssueType:   args.IssueType,
			Labels:      args.Labels,
			AssigneeID:  assigneeID,
			ReporterID:  reporterID,
			Fields:      args.Fields,
		}
		issue, err := h.jiraClient.CreateIssue(createInput)
		if err != nil && reporterID != "" && strings.Contains(strings.ToLower(err.Error()), "reporter") {
			// The service account likely lacks the "Modify Reporter" permission
			// (a separate Jira permission from Create Issues), so Jira rejected
			// the reporter field. Retry without it rather than failing the whole
			// request: the ticket is still created (reporter defaults to the
			// service account) and the gap is logged so an operator can grant
			// the permission to restore human attribution.
			callLogger(userID, channelID).Warn("Jira rejected the reporter on create, retrying without it: the service account needs Modify Reporter to attribute tickets to the requester", logs.ErrAttr(err))
			createInput.ReporterID = ""
			reporterName = ""
			issue, err = h.jiraClient.CreateIssue(createInput)
		}
		if err != nil {
			return fmt.Sprintf("Error creating Jira ticket: %v", err), true
		}

		// Set team if resolved (update after creation since team is a custom field).
		if teamFieldID != "" && teamID != "" {
			if err := h.jiraClient.SetTeamField(issue.Key, teamFieldID, teamID); err != nil {
				callLogger(userID, channelID).Warn("the team could not be set on a Jira issue", teamAttr(teamDisplayName), logs.TicketAttr(issue.Key), logs.ErrAttr(err))
			} else {
				callLogger(userID, channelID).Info("team set on a Jira issue", teamAttr(teamDisplayName), logs.TicketAttr(issue.Key))
			}
		}

		// Drop into the active or next sprint if requested. Done post-create because
		// the Sprint custom field id has to be discovered first and Jira
		// Cloud rejects sprint writes inside the create payload on some
		// instances; the update path is the reliable one.
		var sprintLine string
		if args.UseActiveSprint || args.UseNextSprint {
			sprint, which, err := h.lookupJiraSprint(args.Project, 0, args.UseNextSprint)
			switch {
			case err != nil:
				callLogger(userID, channelID).Warn("sprint lookup failed", logs.KindAttr(which), logs.TicketAttr(issue.Key), logs.ErrAttr(err))
				sprintLine = fmt.Sprintf("\nSprint: not set, the %s sprint lookup failed: %v", which, err)
			case sprint == nil:
				callLogger(userID, channelID).Info("no sprint found for the project of a Jira issue", logs.KindAttr(which), logs.TicketAttr(issue.Key))
				sprintLine = fmt.Sprintf("\nSprint: not set, the project has no %s sprint", which)
			default:
				if err := h.jiraClient.SetSprintField(issue.Key, sprint.ID); err != nil {
					callLogger(userID, channelID).Warn("the sprint could not be set on a Jira issue", sprintAttr(sprint.ID), logs.TicketAttr(issue.Key), logs.ErrAttr(err))
					sprintLine = fmt.Sprintf("\nSprint: not set, adding it to %s sprint %q failed: %v", which, sprint.Name, err)
				} else {
					callLogger(userID, channelID).Info("Jira issue added to a sprint", logs.TicketAttr(issue.Key), logs.KindAttr(which), logs.NameAttr(sprint.Name), sprintAttr(sprint.ID))
					sprintLine = fmt.Sprintf("\nSprint: %s (the %s sprint)", sprint.Name, which)
				}
			}
		}

		callLogger(userID, channelID).Info("Jira ticket created", logs.TicketAttr(issue.Key), logs.URLAttr(issue.Browse))
		result := fmt.Sprintf("Jira ticket created: *%s* — %s\nSummary: %s", issue.Key, issue.Browse, args.Summary)
		if reporterName != "" {
			result += fmt.Sprintf("\nReporter: %s (the requesting user)", reporterName)
		}
		return result + sprintLine + h.attachedToIssue(ctx, userID, channelID, issue.Key, files), true

	case ToolListJiraProjects:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		projects, err := h.jiraClient.ListProjects()
		if err != nil {
			return fmt.Sprintf("Error listing Jira projects: %v", err), true
		}
		if len(projects) == 0 {
			return "No Jira projects found.", true
		}
		callLogger(userID, channelID).Info("listed Jira projects", logs.CountAttr(len(projects)))
		return fmt.Sprintf("Jira projects (%d):\n%s", len(projects), strings.Join(projects, "\n")), true

	case ToolSearchJiraIssues:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			JQL        string   `json:"jql"`
			MaxResults int      `json:"max_results"`
			Fields     []string `json:"fields"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		issues, err := h.jiraClient.SearchIssuesJQL(args.JQL, min(args.MaxResults, 50), args.Fields...)
		if err != nil {
			return fmt.Sprintf("Error searching Jira issues: %v", err), true
		}
		if len(issues) == 0 {
			return fmt.Sprintf("No issues found for JQL: %s", args.JQL), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Found %d issues:\n\n", len(issues))
		for _, i := range issues {
			fmt.Fprintf(&sb, "• *%s* — %s\n  Status: %s | Type: %s | Priority: %s\n  Assignee: %s", i.Key, i.Summary, i.Status, i.IssueType, i.Priority, i.Assignee)
			if i.Team != "" {
				fmt.Fprintf(&sb, " | Team: %s", i.Team)
			}
			if i.Sprint != "" {
				fmt.Fprintf(&sb, " | Sprint: %s", i.Sprint)
			}
			fmt.Fprintf(&sb, " | Updated: %s\n  URL: %s\n", i.Updated, i.Browse)
			for _, f := range i.Extra {
				fmt.Fprintf(&sb, "  %s\n", jiraFieldLine(f))
			}
			if i.Description != "" {
				desc := i.Description
				if len(desc) > 500 {
					desc = text.TruncatePlain(desc, 500) + "... (truncated)"
				}
				fmt.Fprintf(&sb, "  Description: %s\n", desc)
			}
			sb.WriteString("\n")
		}
		callLogger(userID, channelID).Info("searched Jira issues", logs.CountAttr(len(issues)))
		return sb.String(), true

	case ToolGetJiraIssue:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey string   `json:"issue_key"`
			Fields   []string `json:"fields"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		issue, err := h.jiraClient.GetIssue(args.IssueKey, args.Fields...)
		if err != nil {
			return fmt.Sprintf("Error getting Jira issue: %v", err), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "*%s* — %s\n", issue.Key, issue.Summary)
		fmt.Fprintf(&sb, "Status: %s | Type: %s | Priority: %s\n", issue.Status, issue.IssueType, issue.Priority)
		fmt.Fprintf(&sb, "Assignee: %s | Reporter: %s\n", issue.Assignee, issue.Reporter)
		if issue.Team != "" {
			fmt.Fprintf(&sb, "Team: %s\n", issue.Team)
		}
		if issue.Sprint != "" {
			fmt.Fprintf(&sb, "Sprint: %s\n", issue.Sprint)
		}
		fmt.Fprintf(&sb, "Updated: %s\n", issue.Updated)
		if len(issue.Labels) > 0 {
			fmt.Fprintf(&sb, "Labels: %s\n", strings.Join(issue.Labels, ", "))
		}
		for _, f := range issue.Extra {
			fmt.Fprintf(&sb, "%s\n", jiraFieldLine(f))
		}
		fmt.Fprintf(&sb, "URL: %s\n", issue.Browse)
		if issue.Description != "" {
			fmt.Fprintf(&sb, "\nDescription:\n%s\n", issue.Description)
		} else {
			fmt.Fprintf(&sb, "\nDescription: (empty)\n")
		}
		callLogger(userID, channelID).Info("fetched a Jira issue", logs.TicketAttr(args.IssueKey))
		return sb.String(), true

	case ToolGetJiraLabelAuthor:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey string `json:"issue_key"`
			Label    string `json:"label"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		changes, err := h.jiraClient.GetLabelChangeHistory(args.IssueKey, args.Label)
		if err != nil {
			return fmt.Sprintf("Error getting Jira label history: %v", err), true
		}
		label := strings.TrimSpace(args.Label)
		if len(changes) == 0 {
			if label != "" {
				return fmt.Sprintf("No changelog entry adds or removes label %q on %s. The label may predate the available history, or it was set at creation without a recorded change. Do NOT attribute it to the workflow creator or the issue reporter/assignee — leave the author unresolved.", label, args.IssueKey), true
			}
			return fmt.Sprintf("No label changes are recorded in the changelog of %s. Do NOT guess an author from the reporter, assignee, or workflow creator — leave it unresolved.", args.IssueKey), true
		}
		var sb strings.Builder
		if label != "" {
			fmt.Fprintf(&sb, "Label-change history for %q on %s (oldest first):\n", label, args.IssueKey)
		} else {
			fmt.Fprintf(&sb, "Label-change history for %s (oldest first):\n", args.IssueKey)
		}
		var lastAdd *atlassian.LabelChange
		for i := range changes {
			ch := changes[i]
			emailPart := ""
			if ch.Email != "" {
				emailPart = ", email=" + ch.Email
			}
			fmt.Fprintf(&sb, "- %s %q by %s (accountId=%s%s) at %s\n",
				ch.Action, ch.Label, ch.Author, ch.AccountID, emailPart, ch.Created)
			if ch.Action == "added" {
				lastAdd = &changes[i]
			}
		}
		if lastAdd != nil {
			emailPart := ""
			if lastAdd.Email != "" {
				emailPart = ", email=" + lastAdd.Email
			}
			fmt.Fprintf(&sb, "\nMost recent ADD: %s (accountId=%s%s) at %s. Attribute the label to THIS person. If this person is the arbetern automation/bot account, fall back to the most recent ADD by a human instead.\n",
				lastAdd.Author, lastAdd.AccountID, emailPart, lastAdd.Created)
		} else {
			fmt.Fprintf(&sb, "\nNo ADD entry found (only removals). Leave the author unresolved rather than guessing.\n")
		}
		callLogger(userID, channelID).Info("fetched the label history of a Jira issue", logs.TicketAttr(args.IssueKey), logs.CountAttr(len(changes)))
		return sb.String(), true

	case ToolUpdateJiraIssue:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey     string         `json:"issue_key"`
			Summary      string         `json:"summary"`
			Description  string         `json:"description"`
			Labels       []string       `json:"labels"`
			RemoveLabels []string       `json:"remove_labels"`
			Priority     string         `json:"priority"`
			AccountID    string         `json:"account_id"`
			Fields       map[string]any `json:"fields"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		var edits []atlassian.FieldEdit
		given := func(ok bool, field string, op atlassian.EditOp, value any) {
			if ok {
				edits = append(edits, atlassian.FieldEdit{Field: field, Op: op, Value: value})
			}
		}
		given(args.Summary != "", "summary", atlassian.EditSet, args.Summary)
		given(args.Description != "", "description", atlassian.EditSet, args.Description)
		given(len(args.Labels) > 0, "labels", atlassian.EditAdd, args.Labels)
		given(len(args.RemoveLabels) > 0, "labels", atlassian.EditRemove, args.RemoveLabels)
		given(args.Priority != "", "priority", atlassian.EditSet, args.Priority)
		given(args.AccountID != "", "assignee", atlassian.EditSet, args.AccountID)
		edits = append(edits, jiraFieldEdits(args.Fields)...)
		if len(edits) == 0 {
			return "Error: nothing to change; pass summary, description, labels, remove_labels, priority, account_id or fields.", true
		}
		res, err := h.jiraClient.UpdateIssue(args.IssueKey, edits, h.mark(userID))
		if rejected, ok := errors.AsType[*atlassian.EditRejected](err); ok {
			return fmt.Sprintf("Error: %s was not changed: %v", cmp.Or(args.IssueKey, "the issue"), rejected), true
		}
		if err != nil {
			return fmt.Sprintf("Error updating %s: %v", args.IssueKey, err), true
		}
		ids := make([]string, len(res.Fields))
		for i, f := range res.Fields {
			ids[i] = f.ID
		}
		callLogger(userID, channelID).Info("updated a Jira issue", logs.TicketAttr(res.Key), logs.FieldsAttr(ids), changedAttr(res.Changed))
		return jiraUpdateText(res), true

	case ToolTransitionJiraIssue:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey   string `json:"issue_key"`
			Status     string `json:"status"`
			Resolution string `json:"resolution"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		issueKey, status, resolution := strings.TrimSpace(args.IssueKey), strings.TrimSpace(args.Status), strings.TrimSpace(args.Resolution)
		if issueKey == "" || status == "" {
			return "Error: issue_key and status are both required.", true
		}
		current, transitions, err := h.jiraClient.IssueTransitions(issueKey)
		if err != nil {
			return fmt.Sprintf("Error reading the transitions of %s: %v", issueKey, err), true
		}
		if strings.EqualFold(current.Name, status) {
			return fmt.Sprintf("%s is already in %s; nothing changed.", issueKey, current.Name), true
		}
		matches := jiraTransitionsTo(transitions, status)
		switch {
		case len(transitions) == 0:
			return fmt.Sprintf("Error: %s has no transition from %s that the Jira account can take. The status may be final, or the account may lack the Transition Issues permission in this project.", issueKey, current.Name), true
		case len(matches) == 0:
			return fmt.Sprintf("Error: %s has no transition to %q from %s. Available: %s.", issueKey, status, current.Name, jiraTransitionList(transitions)), true
		case len(matches) > 1:
			return fmt.Sprintf("Error: several transitions from %s match %q: %s. Call again with the name of the one to take.", current.Name, status, jiraTransitionList(matches)), true
		}
		t := matches[0]
		if err := h.jiraClient.TransitionIssue(issueKey, t.ID, resolution); err != nil {
			return fmt.Sprintf("Error moving %s to %s: %v", issueKey, t.To.Name, err), true
		}
		callLogger(userID, channelID).Info("moved a Jira issue", logs.TicketAttr(issueKey), fromStateAttr(current.Name), logs.StateAttr(t.To.Name), transitionAttr(t.Name))
		moved := fmt.Sprintf("Moved %s from %s to %s", issueKey, current.Name, t.To.Name)
		if !strings.EqualFold(t.Name, t.To.Name) {
			moved += " through " + t.Name
		}
		if resolution != "" {
			moved += " with resolution " + resolution
		}
		return moved + ".", true

	case ToolAssignJiraActiveSprint, ToolAssignJiraNextSprint:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey string  `json:"issue_key"`
			Project  string  `json:"project"`
			BoardID  flexInt `json:"board_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		issueKey := strings.TrimSpace(args.IssueKey)
		if issueKey == "" {
			return "Error: issue_key is required.", true
		}
		project := strings.TrimSpace(args.Project)
		if project == "" {
			if i := strings.Index(issueKey, "-"); i > 0 {
				project = issueKey[:i]
			}
		}
		if project == "" {
			return "Error: could not determine project from issue_key; pass project explicitly.", true
		}
		sprint, which, err := h.lookupJiraSprint(project, int(args.BoardID), name == ToolAssignJiraNextSprint)
		if err != nil {
			return fmt.Sprintf("Error resolving %s sprint for project %s: %v", which, project, err), true
		}
		if sprint == nil {
			return fmt.Sprintf("No %s sprint on project %s — nothing to assign.", which, project), true
		}
		// Skip if the issue is already in the named sprint.
		if issue, err := h.jiraClient.GetIssue(issueKey); err == nil && strings.EqualFold(issue.Sprint, sprint.Name) {
			return fmt.Sprintf("%s is already in %s sprint %q (id %d) — no change.", issueKey, which, sprint.Name, sprint.ID), true
		}
		if err := h.jiraClient.SetSprintField(issueKey, sprint.ID); err != nil {
			return fmt.Sprintf("Error assigning %s to %s sprint %q (id %d): %v", issueKey, which, sprint.Name, sprint.ID, err), true
		}
		callLogger(userID, channelID).Info("Jira issue assigned to a sprint", logs.TicketAttr(issueKey), logs.KindAttr(which), logs.NameAttr(sprint.Name), sprintAttr(sprint.ID), logs.JiraProjectAttr(project))
		return fmt.Sprintf("Assigned %s to %s sprint %q (id %d).", issueKey, which, sprint.Name, sprint.ID), true

	case ToolAssignJiraTeam:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey string `json:"issue_key"`
			TeamID   string `json:"team_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		issueKey := strings.TrimSpace(args.IssueKey)
		teamID := strings.TrimSpace(args.TeamID)
		if issueKey == "" || teamID == "" {
			return "Error: issue_key and team_id are both required.", true
		}
		fields, err := h.jiraClient.FindTeamFields()
		if err != nil || len(fields) == 0 {
			return fmt.Sprintf("Error discovering Team field on Jira instance: %v", err), true
		}
		fieldID := fields[0].ID
		if err := h.jiraClient.SetTeamField(issueKey, fieldID, teamID); err != nil {
			return fmt.Sprintf("Error setting team %s on %s: %v", teamID, issueKey, err), true
		}
		callLogger(userID, channelID).Info("Jira issue assigned to a team", logs.TicketAttr(issueKey), teamAttr(teamID), logs.FieldAttr(fieldID))
		return fmt.Sprintf("Assigned %s to team %s.", issueKey, teamID), true

	case ToolAddJiraComment:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey    string   `json:"issue_key"`
			Body        string   `json:"body"`
			Attachments []string `json:"attachments"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		files, errMsg := h.pickFiles(ctx, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		body := args.Body
		var attached string
		if len(files) > 0 {
			if err := h.attachToIssue(ctx, args.IssueKey, files); err != nil {
				return fmt.Sprintf("Error attaching to %s: %v. Nothing was commented.", args.IssueKey, err), true
			}
			callLogger(userID, channelID).Info("attached files to a Jira issue", logs.TicketAttr(args.IssueKey), logs.CountAttr(len(files)), logs.BytesAttr(totalSize(files)))
			body = strings.TrimSpace(body + "\n\nAttached: " + quotedFiles(files, "`"))
			attached = " Attached: " + fileSummary(files) + "."
		}
		if strings.TrimSpace(body) != "" {
			body = h.mark(userID).SignMarkdown(body)
		}
		comment, err := h.jiraClient.AddComment(args.IssueKey, body)
		if err != nil {
			if attached != "" {
				return fmt.Sprintf("Error adding comment to %s: %v. The files are attached to the issue; comment again without 'attachments'.", args.IssueKey, err), true
			}
			return fmt.Sprintf("Error adding comment to %s: %v", args.IssueKey, err), true
		}
		callLogger(userID, channelID).Info("added a Jira comment", logs.CommentAttr(comment.ID), logs.TicketAttr(args.IssueKey))
		return fmt.Sprintf("Comment added to %s (id %s) by %s.%s", args.IssueKey, comment.ID, comment.Author.DisplayName, attached), true

	case ToolListJiraComments:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey string `json:"issue_key"`
			Limit    int    `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		comments, err := h.jiraClient.ListComments(args.IssueKey, args.Limit)
		if err != nil {
			return fmt.Sprintf("Error listing comments on %s: %v", args.IssueKey, err), true
		}
		if len(comments) == 0 {
			return fmt.Sprintf("No comments on %s.", args.IssueKey), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Comments on %s (newest first, %d):\n", args.IssueKey, len(comments))
		for _, c := range comments {
			body := strings.TrimSpace(c.Body)
			if len(body) > 800 {
				body = text.TruncatePlain(body, 800) + "…"
			}
			fmt.Fprintf(&sb, "\n— %s (%s) [%s]\n%s\n", c.Author.DisplayName, c.Created, c.ID, body)
		}
		callLogger(userID, channelID).Info("listed the comments of a Jira issue", logs.CountAttr(len(comments)), logs.TicketAttr(args.IssueKey))
		return sb.String(), true

	case ToolGetJiraComment:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			IssueKey  string `json:"issue_key"`
			CommentID string `json:"comment_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		c, err := h.jiraClient.GetComment(args.IssueKey, args.CommentID)
		if err != nil {
			return fmt.Sprintf("Error reading comment %s on %s: %v", args.CommentID, args.IssueKey, err), true
		}
		callLogger(userID, channelID).Info("read a Jira comment", logs.CommentAttr(c.ID), logs.TicketAttr(args.IssueKey))
		return fmt.Sprintf("Comment %s on %s by %s (%s):\n%s", c.ID, args.IssueKey, c.Author.DisplayName, c.Created, c.Body), true

	case ToolLinkJiraIssues:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			InwardKey  string `json:"inward_key"`
			OutwardKey string `json:"outward_key"`
			LinkType   string `json:"link_type"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if err := h.jiraClient.LinkIssues(args.InwardKey, args.OutwardKey, args.LinkType); err != nil {
			return fmt.Sprintf("Error linking %s → %s as %q: %v", args.InwardKey, args.OutwardKey, args.LinkType, err), true
		}
		callLogger(userID, channelID).Info("linked two Jira issues", logs.TicketAttr(args.InwardKey), linkedTicketAttr(args.OutwardKey), logs.KindAttr(args.LinkType))
		return fmt.Sprintf("Linked %s → %s as %q.", args.InwardKey, args.OutwardKey, args.LinkType), true

	case ToolResolveJiraTeam:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			TeamName string `json:"team_name"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		// First discover the JQL clause name for the Team field.
		fields, err := h.jiraClient.FindTeamFields()
		if err != nil {
			return fmt.Sprintf("Error discovering Team field: %v", err), true
		}
		jqlClause := fields[0].JQLName
		// Then resolve the team name to its UUID.
		_, teamID, displayName, err := h.jiraClient.ResolveTeam(args.TeamName)
		if err != nil {
			return fmt.Sprintf("Error resolving team %q: %v. Try a different team name spelling.", args.TeamName, err), true
		}
		callLogger(userID, channelID).Info("Jira team resolved", logs.QueryAttr(args.TeamName), teamAttr(teamID), clauseAttr(jqlClause))
		return fmt.Sprintf("Team resolved:\n  Display Name: %s\n  Team UUID: %s\n  JQL Clause: %s\n\nUse in JQL: \"%s\" = \"%s\"\nExample: \"%s\" = \"%s\" AND status = \"In Progress\" ORDER BY priority DESC", displayName, teamID, jqlClause, jqlClause, teamID, jqlClause, teamID), true

	case ToolResolveJiraUser:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}

		// Multi-strategy search: email first (most reliable), then full name, then individual name parts.
		type attempt struct {
			label string
			query string
		}
		var attempts []attempt
		if args.Email != "" {
			attempts = append(attempts, attempt{"email", args.Email})
		}
		if args.Name != "" {
			attempts = append(attempts, attempt{"full name", args.Name})
			// Also try individual name parts (first name, last name) since Jira's
			// /user/search often matches prefixes, and "Jane Doe" as a single
			// query may fail while "Jane" succeeds.
			parts := strings.Fields(args.Name)
			if len(parts) > 1 {
				for _, p := range parts {
					attempts = append(attempts, attempt{"name part", p})
				}
			}
		}

		var users []atlassian.JiraUser
		var matchLabel string
		for _, a := range attempts {
			result, err := h.jiraClient.SearchUsersGeneral(a.query)
			if err != nil {
				callLogger(userID, channelID).Warn("Jira user search failed", strategyAttr(a.label), logs.QueryAttr(a.query), logs.ErrAttr(err))
				continue
			}
			if len(result) > 0 {
				users = result
				matchLabel = a.label
				callLogger(userID, channelID).Info("Jira user search answered", strategyAttr(a.label), logs.QueryAttr(a.query), logs.CountAttr(len(result)))
				break
			}
			callLogger(userID, channelID).Info("Jira user search found nobody, trying the next strategy", strategyAttr(a.label), logs.QueryAttr(a.query))
		}

		if len(users) == 0 {
			// Final fallback: reverse-lookup via project issues. This works even when
			// the service account lacks "Browse users and groups" global permission,
			// because the issue search endpoint returns assignee accountIds.
			callLogger(userID, channelID).Info("every user search found nobody, looking through issues instead", logs.QueryAttr(args.Name))
			issueUsers, err := h.jiraClient.ResolveUserViaIssues(args.Name)
			if err != nil {
				callLogger(userID, channelID).Warn("looking for a user through issues failed", logs.ErrAttr(err))
			} else if len(issueUsers) > 0 {
				users = issueUsers
				matchLabel = "issue assignee reverse lookup"
				callLogger(userID, channelID).Info("looked for a user through issues", logs.CountAttr(len(users)), logs.QueryAttr(args.Name))
			}
		}

		if len(users) == 0 {
			return fmt.Sprintf("No Jira users found matching name=%q email=%q after trying all search strategies (user search + issue reverse lookup). Verify the user exists in Jira and has issues assigned in project.", args.Name, args.Email), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Found %d Jira user(s) (matched by %s):\n", len(users), matchLabel)
		for i, u := range users {
			if i >= 5 {
				fmt.Fprintf(&sb, "  ... and %d more\n", len(users)-5)
				break
			}
			fmt.Fprintf(&sb, "  • %s (accountId: %s, active: %v)\n", u.DisplayName, u.AccountID, u.Active)
		}
		fmt.Fprintf(&sb, "\nUse the accountId in JQL queries like: assignee = \"%s\"\n", users[0].AccountID)
		callLogger(userID, channelID).Info("Jira user resolved", logs.QueryAttr(args.Name), logs.NameAttr(users[0].DisplayName), accountAttr(users[0].AccountID), strategyAttr(matchLabel))
		return sb.String(), true

	// ---- Dashboard & Filter tools ----

	case ToolGetJiraDashboard:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			DashboardID string `json:"dashboard_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.DashboardID == "" {
			return "Error: dashboard_id is required.", true
		}
		dash, err := h.jiraClient.GetDashboard(args.DashboardID)
		if err != nil {
			return fmt.Sprintf("Error fetching dashboard: %v", err), true
		}
		gadgets, gadgetErr := h.jiraClient.GetDashboardGadgets(args.DashboardID)

		var sb2 strings.Builder
		fmt.Fprintf(&sb2, "*Dashboard: %s* (ID: %s)\n", dash.Name, dash.ID)
		if dash.Description != "" {
			fmt.Fprintf(&sb2, "Description: %s\n", dash.Description)
		}
		fmt.Fprintf(&sb2, "Owner: %s\n", dash.Owner.DisplayName)
		if dash.View != "" {
			fmt.Fprintf(&sb2, "URL: %s\n", dash.View)
		}

		if gadgetErr != nil {
			fmt.Fprintf(&sb2, "\nGadgets: could not fetch (%v)\n", gadgetErr)
		} else if len(gadgets) == 0 {
			fmt.Fprintf(&sb2, "\nGadgets: none\n")
		} else {
			fmt.Fprintf(&sb2, "\nGadgets (%d):\n", len(gadgets))
			for _, g := range gadgets {
				title := g.Title
				if title == "" {
					title = g.ModuleKey
				}
				if title == "" {
					title = "(untitled)"
				}
				fmt.Fprintf(&sb2, "  • %s (row %d, col %d)", title, g.Position.Row, g.Position.Column)
				if g.Color != "" {
					fmt.Fprintf(&sb2, " [%s]", g.Color)
				}
				sb2.WriteString("\n")
			}
		}
		callLogger(userID, channelID).Info("fetched a Jira dashboard", jiraDashboardAttr(args.DashboardID), logs.NameAttr(dash.Name), logs.CountAttr(len(gadgets)))
		return sb2.String(), true

	case ToolGetJiraFilter:
		if errMsg := requireReady("Jira", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			FilterID   string `json:"filter_id"`
			RunJQL     *bool  `json:"run_jql"`
			MaxResults int    `json:"max_results"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.FilterID == "" {
			return "Error: filter_id is required.", true
		}
		filter, err := h.jiraClient.GetFilter(args.FilterID)
		if err != nil {
			return fmt.Sprintf("Error fetching filter: %v", err), true
		}

		var sb3 strings.Builder
		fmt.Fprintf(&sb3, "*Filter: %s* (ID: %s)\n", filter.Name, filter.ID)
		if filter.Description != "" {
			fmt.Fprintf(&sb3, "Description: %s\n", filter.Description)
		}
		fmt.Fprintf(&sb3, "Owner: %s\n", filter.Owner.DisplayName)
		fmt.Fprintf(&sb3, "JQL: `%s`\n", filter.JQL)
		if filter.ViewURL != "" {
			fmt.Fprintf(&sb3, "URL: %s\n", filter.ViewURL)
		}

		// Default run_jql to true.
		runJQL := args.RunJQL == nil || *args.RunJQL
		if runJQL && filter.JQL != "" {
			maxResults := args.MaxResults
			if maxResults <= 0 {
				maxResults = 20
			}
			if maxResults > 50 {
				maxResults = 50
			}
			issues, searchErr := h.jiraClient.SearchIssuesJQL(filter.JQL, maxResults)
			if searchErr != nil {
				fmt.Fprintf(&sb3, "\nFilter JQL execution failed: %v\n", searchErr)
			} else if len(issues) == 0 {
				fmt.Fprintf(&sb3, "\nFilter JQL returned 0 issues.\n")
			} else {
				fmt.Fprintf(&sb3, "\nFilter results (%d issues):\n\n", len(issues))
				for _, i := range issues {
					fmt.Fprintf(&sb3, "• *%s* — %s\n  Status: %s | Type: %s | Priority: %s\n  Assignee: %s", i.Key, i.Summary, i.Status, i.IssueType, i.Priority, i.Assignee)
					if i.Team != "" {
						fmt.Fprintf(&sb3, " | Team: %s", i.Team)
					}
					if i.Sprint != "" {
						fmt.Fprintf(&sb3, " | Sprint: %s", i.Sprint)
					}
					fmt.Fprintf(&sb3, " | Updated: %s\n  URL: %s\n\n", i.Updated, i.Browse)
				}
			}
		}
		callLogger(userID, channelID).Info("fetched a Jira filter", jiraFilterAttr(args.FilterID), logs.NameAttr(filter.Name), logs.QueryAttr(filter.JQL))
		return sb3.String(), true

	// ---- Confluence tools ----

	case ToolSearchConfluencePages:
		if errMsg := requireReady("Atlassian", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			CQL   string `json:"cql"`
			Limit int    `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.CQL == "" {
			return "Error: cql is required.", true
		}
		if args.Limit <= 0 {
			args.Limit = 10
		}
		results, err := h.jiraClient.SearchConfluencePages(args.CQL, args.Limit)
		if err != nil {
			return fmt.Sprintf("Error searching Confluence: %v", err), true
		}
		if len(results) == 0 {
			return fmt.Sprintf("No Confluence pages found matching CQL: %s", args.CQL), true
		}
		callLogger(userID, channelID).Info("searched Confluence", logs.QueryAttr(args.CQL), logs.CountAttr(len(results)))
		var sb2 strings.Builder
		fmt.Fprintf(&sb2, "Found %d Confluence page(s):\n", len(results))
		for _, r := range results {
			link := r.WebURL
			if link == "" {
				link = "(no link)"
			}
			fmt.Fprintf(&sb2, "  • [%s] %s (id: %s) — %s\n", r.Type, r.Title, r.ID, link)
		}
		return sb2.String(), true

	case ToolGetConfluencePage:
		if errMsg := requireReady("Atlassian", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			PageID      string  `json:"page_id"`
			OffsetChars flexInt `json:"offset_chars"`
			MaxChars    flexInt `json:"max_chars"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.PageID == "" {
			return "Error: page_id is required.", true
		}
		// Resolve URL or tiny link to numeric page ID.
		pageID, err := atlassian.ResolveConfluencePageID(args.PageID)
		if err != nil {
			return fmt.Sprintf("Error resolving Confluence page: %v", err), true
		}
		page, err := h.jiraClient.GetConfluencePage(pageID)
		if err != nil {
			return fmt.Sprintf("Error fetching Confluence page: %v", err), true
		}
		link := page.WebURL
		if link == "" {
			link = "(no link)"
		}
		callLogger(userID, channelID).Info("fetched a Confluence page", confluencePageAttr(page.ID), logs.NameAttr(page.Title))
		return fmt.Sprintf("Page: %s (id: %s, v%d)\nLink: %s\n\n%s", page.Title, page.ID, page.Version, link,
			confluenceBodyPart(page.Body, int(args.OffsetChars), int(args.MaxChars))), true

	case ToolListConfluenceSpaces:
		if errMsg := requireReady("Atlassian", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		spaces, err := h.jiraClient.ListConfluenceSpaces()
		if err != nil {
			return fmt.Sprintf("Error listing Confluence spaces: %v", err), true
		}
		if len(spaces) == 0 {
			return "No Confluence spaces found.", true
		}
		callLogger(userID, channelID).Info("listed Confluence spaces", logs.CountAttr(len(spaces)))
		var sb3 strings.Builder
		fmt.Fprintf(&sb3, "Confluence spaces (%d):\n", len(spaces))
		for _, s := range spaces {
			fmt.Fprintf(&sb3, "  • %s (key: %s, type: %s)\n", s.Name, s.Key, s.Type)
		}
		return sb3.String(), true

	case ToolCreateConfluencePage:
		if errMsg := requireReady("Atlassian", h.jiraClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			SpaceKey    string   `json:"space_key"`
			Title       string   `json:"title"`
			Body        string   `json:"body"`
			ParentID    string   `json:"parent_id"`
			Attachments []string `json:"attachments"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.SpaceKey == "" || args.Title == "" {
			return "Error: space_key and title are required.", true
		}
		files, errMsg := h.pickFiles(ctx, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		result, err := h.jiraClient.CreateConfluencePage(atlassian.CreateConfluencePageInput{
			SpaceKey: args.SpaceKey,
			Title:    args.Title,
			Body:     args.Body,
			ParentID: args.ParentID,
			Mark:     h.mark(userID),
		})
		if err != nil {
			return fmt.Sprintf("Error creating Confluence page: %v", err), true
		}
		callLogger(userID, channelID).Info("created a Confluence page", confluencePageAttr(result.ID), logs.NameAttr(result.Title), spaceAttr(args.SpaceKey))
		var attached string
		if len(files) > 0 {
			err := h.sendFiles(ctx, files, func(out []httpx.File) error { return h.jiraClient.AttachToPage(ctx, result.ID, out) })
			if err != nil {
				callLogger(userID, channelID).Warn("files could not be attached to a Confluence page", confluencePageAttr(result.ID), logs.ErrAttr(err))
				attached = fmt.Sprintf("\nAttachments: not added: %v. The page exists.", err)
			} else {
				attached = "\nAttachments: " + fileSummary(files)
			}
		}
		return fmt.Sprintf("Confluence page created: *%s* (id: %s)\n%s", result.Title, result.ID, result.WebURL) + attached, true

	default:
		return "", false
	}
}

func (h *GeneralHandler) attachToIssue(ctx context.Context, issueKey string, files []SessionFile) error {
	return h.sendFiles(ctx, files, func(out []httpx.File) error {
		_, err := h.jiraClient.AddAttachments(ctx, issueKey, out)
		return err
	})
}

func (h *GeneralHandler) attachedToIssue(ctx context.Context, userID, channelID, issueKey string, files []SessionFile) string {
	if len(files) == 0 {
		return ""
	}
	if err := h.attachToIssue(ctx, issueKey, files); err != nil {
		callLogger(userID, channelID).Warn("files could not be attached to a Jira issue", logs.TicketAttr(issueKey), logs.ErrAttr(err))
		return fmt.Sprintf("\nAttachments: not added: %v. The ticket exists; attach them with add_jira_comment.", err)
	}
	callLogger(userID, channelID).Info("attached files to a Jira issue", logs.TicketAttr(issueKey), logs.CountAttr(len(files)), logs.BytesAttr(totalSize(files)))
	return "\nAttachments: " + fileSummary(files)
}

// resolveJiraReporterByEmail resolves an email address to a Jira accountId for
// the Reporter field via the Jira user search (email is the exact, reliable
// key). It returns empty strings when no Jira account matches. The email is
// never logged (CWE-312).
func (h *GeneralHandler) resolveJiraReporterByEmail(email string) (accountID, displayName string) {
	email = strings.TrimSpace(email)
	if email == "" || h.jiraClient == nil {
		return "", ""
	}
	users, err := h.jiraClient.SearchUsersGeneral(email)
	if err != nil {
		logger.Warn("reporter resolution: Jira user search by email failed", logs.ErrAttr(err))
		return "", ""
	}
	if len(users) > 0 {
		return users[0].AccountID, users[0].DisplayName
	}
	return "", ""
}

// resolveRequesterReporter maps the originating human Slack requester to their
// Jira accountId so a created ticket can record Reporter = the real person who
// asked for it (auditability/compliance). It reuses the Slack email resolver
// chain: Slack user_id → email (users.info) → Jira accountId (email-first, then
// a confident display-name match).
//
// It returns empty strings when the requester cannot be confidently resolved —
// no Slack user id (an unattended run), a profile with no email
// and no unique name match, or no matching Jira account — in which case callers
// leave the reporter unset so Jira defaults it to the bot/service account. The
// requester's email is never logged (CWE-312); only non-sensitive identifiers
// appear in logs.
func (h *GeneralHandler) resolveRequesterReporter(userID string) (accountID, displayName string) {
	userID = strings.TrimSpace(userID)
	if userID == "" || h.slackClient == nil || h.jiraClient == nil {
		return "", ""
	}
	user, err := h.slackClient.GetUserInfo(userID)
	if err != nil {
		logger.Warn("reporter resolution: the Slack profile could not be read", logs.UserAttr(userID), logs.ErrAttr(err))
		return "", ""
	}
	// Email is the most reliable key.
	if id, name := h.resolveJiraReporterByEmail(user.Profile.Email); id != "" {
		return id, name
	}
	// Fallback: resolve by display name, but only accept a confident match so a
	// compliance-sensitive field is never attributed to the wrong person.
	realName := strings.TrimSpace(user.RealName)
	if realName != "" {
		if users, err := h.jiraClient.SearchUsersGeneral(realName); err != nil {
			logger.Warn("reporter resolution: Jira user search by name failed", logs.UserAttr(userID), logs.QueryAttr(realName), logs.ErrAttr(err))
		} else if best, ok := atlassian.BestUserMatch(users, realName); ok {
			return best.AccountID, best.DisplayName
		}
	}
	return "", ""
}

func jiraFieldLine(f atlassian.FieldValue) string {
	label := f.Name
	if f.ID != "" && !strings.EqualFold(f.ID, f.Name) {
		label += " (" + f.ID + ")"
	}
	if f.Missing != "" {
		return label + ": (" + f.Missing + ")"
	}
	value := strings.Join(strings.Fields(f.Text), " ")
	if value == "" {
		return label + ": (empty)"
	}
	return label + ": " + text.Truncate(value, 300)
}

func jiraFieldEdits(fields map[string]any) []atlassian.FieldEdit {
	ops := []atlassian.EditOp{atlassian.EditSet, atlassian.EditAdd, atlassian.EditRemove}
	var edits []atlassian.FieldEdit
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		v := fields[field]
		m, _ := v.(map[string]any)
		opsOnly := len(m) > 0
		for k := range m {
			opsOnly = opsOnly && slices.Contains(ops, atlassian.EditOp(k))
		}
		if !opsOnly {
			edits = append(edits, atlassian.FieldEdit{Field: field, Value: v})
			continue
		}
		for _, op := range ops {
			if val, ok := m[string(op)]; ok {
				edits = append(edits, atlassian.FieldEdit{Field: field, Op: op, Value: val})
			}
		}
	}
	return edits
}

func jiraUpdateText(res *atlassian.IssueUpdate) string {
	var sb strings.Builder
	if res.Changed {
		fmt.Fprintf(&sb, "Updated %s. Fields as Jira now holds them:\n", res.Key)
	} else {
		fmt.Fprintf(&sb, "%s already held every requested value; nothing was written.\n", res.Key)
	}
	for _, f := range res.Fields {
		sb.WriteString(jiraFieldLine(atlassian.FieldValue{Name: f.Name, ID: f.ID, Text: f.After}))
		if f.Before != f.After {
			fmt.Fprintf(&sb, " (was %s)", cmp.Or(text.Truncate(strings.Join(strings.Fields(f.Before), " "), 120), "empty"))
		}
		for _, note := range f.Skipped {
			sb.WriteString("; " + note)
		}
		sb.WriteString("\n")
	}
	sb.WriteString("URL: " + res.Browse)
	return sb.String()
}

func jiraTransitionsTo(ts []atlassian.IssueTransition, want string) []atlassian.IssueTransition {
	var named, leading []atlassian.IssueTransition
	for _, t := range ts {
		switch {
		case strings.EqualFold(t.Name, want):
			named = append(named, t)
		case strings.EqualFold(t.To.Name, want):
			leading = append(leading, t)
		}
	}
	if len(named) > 0 {
		return named
	}
	return leading
}

func jiraTransitionList(ts []atlassian.IssueTransition) string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		if strings.EqualFold(t.Name, t.To.Name) {
			out = append(out, t.To.Name)
		} else {
			out = append(out, t.Name+" → "+t.To.Name)
		}
	}
	return strings.Join(out, ", ")
}

func (h *GeneralHandler) lookupJiraSprint(project string, board int, next bool) (*atlassian.Sprint, string, error) {
	if next {
		sprint, err := h.jiraClient.GetNextSprintForProject(project, board)
		return sprint, "next", err
	}
	sprint, err := h.jiraClient.GetActiveSprintForProject(project, board)
	return sprint, "active", err
}
