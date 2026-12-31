package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/datadog"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

// groupBySpec accepts the datadog_logs_aggregate "group_by" argument as either
// a single facet string, a comma-separated string, or a JSON array of facets.
// Multiple facets produce a composite breakdown (one row per facet-value
// combination). Empty input leaves the slice nil, so the datadog layer groups
// nothing (a single overall bucket).
type groupBySpec []string

func (g *groupBySpec) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []string
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		*g = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*g = groupBySpec{s}
	return nil
}

// cacheAggregate stores an aggregate result and returns the id the model names it by.
func (h *GeneralHandler) cacheAggregate(query string, results []datadog.PercentileResult) string {
	if h.state != nil {
		return h.state.saveAggregate(cachedAggregate{query: query, results: results})
	}
	if h.aggregateCache == nil {
		h.aggregateCache = make(map[string]cachedAggregate)
	}
	id := fmt.Sprintf("agg_%d", len(h.aggregateCache)+1)
	h.aggregateCache[id] = cachedAggregate{query: query, results: results}
	return id
}

func (h *GeneralHandler) datadogTools() []llm.Tool {
	var tools []llm.Tool
	if h.datadogClients != nil {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogSearchLogs,
				Description: "Search Datadog logs using the Log Search API. Use this to find error logs, investigate incidents, debug service issues, or check what happened in a specific time window. Supports full Datadog log query syntax (e.g. 'service:my-service status:error', 'pod_name:my-pod* @error', 'env:prod source:kubernetes'). ALWAYS use this when the user asks about logs, errors, or recent failures in production. Time range defaults to the last 1 hour if not specified.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"query":{"type":"string","description":"Datadog log search query (e.g. 'service:my-service status:error', 'pod_name:my-pod', 'env:prod @http.status_code:>499')"},
						"from":{"type":"string","description":"Start of time range: ISO-8601 ('2026-03-12T10:00:00Z'; UTC without an offset, and a date alone is its 00:00), unix seconds or milliseconds, or an offset from now ('-15m', '-7d', 'now-24h'). Defaults to 1 hour ago."},
						"to":{"type":"string","description":"End of time range, same formats as 'from'. Defaults to now."},
						"limit":{"type":"integer","description":"Max log entries to return (default: 20, max: 50)"},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Infer from URLs in the user's message. Omit to query all configured sites."}
					},
					"required":["query"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogLogsAggregate,
				Description: "Compute SERVER-SIDE aggregations and accurate percentiles over Datadog logs (no sampling, no row cap — unlike datadog_search_logs). For each bucket of the group-by facet(s) it returns the event count and, when a measure is given, p50/p95/p99 of that numeric measure, sorted by p95 descending (by count when no measure). Use this for performance baselines and 'how slow is X / which values are worst / how many events per group' questions. Example: query 'service:my-service status:ok', group_by '@resource_name', measure '@duration' → per-resource latency percentiles over the whole window. Omit measure for a count-only breakdown (e.g. group_by '@error_id' to get per-error event counts). Pass MULTIPLE facets (e.g. group_by ['@resource_name','@http.method']) to get a composite breakdown — one row per facet-value combination — instead of a single global number. Omit group_by for one overall bucket. Requires any measure to be a registered Datadog measure facet. Time range defaults to the last 14 days. Pass interval (e.g. '5m') to count events per time bucket instead: each of the top 10 groups (at most one group_by facet, no measure) then shows its total, when its rate shifted level and its counts over time — use it to line up when each workload started, stopped or surged against a metric's shift.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"query":{"type":"string","description":"Datadog log search query to aggregate over (e.g. 'service:my-service status:ok'). Append exclusions like '-@some_facet:(test* OR demo*)' to drop unwanted values."},
						"group_by":{"description":"Facet(s) to group by. Either a single facet string (e.g. '@resource_name') or an array of up to 4 facets for a composite breakdown (e.g. ['@resource_name','@http.method']). Datadog allows 10,000 groups per call, so each facet keeps its top values within its parent row: 100 per facet for one or two facets, 50/20/10 for three, 20/10/10/5 for four. Put the facet whose totals matter first. Omit for a single overall bucket (no grouping).","oneOf":[{"type":"string"},{"type":"array","items":{"type":"string"}}]},
						"measure":{"type":"string","description":"OPTIONAL. Numeric measure facet to compute p50/p95/p99 over (e.g. '@duration', '@network.bytes_written'). Omit for a count-only aggregation (just the event count per bucket). Must be a registered Datadog measure facet when provided."},
						"interval":{"type":"string","description":"OPTIONAL. Time bucket such as '1m', '5m', '1h' or '1d': returns counts over time per group instead of one total. Pick one that gives tens of buckets over the window (at most 1500)."},
						"from":{"type":"string","description":"Start of time range: ISO-8601 (UTC without an offset, and a date alone is its 00:00), unix seconds or milliseconds, or an offset from now ('-15m', '-7d', 'now-24h'). Defaults to 14 days ago."},
						"to":{"type":"string","description":"End of time range, same formats as 'from'. Defaults to now."},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Omit to query all configured sites (recommended for platform-wide baselines)."}
					},
					"required":["query"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogListMonitors,
				Description: "Search Datadog monitors. Use this to find monitors related to a service, environment, or alert type, or the ones that are alerting. Takes the search syntax of Datadog's Manage Monitors page (e.g. 'tag:service:my-service', 'status:Alert', 'status:(Alert OR Warn) tag:env:prod', words of the name or message). Returns how many match and, for each one listed, its name, status (OK/Alert/Warn/No Data), type, the start of its message, tags, and direct link.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"query":{"type":"string","description":"Monitor search query (e.g. 'tag:env:prod', 'status:Alert tag:team:devops', 'checkout latency'). Plain words are looked for in names and messages, also as parts of words, and all of them must occur. Empty finds all monitors."},
						"limit":{"type":"integer","description":"Max monitors to return (default: 20, max: 50)"},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Infer from URLs in the user's message. Omit to query all configured sites."}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogGetMonitor,
				Description: "Get full details of a specific Datadog monitor by its numeric ID. Returns the monitor's name, query, message (notification template with reasoning/escalation steps), status, tags, creator, and timestamps. Use this to understand WHY a monitor triggered — the query shows the threshold condition and the message contains the team's documented reasoning and next steps. Extract the monitor ID from Datadog URLs (e.g. https://app.datadoghq.com/monitors/12345 → ID is 12345, https://app.datadoghq.eu/monitors/12345 → ID is 12345, site=eu).",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"monitor_id":{"type":"string","description":"Numeric monitor ID (e.g. '12345'). Extract from Datadog monitor URLs."},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Infer from URLs in the user's message. Omit to try all configured sites."}
					},
					"required":["monitor_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogListHosts,
				Description: "List infrastructure hosts from Datadog, optionally filtered. Use this to check host health, find hosts running a specific service, or investigate infrastructure issues. Returns host names, up/down status, apps, tags, and cloud metadata.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"filter":{"type":"string","description":"Filter hosts by name, tag, or other attributes (e.g. 'web', 'env:prod')"},
						"count":{"type":"integer","description":"Max hosts to return (default: 20, max: 100)"},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Infer from URLs in the user's message. Omit to query all configured sites."}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogGetDashboard,
				Description: "Fetch a Datadog dashboard by its ID. Returns the dashboard title, description, layout, author, and all widget definitions (titles, types). Use this when a user shares a Datadog dashboard URL (e.g. https://app.datadoghq.com/dashboard/abc-def-ghi or https://app.datadoghq.eu/dashboard/abc-def-ghi) — extract the dashboard ID from the URL path. Useful for understanding what metrics/monitors a team tracks.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"dashboard_id":{"type":"string","description":"Dashboard ID (e.g. 'abc-def-ghi'). Extract from Datadog dashboard URLs: /dashboard/<id>/title"},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Infer from URLs in the user's message. Omit to try all configured sites."}
					},
					"required":["dashboard_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogListDashboards,
				Description: "List Datadog dashboards, optionally the ones whose title or description holds given words. Use this to discover available dashboards for a team, service, or topic. Returns how many match.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"query":{"type":"string","description":"Words a dashboard's title or description must hold, all of them, in any order and case (e.g. 'my-service', 'production SLO'). Empty finds all."},
						"count":{"type":"integer","description":"Max dashboards to return (default: 20, max: 50)"},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Infer from URLs in the user's message. Omit to query all configured sites."}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogQueryMetrics,
				Description: "Run a Datadog timeseries metrics query and get per-series aggregates (avg/min/max/last); the top 10 series also show when they shifted level (old → new value and the minute it started) and their means per time slot, so query from well before an incident to see when a metric moved. Use this whenever the user asks about CPU, memory, network, disk, latency, throughput, error rate, or any numeric metric broken down by tags (service, pod, cluster, host, etc.) — this is the ONLY tool that can answer those questions. Returns series sorted by avg descending so low/high utilizers are easy to spot. Do client-side filtering (e.g. \"under 20% CPU\") by reading the series list in the result. Query MUST be a valid Datadog metric expression with an aggregator and scope. Examples: `avg:kubernetes.cpu.usage.total{cluster_name:prod-us} by {kube_service}` (raw CPU usage), `avg:kubernetes.cpu.usage.total{*} by {kube_service} / avg:kubernetes.cpu.limits{*} by {kube_service} * 100` (CPU utilization vs limit, %), `avg:kubernetes.memory.usage{*} by {kube_deployment}`, `sum:kubernetes.pods.running{*} by {cluster_name}`, `avg:system.load.1{*} by {host}`. Prefer `by {kube_service}` or `by {kube_deployment}` when the user asks \"which services/deployments\". Default time window is the last 1 hour. If the initial query returns too many series, re-run with a tighter scope filter.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"query":{"type":"string","description":"Full Datadog metric query expression, e.g. 'avg:kubernetes.cpu.usage.total{cluster_name:prod} by {kube_service}' or 'avg:kubernetes.cpu.usage.total{*} by {kube_service} / avg:kubernetes.cpu.limits{*} by {kube_service} * 100'. Must include an aggregator (avg/sum/min/max), a metric name, a scope filter {...}, and optionally a grouping 'by {tag}'."},
						"from":{"type":"string","description":"Start of the time window: ISO-8601 ('2026-04-19T10:00:00Z'), unix seconds, or a relative duration ('-1h', '-15m', '-7d'). Defaults to -1h."},
						"to":{"type":"string","description":"End of the time window, same formats as 'from'. Defaults to now."},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Infer from URLs in the user's message. Omit to query all configured sites."}
					},
					"required":["query"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogDBMTopQueries,
				Description: "Rank PostgreSQL statements with Datadog Database Monitoring (DBM) query metrics, which come from pg_stat_statements. Each row is one normalized statement (its query_signature) with its total execution time and share of all statement time in the scope, calls, mean time per call, rows per call, and the start of its SQL. Sort by 'total_time' (default) for what costs the database the most time, or 'mean_time' for what is slowest per call. Set 'baseline_days' to compare each row with the days before the window (mean and time per day, now ÷ before), which shows regressions. Set aggregate 'group' to rank the group_by tag values themselves, e.g. execution time per database role or per cluster. Use it to find the statements behind database load or latency, and to confirm a query is actually slow before suggesting an index or a rewrite. Executions are counted when they finish, so a query that is still running shows up only in datadog_dbm_samples. Default window: the last 24 hours. It shows performance only: for a database's schemas and tables use postgres_schema, and for counts and distributions postgres_aggregate.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"scope":{"type":"string","description":"Metric tag filter for the databases to rank, e.g. 'dbclusteridentifier:my-cluster', 'host:my-db-1', 'env:prod AND db:app'. Use the tags the org's Postgres monitors and dashboards group by. Defaults to '*' (every Postgres host DBM monitors on the site)."},
						"group_by":{"description":"Up to 2 tags to split each statement by, e.g. 'dbclusteridentifier' or ['host','db'], to see where it runs.","oneOf":[{"type":"string"},{"type":"array","items":{"type":"string"}}]},
						"sort":{"type":"string","enum":["total_time","mean_time"],"description":"'total_time' (default) ranks by total execution time over the window; 'mean_time' by mean time per call."},
						"aggregate":{"type":"string","enum":["statement","group"],"description":"'statement' (default) ranks statements. 'group' ranks the group_by tag values across all their statements, e.g. group_by 'user' for execution time per database role. Needs group_by."},
						"baseline_days":{"type":"integer","description":"Compare each row with this many days before the window (max 30), e.g. 7. Omit for no comparison."},
						"limit":{"type":"integer","description":"Rows to return (default 10, max 50)."},
						"from":{"type":"string","description":"Start of the window: ISO-8601, unix seconds, 'now-24h', or a relative duration ('-24h', '-7d'). Defaults to -24h."},
						"to":{"type":"string","description":"End of the window, same formats as 'from'. Defaults to now."},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Omit to query all configured sites."}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatadogDBMSamples,
				Description: "Search Datadog Database Monitoring (DBM) query samples and explain plans for PostgreSQL, grouped by record type, query_signature and database instance. Samples are snapshots of the queries running on a database, taken every few seconds, so one long query appears in many samples. Each group shows how many records matched, the longest duration seen, the first and last time, databases, users and applications, the share of records per state and per wait event (an active sample with no wait event counts as CPU, so the shares show where the statement's time goes), how many records were blocking or blocked by other sessions, and the full normalized SQL. Plan groups add the estimated cost, and the first three groups also show the plan's operator tree (scan type per table with estimated rows, filters and index conditions) and the other attributes of their longest record (state, pid, blocking pids and the like). Use it to name the statement behind a long-running-query alert, to get the full SQL and plan for a query_signature from datadog_dbm_top_queries, and to see what a query waited on. It reads the newest 1,000 matching records; when the result says it stopped there, narrow the query or the window. Samples are kept 15 days. Default window: the last hour. It shows performance only: for a database's schemas and tables use postgres_schema, and for counts and distributions postgres_aggregate.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"query":{"type":"string","description":"DBM search query. 'dbm_type:activity' selects query samples and 'dbm_type:plan' explain plans. Narrow with '@db.query_signature:<sig>', '@db.user:<user>', '@db.application:<app>', 'host:<host>' or another tag on the database host, and '@duration:>N' with N in nanoseconds (e.g. '@duration:>60000000000' for longer than a minute)."},
						"limit":{"type":"integer","description":"Statement groups to show (default 10, max 30)."},
						"from":{"type":"string","description":"Start of the window: ISO-8601, unix seconds, 'now-24h', or a relative duration ('-1h', '-24h', '-7d'). Defaults to -1h."},
						"to":{"type":"string","description":"End of the window, same formats as 'from'. Defaults to now."},
						"site":{"type":"string","enum":["us","eu"],"description":"Datadog site to query: 'us' (datadoghq.com), 'eu' (datadoghq.eu). Omit to query all configured sites."}
					},
					"required":["query"]
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executeDatadogTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolDatadogSearchLogs:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query string `json:"query"`
			From  string `json:"from"`
			To    string `json:"to"`
			Limit int    `json:"limit"`
			Site  string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.Query == "" {
			return "Error: query is required.", true
		}
		result, err := h.datadogClients.SearchLogs(ctx, args.Site, args.Query, args.From, args.To, args.Limit)
		if err != nil {
			return fmt.Sprintf("Error searching Datadog logs: %v", err), true
		}
		callLogger(userID, channelID).Info("searched Datadog logs", logs.QueryAttr(args.Query), logs.SiteAttr(args.Site))
		return result, true

	case ToolDatadogLogsAggregate:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query    string      `json:"query"`
			GroupBy  groupBySpec `json:"group_by"`
			Measure  string      `json:"measure"`
			Interval string      `json:"interval"`
			From     string      `json:"from"`
			To       string      `json:"to"`
			Site     string      `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.Query == "" {
			return "Error: query is required.", true
		}
		if args.Interval != "" {
			if args.Measure != "" {
				return "Error: interval counts events over time; drop measure, or drop interval for percentiles.", true
			}
			result, err := h.datadogClients.LogCountsOverTime(ctx, args.Site, args.Query, args.From, args.To, args.GroupBy, args.Interval)
			if err != nil {
				return fmt.Sprintf("Error aggregating Datadog logs: %v", err), true
			}
			return result, true
		}
		result, data, err := h.datadogClients.AggregatePercentilesReport(ctx, args.Site, args.Query, args.From, args.To, args.GroupBy, args.Measure)
		if err != nil {
			return fmt.Sprintf("Error aggregating Datadog logs: %v", err), true
		}
		callLogger(userID, channelID).Info("aggregated Datadog logs", logs.QueryAttr(args.Query), groupByAttr(args.GroupBy...), measureAttr(args.Measure), logs.SiteAttr(args.Site))
		// Cache the structured result (computed from the same single query) so
		// upload_aggregate_csv can attach the full dataset as a CSV file
		// without the model re-typing it inline.
		if len(data) > 0 {
			id := h.cacheAggregate(args.Query, data)
			result += fmt.Sprintf("\n\n(Full result cached as aggregate_id=%q. To attach the complete table(s) as a downloadable CSV file in Slack, call upload_aggregate_csv with this id — do NOT retype the rows.)", id)
		}
		return result, true

	case ToolDatadogListMonitors:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
			Site  string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		result, err := h.datadogClients.ListMonitors(ctx, args.Site, args.Query, args.Limit)
		if err != nil {
			return fmt.Sprintf("Error listing Datadog monitors: %v", err), true
		}
		callLogger(userID, channelID).Info("listed Datadog monitors", logs.QueryAttr(args.Query), logs.SiteAttr(args.Site))
		return result, true

	case ToolDatadogGetMonitor:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			MonitorID string `json:"monitor_id"`
			Site      string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.MonitorID == "" {
			return "Error: monitor_id is required.", true
		}
		result, err := h.datadogClients.GetMonitor(ctx, args.Site, args.MonitorID)
		if err != nil {
			return fmt.Sprintf("Error fetching Datadog monitor: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a Datadog monitor", monitorAttr(args.MonitorID), logs.SiteAttr(args.Site))
		return result, true

	case ToolDatadogListHosts:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Filter string `json:"filter"`
			Count  int    `json:"count"`
			Site   string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		result, err := h.datadogClients.ListHosts(ctx, args.Site, args.Filter, args.Count)
		if err != nil {
			return fmt.Sprintf("Error listing Datadog hosts: %v", err), true
		}
		callLogger(userID, channelID).Info("listed Datadog hosts", filterAttr(args.Filter), logs.SiteAttr(args.Site))
		return result, true

	case ToolDatadogGetDashboard:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			DashboardID string `json:"dashboard_id"`
			Site        string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.DashboardID == "" {
			return "Error: dashboard_id is required.", true
		}
		result, err := h.datadogClients.GetDashboard(ctx, args.Site, args.DashboardID)
		if err != nil {
			return fmt.Sprintf("Error fetching Datadog dashboard: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a Datadog dashboard", datadogDashboardAttr(args.DashboardID), logs.SiteAttr(args.Site))
		return result, true

	case ToolDatadogListDashboards:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query string `json:"query"`
			Count int    `json:"count"`
			Site  string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		result, err := h.datadogClients.ListDashboards(ctx, args.Site, args.Query, args.Count)
		if err != nil {
			return fmt.Sprintf("Error listing Datadog dashboards: %v", err), true
		}
		callLogger(userID, channelID).Info("listed Datadog dashboards", logs.QueryAttr(args.Query), logs.SiteAttr(args.Site))
		return result, true

	case ToolDatadogQueryMetrics:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query string `json:"query"`
			From  string `json:"from"`
			To    string `json:"to"`
			Site  string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Query) == "" {
			return "Error: query is required (e.g. 'avg:kubernetes.cpu.usage.total{*} by {kube_service}').", true
		}
		result, err := h.datadogClients.QueryMetrics(ctx, args.Site, args.Query, args.From, args.To)
		if err != nil {
			return fmt.Sprintf("Error querying Datadog metrics: %v", err), true
		}
		callLogger(userID, channelID).Info("queried Datadog metrics", logs.SiteAttr(args.Site), logs.QueryAttr(args.Query), logs.FromAttr(args.From), logs.UntilAttr(args.To))
		return result, true

	case ToolDatadogDBMTopQueries:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Scope        string      `json:"scope"`
			GroupBy      groupBySpec `json:"group_by"`
			Sort         string      `json:"sort"`
			Aggregate    string      `json:"aggregate"`
			BaselineDays int         `json:"baseline_days"`
			Limit        int         `json:"limit"`
			From         string      `json:"from"`
			To           string      `json:"to"`
			Site         string      `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		result, err := h.datadogClients.DBMTopQueries(ctx, args.Site, datadog.DBMTopQueriesOptions{
			Scope: args.Scope, GroupBy: args.GroupBy, Sort: args.Sort, Aggregate: args.Aggregate,
			BaselineDays: args.BaselineDays, Limit: args.Limit, From: args.From, To: args.To,
		})
		if err != nil {
			return fmt.Sprintf("Error reading Datadog DBM query metrics: %v", err), true
		}
		callLogger(userID, channelID).Info("ranked Datadog DBM statements", logs.SiteAttr(args.Site), dbmScopeAttr(args.Scope), groupByAttr(args.GroupBy...), sortAttr(args.Sort), aggregationAttr(args.Aggregate), baselineDaysAttr(args.BaselineDays))
		return result, true

	case ToolDatadogDBMSamples:
		if h.datadogClients == nil {
			return "Error: Datadog integration is not configured. Set DD_API_KEY_US/DD_APP_KEY_US and/or DD_API_KEY_EU/DD_APP_KEY_EU to enable it.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
			From  string `json:"from"`
			To    string `json:"to"`
			Site  string `json:"site"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Query) == "" {
			return "Error: query is required (e.g. 'dbm_type:activity @duration:>60000000000').", true
		}
		result, err := h.datadogClients.DBMSamples(ctx, args.Site, datadog.DBMSamplesOptions{
			Query: args.Query, Limit: args.Limit, From: args.From, To: args.To,
		})
		if err != nil {
			return fmt.Sprintf("Error searching Datadog DBM samples: %v", err), true
		}
		callLogger(userID, channelID).Info("searched Datadog DBM samples", logs.QueryAttr(args.Query), logs.SiteAttr(args.Site))
		return result, true

	default:
		return "", false
	}
}
