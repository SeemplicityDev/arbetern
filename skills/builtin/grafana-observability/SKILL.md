---
name: grafana-observability
description: Use when the request mentions Grafana, shares a Grafana dashboard link, asks what a dashboard or panel shows or how it is computed, or needs logs, metrics, traces or SQL from data sources that Grafana reaches.
integrations: [grafana]
---

# Grafana observability

Everything here is read-only: dashboards and data cannot be changed.

## Dashboards

- A Grafana link has the form `https://<instance>/d/<uid>/<slug>`; the uid is the segment after `/d/`. Skip the search when a link gives it.
- Flow: grafana_search_dashboards (or grafana_search_folders) to find the dashboard, grafana_get_dashboard_summary for its panel ids, variables and default range, then grafana_run_panel_query with every panel you need in one call (up to 8).
- A run uses the dashboard's default range and saved variable selections unless you pass start/end or variables. Dashboards for one tenant or service usually take it through a variable.
- A datasource variable (often named `datasource`) takes a uid, a name or a unique fragment from grafana_list_datasources, which points the panel at another cluster.
- To explain how a number is computed, read the panel's query with grafana_get_dashboard_panel_queries. grafana_get_dashboard_property gives thresholds, units and links.
- grafana_get_annotations lists deploy markers and notes pinned to a time window, which helps when correlating a spike with a change.

## Logs, metrics and traces

- grafana_search_logs (errors, text, attributes, trace ids), grafana_query_metrics (list metric names first when unsure, then group by service or attributes) and grafana_search_traces read telemetry stored in SQL-backed data sources.
- They query every such data source unless you pass `datasources`. Say which cluster each finding came from.

## Anything else, with SQL

- Read grafana_get_sql_schema first: it shows each table's engine, size, partition key, sort key and retention.
- Then run read-only SQL with grafana_query_sql. Always bound the time column with `$__timeFilter(col)`, filter on the table's sort key, and aggregate rather than pulling raw rows.
- A panel's query is a good starting point for reviewing a table's access pattern: read the SQL, check it against the sort key and partitioning, and confirm the pruning with an EXPLAIN through grafana_query_sql.
- An observability cluster's system tables describe that cluster, not the application's databases. Check which cluster a data source is before using them to explain load.

## Reporting

State the time range, interval and cluster the numbers cover, and include the panel's "open in Grafana" link when the tool returns one.
