package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/catalog"
	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

// dashboardTools returns the LLM tools for creating, listing, and deleting
// dashboards. The tools are only exposed when a registry is configured.
func (h *GeneralHandler) dashboardTools() []llm.Tool {
	if h.dashboards == nil {
		return nil
	}
	supported := strings.Join(dashboards.SupportedSourceTypes, ", ")
	return []llm.Tool{
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "create_dashboard",
				Description: "Create a recurring data dashboard under a label. The dashboard periodically fetches data from the allow-listed integration sources and persists each run for the console page of the dashboard. Use this when the user asks to 'create a dashboard', 'build me a view', or 'sync X every N minutes'. Compose one DataSource per distinct data feed the user is asking about — e.g. a Salesforce SOQL query per object, a Jira JQL search per board, a Chorus filter per engagement slice. Each source MUST be from this allow-list: " + supported + ". Give each source a short human label via its 'name' so the dashboard UI can title its section. sync_interval accepts Go duration strings like '5m', '30s', '1h'. Returns the dashboard id, short_name, and view URL which you MUST include in your reply to the user.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"label":{"type":"string","description":"The team that owns the dashboard (lowercase letters, digits and hyphens)."},
						"name":{"type":"string","description":"Human title of the dashboard (e.g. 'Acme customer 360')."},
						"short_name":{"type":"string","description":"Short slug shown on the dashboard card (lowercase, hyphenated, <=24 chars). E.g. 'acme-360'."},
						"description":{"type":"string","description":"One-sentence summary of what the dashboard shows."},
						"sync_interval":{"type":"string","description":"Go duration between refreshes. Minimum 30s, maximum 24h, default 5m. Examples: '5m', '15m', '1h'."},
						"sources":{
							"type":"array",
							"description":"Ordered list of data feeds the dashboard refreshes on every sync.",
							"items":{
								"type":"object",
								"properties":{
									"type":{"type":"string","enum":["jira_search","salesforce_query","chorus_list_conversations","datadog_search_logs","datadog_list_monitors","datadog_query_metrics","confluence_search","github_list_prs"],"description":"Which integration to call. Each type accepts a specific 'args' shape — see below. IMPORTANT: when the user asks about numeric metrics over time (CPU, memory, latency, throughput, error rate, pod count, request rate, p95/p99, etc.) use 'datadog_query_metrics' — NOT 'datadog_list_monitors'. 'datadog_list_monitors' only lists alert definitions, it never returns the actual metric values or filters services by their usage."},
									"name":{"type":"string","description":"Short label for this source, shown as the section title on the rendered dashboard."},
									"args":{
										"type":"object",
										"description":"Type-specific arguments. jira_search: {jql: string, max_results?: int}. salesforce_query: {soql: string}. chorus_list_conversations: {min_date?, max_date?, engagement_type?, content_type?, participants_email?, user_id?, team_id?, engagement_id?, with_trackers?:bool}. datadog_search_logs: {query: string, site?: 'us'|'eu', from?: string, to?: string, limit?: int}. datadog_list_monitors: {site?: 'us'|'eu', query?: string, limit?: int}. datadog_query_metrics (renders as a timeseries line chart in the dashboard UI): {query: string — a full Datadog metric query like 'avg:kubernetes.cpu.user.total{env:prod} by {kube_service}', site?: 'us'|'eu', from?: string (default '-1h'; accepts '-1h', '-24h', ISO-8601, or unix seconds), to?: string (default now), top_n?: int (default 20, max 100; number of series to keep, sorted by avg desc)}. confluence_search: {cql: string, limit?: int}. github_list_prs: {repo: string, state?: 'open'|'closed'|'all', limit?: int}."
									}
								},
								"required":["type","name","args"]
							},
							"minItems":1
						}
					},
					"required":["label","name","short_name","sources"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "find_dashboard",
				Description: "Find dashboards by meaning: describe what the dashboard shows (for example 'open Jira bugs per team') and get the closest matches with their labels and ids. Searches every label unless 'label' narrows it. Prefer it over list_dashboards when the user refers to a dashboard by content rather than by exact name or id.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"What the dashboard shows, in a few words."},"label":{"type":"string","description":"Only search dashboards grouped under this label."}},"required":["query"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "list_dashboards",
				Description: "List the dashboards, returning their labels, ids, names, short names, sync intervals, and last-sync timestamps. Covers every label unless 'label' narrows it. Use this when the user asks 'what dashboards do you have', 'show me my dashboards', or before calling delete_dashboard to find the correct id.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"label":{"type":"string","description":"Only list dashboards grouped under this label."}}}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "delete_dashboard",
				Description: "Stop the background sync for a dashboard, remove its stored JSON, and make its view URL return 404. Requires the dashboard id (use list_dashboards to find it). This is irreversible.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"id":{"type":"string","description":"Dashboard id (the 16-hex segment from the view URL)."},
						"label":{"type":"string","description":"Label the dashboard is grouped under. Only needed when two labels hold the same id."}
					},
					"required":["id"]
				}`),
			},
		},
	}
}

// executeDashboardTool dispatches the dashboard-related LLM tool calls.
// Returns ("", false) when the tool name is not a dashboard tool, letting the
// main switch fall through.
func (h *GeneralHandler) executeDashboardTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	if h.dashboards == nil {
		return "", false
	}
	person := ""
	if !h.unattended && slack.IsUserID(userID) {
		person = userID
	}
	switch name {
	case "find_dashboard":
		var args struct {
			Query string `json:"query"`
			Label string `json:"label"`
		}
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
		if strings.TrimSpace(args.Query) == "" {
			return "Error: 'query' is required.", true
		}
		hits := h.findDashboards(ctx, person, args.Label, args.Query)
		if len(hits) == 0 {
			return "No dashboard matches that description. Use list_dashboards to see them all.", true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Closest dashboards for %q:\n", args.Query)
		for _, d := range hits {
			fmt.Fprintf(&b, "- %s — %s (label=%s, short=%s, every %s)\n  %s\n  %s\n", d.ID, d.Name, d.Label, d.ShortName, d.SyncInterval, d.Description, h.appURL+d.ViewURL())
		}
		return b.String(), true

	case "create_dashboard":
		var args struct {
			Label        string                  `json:"label"`
			Name         string                  `json:"name"`
			ShortName    string                  `json:"short_name"`
			Description  string                  `json:"description"`
			SyncInterval string                  `json:"sync_interval"`
			Sources      []dashboards.DataSource `json:"sources"`
		}
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
		if args.Label == "" || args.Name == "" || len(args.Sources) == 0 {
			return "Error: 'label', 'name' and at least one source are required.", true
		}
		for _, s := range args.Sources {
			// ValidateSource covers both unknown types and missing required args.
			if err := dashboards.ValidateSource(s); err != nil {
				return fmt.Sprintf("Error: source %q (%s) invalid: %v. Allowed types: %s. Re-call create_dashboard with the required args populated.", s.Name, s.Type, err, strings.Join(dashboards.SupportedSourceTypes, ", ")), true
			}
		}
		interval := args.SyncInterval
		if interval == "" {
			interval = dashboards.DefaultSyncInterval.String()
		} else if _, err := time.ParseDuration(interval); err != nil {
			return fmt.Sprintf("Error: invalid sync_interval %q: %v", interval, err), true
		}
		d, err := h.dashboards.Create(ctx, args.Label, userID, args.Name, args.ShortName, args.Description, interval, args.Sources)
		if err != nil {
			return fmt.Sprintf("Error creating dashboard: %v", err), true
		}
		callLogger(userID, channelID).Info("created a dashboard", logs.DashboardAttr(d.Label, d.ID))
		url := h.appURL + d.ViewURL()
		return fmt.Sprintf("Created dashboard %q (label=%s, id=%s, short=%s, sync=%s). View: %s", d.Name, d.Label, d.ID, d.ShortName, d.SyncInterval, url), true

	case "list_dashboards":
		var args struct {
			Label string `json:"label"`
		}
		if strings.TrimSpace(argsJSON) != "" {
			if msg := unmarshalArgs(argsJSON, &args); msg != "" {
				return msg, true
			}
		}
		list := slices.DeleteFunc(h.dashboards.List(args.Label), func(d *dashboards.Dashboard) bool { return !h.shown(ctx, person, d) })
		if len(list) == 0 {
			return "No dashboards are currently registered" + underLabel(args.Label) + ".", true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Dashboards%s (%d):\n", underLabel(args.Label), len(list))
		for _, d := range list {
			lastSync := d.LastSync
			if lastSync == "" {
				lastSync = "pending"
			}
			fmt.Fprintf(&b, "- %s — %s (label=%s, short=%s, every %s, last sync %s)\n  %s\n", d.ID, d.Name, d.Label, d.ShortName, d.SyncInterval, lastSync, h.appURL+d.ViewURL())
		}
		return b.String(), true

	case "delete_dashboard":
		var args struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		}
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
		if args.ID == "" {
			return "Error: 'id' is required.", true
		}
		d, err := h.dashboards.Locate(args.Label, args.ID)
		if err != nil {
			return fmt.Sprintf("Error deleting dashboard: %v", err), true
		}
		if !h.shown(ctx, person, d) {
			return fmt.Sprintf("Error deleting dashboard: dashboard %q not found", args.ID), true
		}
		if err := h.dashboards.Delete(d.Label, d.ID); err != nil {
			return fmt.Sprintf("Error deleting dashboard: %v", err), true
		}
		callLogger(userID, channelID).Info("deleted a dashboard", logs.DashboardAttr(d.Label, d.ID))
		return fmt.Sprintf("Deleted dashboard %s/%s.", d.Label, d.ID), true
	}
	return "", false
}

func unmarshalArgs(argsJSON string, out any) string {
	if err := json.Unmarshal([]byte(argsJSON), out); err != nil {
		return fmt.Sprintf("Error parsing arguments: %v", err)
	}
	return ""
}

// findDashboards ranks the dashboards person is shown against query, semantically when the catalog
// index is available and by substring otherwise. An empty label searches all.
func (h *GeneralHandler) findDashboards(ctx context.Context, person, label, query string) []*dashboards.Dashboard {
	const limit = 5
	if h.catalog != nil && h.catalog.Enabled() {
		hits, err := h.catalog.Search(ctx, catalog.KindDashboard, label, query, catalog.MaxResults)
		if err == nil {
			out := make([]*dashboards.Dashboard, 0, limit)
			for _, hit := range hits {
				if d, ok := h.dashboards.Get(hit.Label, hit.ID); ok && h.shown(ctx, person, d) {
					out = append(out, d)
				}
				if len(out) == limit {
					break
				}
			}
			return out
		}
		catalogLogger.Warn("search by meaning failed, falling back to a text match", logs.KindAttr("dashboard"), logs.ErrAttr(err))
	}
	var out []*dashboards.Dashboard
	for _, d := range h.dashboards.List(label) {
		if textMatches(query, d.Name, d.ShortName, d.Description, d.Prompt) && h.shown(ctx, person, d) {
			out = append(out, d)
		}
		if len(out) == limit {
			break
		}
	}
	return out
}

func (h *GeneralHandler) shown(ctx context.Context, person string, d *dashboards.Dashboard) bool {
	viewers := h.dashboards.ViewersOf(d)
	return len(viewers) == 0 || (h.mayView != nil && h.mayView(ctx, person, viewers))
}
