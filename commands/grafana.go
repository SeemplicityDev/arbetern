package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/grafana"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) grafanaTools() []llm.Tool {
	var tools []llm.Tool
	if h.grafanaClient != nil && h.grafanaClient.Ready() {
		tools = append(tools,
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaSearchDashboards,
					Description: "Search Grafana dashboards by title fragment, tags or folder. Returns each dashboard's title, uid, folder, tags and link. Start here when the user names a dashboard or a topic; pass the uid to the other grafana_* tools. When the user shares a Grafana link, the uid is the path segment after /d/ (https://<instance>/d/<uid>/<slug>), so skip the search.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"query":{"type":"string","description":"Title fragment to match, case-insensitive. Omit to list by tags or folder only."},
							"tags":{"type":"array","items":{"type":"string"},"description":"Only dashboards carrying ALL of these tags."},
							"folder_uid":{"type":"string","description":"Only dashboards directly in this folder (uid from grafana_search_folders)."},
							"limit":{"type":"integer","description":"Max results, 1-100. Default 50."},
							"page":{"type":"integer","description":"1-based page when a search returns the full limit."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaSearchFolders,
					Description: "Search Grafana folders by title fragment. Returns folder titles and uids; pass a uid as folder_uid to grafana_search_dashboards to list that folder's dashboards.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"query":{"type":"string","description":"Folder title fragment. Omit to list folders."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaGetDashboardSummary,
					Description: "Compact overview of one Grafana dashboard: title, folder, default time range, its variables with their saved selections, and every panel's id, title, type and query count, grouped by row (panels in collapsed rows included). Read this before running panels: the panel ids it lists are what grafana_run_panel_query and grafana_get_dashboard_panel_queries take.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"uid":{"type":"string","description":"Dashboard uid."}
						},
						"required":["uid"]
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaGetDashboardPanelQueries,
					Description: "Show the saved queries (for example ClickHouse SQL) behind a dashboard's panels, with each query's datasource and the variable selections the queries reference. Pass panel_id for one panel's full query text; omit it for every panel, with long queries excerpted. This shows queries without running them; use grafana_run_panel_query for data.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"uid":{"type":"string","description":"Dashboard uid."},
							"panel_id":{"type":"integer","description":"Optional panel id from grafana_get_dashboard_summary."}
						},
						"required":["uid"]
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaGetDashboardProperty,
					Description: "Read part of a dashboard's JSON model with a JSONPath expression, for details the summary leaves out (thresholds, field config, links, transformations). Examples: '$.panels[*].title', '$.panels[?(@.id == 4)]', '$.templating.list[*].name', '$..targets[*].rawSql'. '$' returns the whole model, truncated. Panels live in panels[]; collapsed rows keep theirs in the row's own panels[].",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"uid":{"type":"string","description":"Dashboard uid."},
							"json_path":{"type":"string","description":"JSONPath into the dashboard model, starting at $."}
						},
						"required":["uid","json_path"]
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaListDatasources,
					Description: "List the Grafana datasources the service account can query, with uid, type and which is the default. Use it to find the uid to pass for a dashboard's datasource variable, for example to point a panel at another cluster's datasource.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"type":{"type":"string","description":"Type substring, e.g. 'clickhouse' or 'prometheus'."},
							"name":{"type":"string","description":"Name or uid substring, e.g. 'prod'."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaRunPanelQuery,
					Description: "Run the saved queries of one or more dashboard panels and return their data, as the panel would show it. This is the only Grafana tool that returns live data. Pass dashboard_uid and up to 8 panel_ids (from grafana_get_dashboard_summary). The dashboard's default time range applies unless you pass start/end. Variables keep the dashboard's saved selections unless overridden: e.g. {\"datasource\":\"<uid>\"} to point the panel at another datasource (uids from grafana_list_datasources), {\"service\":\"api,worker\"} for several values of a multi-value variable, or \"All\". Long time series come back summarised per series (last/avg/min/max/sum, plus level shifts with their start times and means per time slot for the top 10); tables are capped in rows. Each panel includes an 'open in Grafana' link to share.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"dashboard_uid":{"type":"string","description":"Dashboard uid."},
							"panel_ids":{"type":"array","items":{"type":"integer"},"description":"Panel ids to run, up to 8, in one call."},
							"start":{"type":"string","description":"Start of the range: 'now-6h', 'now-1d/d', RFC 3339 or unix ms. Default: the dashboard's own range."},
							"end":{"type":"string","description":"End of the range, same formats. Default: the dashboard's own range (usually now)."},
							"variables":{"type":"object","additionalProperties":{"type":"string"},"description":"Variable overrides by name, e.g. {\"datasource\":\"<uid>\",\"service\":\"api\"}. Comma-separate several values; 'All' selects every value."},
							"interval":{"type":"string","description":"Optional bucket size for time-grouped queries, e.g. '1m' or '1h'. Default: the range divided into about 200 points."}
						},
						"required":["dashboard_uid","panel_ids"]
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaGetAnnotations,
					Description: "List Grafana annotations, newest first: deploy markers, incident notes and other events pinned to a point or span in time. Filter by time window, dashboard, panel or tags.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"start":{"type":"string","description":"Window start: 'now-7d', RFC 3339 or unix ms. Omit for the newest annotations."},
							"end":{"type":"string","description":"Window end, same formats. Default now."},
							"dashboard_uid":{"type":"string","description":"Only annotations on this dashboard."},
							"panel_id":{"type":"integer","description":"Only annotations on this panel (with dashboard_uid)."},
							"tags":{"type":"array","items":{"type":"string"},"description":"Only annotations with these tags (all of them unless match_any)."},
							"match_any":{"type":"boolean","description":"Match any of the tags instead of all."},
							"type":{"type":"string","enum":["annotation","alert"],"description":"Only manual annotations, or only alert state changes."},
							"limit":{"type":"integer","description":"Max results, 1-200. Default 50."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaGetSQLSchema,
					Description: "Show what a ClickHouse datasource holds: every table with engine, row count, size, partition key, sort key and retention; or, with table, that table's columns and which belong to the sort and partition keys. Read it before writing grafana_query_sql. OpenTelemetry data (ClickStack) usually sits in otel_logs, otel_traces and otel_metrics_<type> tables.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"datasource":{"type":"string","description":"Datasource uid, name, or a fragment unique to one (e.g. a region). Default: the first ClickHouse datasource that answers."},
							"database":{"type":"string","description":"Only this database."},
							"table":{"type":"string","description":"Describe this table's columns; 'db.table' also works."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaQuerySQL,
					Description: "Run one read-only ClickHouse SQL statement (SELECT, WITH, SHOW, DESCRIBE, EXPLAIN) through Grafana on ClickHouse datasources: by default every one, each answered in its own section (e.g. one per cluster). Use it for anything grafana_search_logs, grafana_query_metrics and grafana_search_traces do not cover. Grafana macros work and follow start/end: $__timeFilter(col), $__fromTime, $__toTime, $__timeInterval(col), $__interval_s. On large tables ALWAYS bound the time column with $__timeFilter and filter on the sort key (see grafana_get_sql_schema). Map columns read as Attributes['key']. A SELECT without LIMIT gets one; at most max_rows rows are shown. Writes, table functions that reach outside the database, and multiple statements are refused.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"sql":{"type":"string","description":"One ClickHouse statement, no trailing FORMAT."},
							"datasources":{"type":"array","items":{"type":"string"},"description":"Datasource uids, names or unique fragments. Default: every ClickHouse datasource."},
							"start":{"type":"string","description":"Range start for the macros: 'now-1h', RFC 3339 or unix ms. Default now-1h."},
							"end":{"type":"string","description":"Range end, same formats. Default now."},
							"interval":{"type":"string","description":"Bucket size for $__timeInterval / $__interval_s, e.g. '1m'. Default: the range over about 100 points."},
							"max_rows":{"type":"integer","description":"Rows shown per datasource, 1-500. Default 100."}
						},
						"required":["sql"]
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaSearchLogs,
					Description: "Search logs stored in ClickHouse (ClickStack / OpenTelemetry) on ClickHouse datasources, by default every one. Per datasource it returns the total match count, a breakdown (by service and severity, or count_by) and the newest lines. Filters combine with AND: service names; severity prefixes ('err' matches error, 'warn' matches warn and warning); text substrings in the message, all required; exclude_text; attributes matched in log or resource attributes, exact or with * wildcards; trace_id. fields adds attribute values to each line. count_by takes service, severity, an attribute key, or attribute_keys to discover which attributes exist. Default range: the last hour.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"datasources":{"type":"array","items":{"type":"string"},"description":"Datasource uids, names or unique fragments. Default: every ClickHouse datasource."},
							"start":{"type":"string","description":"Range start: 'now-1h', RFC 3339 or unix ms. Default now-1h."},
							"end":{"type":"string","description":"Range end, same formats. Default now."},
							"service":{"type":"array","items":{"type":"string"},"description":"Service names (any of them)."},
							"severity":{"type":"array","items":{"type":"string"},"description":"Severity prefixes, case-insensitive, e.g. ['err', 'warn']."},
							"text":{"type":"array","items":{"type":"string"},"description":"Substrings the message must all contain, case-insensitive."},
							"exclude_text":{"type":"array","items":{"type":"string"},"description":"Substrings the message must not contain."},
							"attributes":{"type":"object","additionalProperties":{"type":"string"},"description":"Attribute filters, e.g. {\"k8s.namespace.name\":\"prod\",\"k8s.pod.name\":\"api-*\"}."},
							"trace_id":{"type":"string","description":"Only lines of this trace."},
							"fields":{"type":"array","items":{"type":"string"},"description":"Attribute keys to show on each line, up to 8."},
							"count_by":{"type":"string","description":"Breakdown: service, severity, an attribute key, or attribute_keys."},
							"limit":{"type":"integer","description":"Lines per datasource, 1-200. Default 30."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaQueryMetrics,
					Description: "Query metrics stored in ClickHouse (ClickStack / OpenTelemetry) on ClickHouse datasources, by default every one. Without metric it lists the metric names reporting in the range with type, unit and the number of reporting services (narrow with search and service). With metric it returns the metric per interval, grouped by group_by ('service' or attribute keys) and summarised per series as last/avg/min/max/sum, with level shifts (old → new value and start time) and means per time slot for the top 10. Gauges default to avg (also min, max, sum, last, count); counters default to their increase per interval, or rate per second. Filter with service and attributes (metric or resource attributes, * wildcards). Default range: the last hour.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"datasources":{"type":"array","items":{"type":"string"},"description":"Datasource uids, names or unique fragments. Default: every ClickHouse datasource."},
							"start":{"type":"string","description":"Range start: 'now-6h', RFC 3339 or unix ms. Default now-1h."},
							"end":{"type":"string","description":"Range end, same formats. Default now."},
							"metric":{"type":"string","description":"Exact metric name. Omit to list metric names."},
							"search":{"type":"string","description":"When listing, only names containing this text."},
							"service":{"type":"array","items":{"type":"string"},"description":"Service names (any of them)."},
							"attributes":{"type":"object","additionalProperties":{"type":"string"},"description":"Attribute filters, e.g. {\"k8s.namespace.name\":\"prod\"}."},
							"group_by":{"type":"array","items":{"type":"string"},"description":"'service' and/or attribute keys, e.g. ['service', 'k8s.pod.name']."},
							"aggregation":{"type":"string","enum":["avg","min","max","sum","last","count","increase","rate"],"description":"Per-interval aggregation. Default: avg for gauges, increase for counters."},
							"interval":{"type":"string","description":"Bucket size, e.g. '1m' or '1h'. Default: the range over about 100 points."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolGrafanaSearchTraces,
					Description: "Search traces stored in ClickHouse (ClickStack / OpenTelemetry) on ClickHouse datasources, by default every one. With trace_id it returns every span of that trace in time order (default range the last 24 hours). Otherwise it returns spans matching service, span_name (substring), min_duration_ms, status and attributes (span or resource attributes, * wildcards), slowest first or latest first, plus a per-operation summary of span count, errors and p50/p95/max latency. Default range: the last hour.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"datasources":{"type":"array","items":{"type":"string"},"description":"Datasource uids, names or unique fragments. Default: every ClickHouse datasource."},
							"start":{"type":"string","description":"Range start: 'now-1h', RFC 3339 or unix ms."},
							"end":{"type":"string","description":"Range end, same formats. Default now."},
							"trace_id":{"type":"string","description":"Return this trace's spans."},
							"service":{"type":"array","items":{"type":"string"},"description":"Service names (any of them)."},
							"span_name":{"type":"string","description":"Substring of the span name."},
							"min_duration_ms":{"type":"number","description":"Only spans at least this long."},
							"status":{"type":"string","enum":["error","ok","unset"],"description":"Only spans with this status."},
							"attributes":{"type":"object","additionalProperties":{"type":"string"},"description":"Attribute filters, e.g. {\"http.route\":\"/api/*\"}."},
							"order":{"type":"string","enum":["slowest","latest"],"description":"Span order. Default slowest."},
							"limit":{"type":"integer","description":"Spans per datasource, 1-200. Default 30."}
						}
					}`),
				},
			},
		)
	}
	return tools
}

func (h *GeneralHandler) executeGrafanaTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolGrafanaSearchDashboards:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Query     string   `json:"query"`
			Tags      []string `json:"tags"`
			FolderUID string   `json:"folder_uid"`
			Limit     int      `json:"limit"`
			Page      int      `json:"page"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		hits, err := h.grafanaClient.SearchDashboards(ctx, grafana.SearchOptions{
			Query:      args.Query,
			Tags:       args.Tags,
			FolderUIDs: []string{args.FolderUID},
			Limit:      args.Limit,
			Page:       args.Page,
		})
		if err != nil {
			return integrationToolErr(integrationGrafana, "searching Grafana dashboards", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("searched Grafana dashboards", logs.QueryAttr(args.Query), logs.CountAttr(len(hits)))
		limit := args.Limit
		if limit <= 0 {
			limit = 50
		}
		return grafana.FormatSearch("dash-db", args.Query, hits, limit), true

	case ToolGrafanaSearchFolders:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Query string `json:"query"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		hits, err := h.grafanaClient.SearchFolders(ctx, args.Query, 100)
		if err != nil {
			return integrationToolErr(integrationGrafana, "searching Grafana folders", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("searched Grafana folders", logs.QueryAttr(args.Query), logs.CountAttr(len(hits)))
		return grafana.FormatSearch("dash-folder", args.Query, hits, 100), true

	case ToolGrafanaGetDashboardSummary, ToolGrafanaGetDashboardPanelQueries, ToolGrafanaGetDashboardProperty:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			UID      string `json:"uid"`
			PanelID  int    `json:"panel_id"`
			JSONPath string `json:"json_path"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.UID) == "" {
			return "Error: uid is required (from grafana_search_dashboards or the /d/<uid>/ part of a dashboard link).", true
		}
		d, err := h.grafanaClient.GetDashboard(ctx, args.UID)
		if err != nil {
			return integrationToolErr(integrationGrafana, "reading the Grafana dashboard", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("read a Grafana dashboard", logs.ToolAttr(name), grafanaDashboardAttr(args.UID), panelAttr(args.PanelID), logs.PathAttr(args.JSONPath))
		switch name {
		case ToolGrafanaGetDashboardSummary:
			return grafana.FormatSummary(d), true
		case ToolGrafanaGetDashboardPanelQueries:
			return grafana.FormatPanelQueries(d, args.PanelID), true
		}
		if strings.TrimSpace(args.JSONPath) == "" {
			return "Error: json_path is required, e.g. '$.panels[*].title'.", true
		}
		v, err := d.Property(args.JSONPath)
		if err != nil {
			return fmt.Sprintf("Error applying JSONPath %q: %v", args.JSONPath, err), true
		}
		return grafana.FormatProperty(d, args.JSONPath, v), true

	case ToolGrafanaListDatasources:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		list, err := h.grafanaClient.ListDatasources(ctx, args.Type, args.Name)
		if err != nil {
			return integrationToolErr(integrationGrafana, "listing Grafana datasources", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("listed Grafana datasources", logs.KindAttr(args.Type), logs.NameAttr(args.Name), logs.CountAttr(len(list)))
		return grafana.FormatDatasources(list), true

	case ToolGrafanaRunPanelQuery:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			DashboardUID string         `json:"dashboard_uid"`
			PanelIDs     []int          `json:"panel_ids"`
			Start        string         `json:"start"`
			End          string         `json:"end"`
			Variables    map[string]any `json:"variables"`
			Interval     string         `json:"interval"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.DashboardUID) == "" || len(args.PanelIDs) == 0 {
			return "Error: dashboard_uid and panel_ids are required (panel ids come from grafana_get_dashboard_summary).", true
		}
		res, err := h.grafanaClient.RunPanels(ctx, grafana.RunOptions{
			DashboardUID: args.DashboardUID,
			PanelIDs:     args.PanelIDs,
			Start:        args.Start,
			End:          args.End,
			Variables:    grafanaVariables(args.Variables),
			Interval:     args.Interval,
		})
		if err != nil {
			return integrationToolErr(integrationGrafana, "running the Grafana panels", userID, channelID, err), true
		}
		failed := 0
		for _, p := range res.Panels {
			if p.Err != nil {
				failed++
				callLogger(userID, channelID).Warn("a Grafana panel could not be run", grafanaDashboardAttr(args.DashboardUID), panelAttr(p.ID), logs.DetailAttr(grafana.ErrorDetail(p.Err)))
			}
			for _, q := range p.Queries {
				if q.Err != "" {
					callLogger(userID, channelID).Warn("a query of a Grafana panel failed", grafanaDashboardAttr(args.DashboardUID), panelAttr(p.ID), refAttr(q.RefID), logs.DetailAttr(q.Err))
				}
			}
		}
		callLogger(userID, channelID).Info("ran the queries of Grafana panels", grafanaDashboardAttr(args.DashboardUID), logs.CountAttr(len(res.Panels)), failedAttr(failed), rangeAttr(fmt.Sprint(res.Range)))
		return grafana.FormatRun(res), true

	case ToolGrafanaGetAnnotations:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Start        string   `json:"start"`
			End          string   `json:"end"`
			DashboardUID string   `json:"dashboard_uid"`
			PanelID      int      `json:"panel_id"`
			Tags         []string `json:"tags"`
			MatchAny     bool     `json:"match_any"`
			Type         string   `json:"type"`
			Limit        int      `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		now := time.Now()
		from, err := grafana.ParseTime(args.Start, now, false)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		to, err := grafana.ParseTime(args.End, now, true)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		if !from.IsZero() && to.IsZero() {
			to = now
		}
		list, err := h.grafanaClient.GetAnnotations(ctx, grafana.AnnotationOptions{
			From:         from,
			To:           to,
			DashboardUID: args.DashboardUID,
			PanelID:      args.PanelID,
			Tags:         args.Tags,
			MatchAny:     args.MatchAny,
			Type:         args.Type,
			Limit:        args.Limit,
		})
		if err != nil {
			return integrationToolErr(integrationGrafana, "reading Grafana annotations", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("read Grafana annotations", grafanaDashboardAttr(args.DashboardUID), logs.CountAttr(len(list)))
		return grafana.FormatAnnotations(list), true

	case ToolGrafanaGetSQLSchema:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Datasource string `json:"datasource"`
			Database   string `json:"database"`
			Table      string `json:"table"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.grafanaClient.SQLSchema(ctx, args.Datasource, args.Database, args.Table)
		if err != nil {
			return integrationToolErr(integrationGrafana, "reading the ClickHouse schema", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("read a SQL schema through Grafana", logs.DatasourceAttr(res.Datasource.UID), tableAttr(args.Table), tableCountAttr(len(res.Tables)), columnCountAttr(len(res.Columns)))
		return grafana.FormatSchema(res), true

	case ToolGrafanaQuerySQL:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			SQL         string `json:"sql"`
			Datasources any    `json:"datasources"`
			Start       string `json:"start"`
			End         string `json:"end"`
			Interval    string `json:"interval"`
			MaxRows     int    `json:"max_rows"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.grafanaClient.QuerySQL(ctx, grafana.SQLQuery{
			Datasources: grafanaStrings(args.Datasources),
			SQL:         args.SQL,
			Start:       args.Start,
			End:         args.End,
			Interval:    args.Interval,
			MaxRows:     args.MaxRows,
		})
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		logGrafanaRuns(userID, channelID, name, res.Runs)
		return grafana.FormatSQL(res), true

	case ToolGrafanaSearchLogs:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Datasources any            `json:"datasources"`
			Start       string         `json:"start"`
			End         string         `json:"end"`
			Service     any            `json:"service"`
			Severity    any            `json:"severity"`
			Text        any            `json:"text"`
			ExcludeText any            `json:"exclude_text"`
			Attributes  map[string]any `json:"attributes"`
			TraceID     string         `json:"trace_id"`
			Fields      any            `json:"fields"`
			CountBy     string         `json:"count_by"`
			Limit       int            `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.grafanaClient.SearchLogs(ctx, grafana.LogSearch{
			Datasources: grafanaStrings(args.Datasources),
			Start:       args.Start,
			End:         args.End,
			Services:    grafanaStrings(args.Service),
			Severities:  grafanaStrings(args.Severity),
			Text:        grafanaStrings(args.Text),
			ExcludeText: grafanaStrings(args.ExcludeText),
			Attributes:  grafanaVariables(args.Attributes),
			TraceID:     args.TraceID,
			Fields:      grafanaStrings(args.Fields),
			CountBy:     args.CountBy,
			Limit:       args.Limit,
		})
		if err != nil {
			return integrationToolErr(integrationGrafana, "searching ClickHouse logs", userID, channelID, err), true
		}
		logGrafanaRuns(userID, channelID, name, res.Runs)
		return grafana.FormatLogs(res), true

	case ToolGrafanaQueryMetrics:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Datasources any            `json:"datasources"`
			Start       string         `json:"start"`
			End         string         `json:"end"`
			Metric      string         `json:"metric"`
			Search      string         `json:"search"`
			Service     any            `json:"service"`
			Attributes  map[string]any `json:"attributes"`
			GroupBy     any            `json:"group_by"`
			Aggregation string         `json:"aggregation"`
			Interval    string         `json:"interval"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.grafanaClient.QueryMetrics(ctx, grafana.MetricQuery{
			Datasources: grafanaStrings(args.Datasources),
			Start:       args.Start,
			End:         args.End,
			Metric:      args.Metric,
			Search:      args.Search,
			Services:    grafanaStrings(args.Service),
			Attributes:  grafanaVariables(args.Attributes),
			GroupBy:     grafanaStrings(args.GroupBy),
			Aggregation: args.Aggregation,
			Interval:    args.Interval,
		})
		if err != nil {
			return integrationToolErr(integrationGrafana, "querying ClickHouse metrics", userID, channelID, err), true
		}
		logGrafanaRuns(userID, channelID, name, res.Runs)
		return grafana.FormatMetrics(res), true

	case ToolGrafanaSearchTraces:
		if errMsg := requireReady("Grafana", h.grafanaClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Datasources   any            `json:"datasources"`
			Start         string         `json:"start"`
			End           string         `json:"end"`
			TraceID       string         `json:"trace_id"`
			Service       any            `json:"service"`
			SpanName      string         `json:"span_name"`
			MinDurationMs float64        `json:"min_duration_ms"`
			Status        string         `json:"status"`
			Attributes    map[string]any `json:"attributes"`
			Order         string         `json:"order"`
			Limit         int            `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.grafanaClient.SearchTraces(ctx, grafana.TraceSearch{
			Datasources:   grafanaStrings(args.Datasources),
			Start:         args.Start,
			End:           args.End,
			TraceID:       args.TraceID,
			Services:      grafanaStrings(args.Service),
			SpanName:      args.SpanName,
			MinDurationMs: args.MinDurationMs,
			Status:        args.Status,
			Attributes:    grafanaVariables(args.Attributes),
			Order:         args.Order,
			Limit:         args.Limit,
		})
		if err != nil {
			return integrationToolErr(integrationGrafana, "searching ClickHouse traces", userID, channelID, err), true
		}
		logGrafanaRuns(userID, channelID, name, res.Runs)
		return grafana.FormatTraces(res), true

	default:
		return "", false
	}
}

func grafanaStrings(v any) []string {
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s := strings.TrimSpace(fmt.Sprint(x)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func logGrafanaRuns(userID, channelID, tool string, runs []grafana.DatasourceRun) {
	for _, r := range runs {
		failed := 0
		for ref, q := range r.Results {
			if q.Err != "" {
				failed++
				callLogger(userID, channelID).Warn("a query through a Grafana datasource failed", logs.ToolAttr(tool), logs.DatasourceAttr(r.Datasource.UID), refAttr(ref), logs.DetailAttr(q.Err))
			}
		}
		if r.Err != nil {
			callLogger(userID, channelID).Warn("a Grafana datasource could not be queried", logs.ToolAttr(tool), logs.DatasourceAttr(r.Datasource.UID), logs.DetailAttr(grafana.ErrorDetail(r.Err)))
			continue
		}
		callLogger(userID, channelID).Info("queried a Grafana datasource", logs.ToolAttr(tool), logs.DatasourceAttr(r.Datasource.UID), logs.CountAttr(len(r.Results)), failedAttr(failed))
	}
}

func grafanaVariables(in map[string]any) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		switch t := v.(type) {
		case string:
			out[k] = t
		case []any:
			parts := make([]string, 0, len(t))
			for _, x := range t {
				parts = append(parts, fmt.Sprint(x))
			}
			out[k] = strings.Join(parts, ",")
		case nil:
		default:
			out[k] = fmt.Sprint(t)
		}
	}
	return out
}
