---
name: datadog-observability
description: Use when the request mentions Datadog, logs, monitors, alerts, hosts, CPU, memory, latency or other metrics, slow PostgreSQL queries, who is on call, or asks to build a dashboard from Datadog metrics, monitors or logs.
integrations: [datadog]
---

# Datadog observability

## Logs and monitors

- When the person mentions Datadog, logs, monitors, alerts, hosts or dashboards, use the Datadog tools straight away.
- For an incident: search the logs for the error pattern (datadog_search_logs), then read the relevant monitors (datadog_list_monitors, datadog_get_monitor) for the alerting context.
- Take ids from URLs: `.../monitors/12345` gives monitor id `12345`; `.../dashboard/abc-def-ghi/name` gives dashboard id `abc-def-ghi`.
- For a triggered monitor, read its query (the threshold and condition) and its message, which usually holds the reasoning and escalation steps its authors wrote.
- When an alert or the request names a pod or container, search by `pod_name` first (`pod_name:checkout-worker-7d9f8b6c5-x2k4q`). Fall back to `service:<name>` only when there is no pod name or the pod search is empty. Pod-level queries avoid noise from other pods of the service.
- Query syntax: `pod_name:prefix*`, `service:name status:error`, `env:prod source:kubernetes @http.status_code:>499`.
- datadog_logs_aggregate counts log events per interval and group; use it to see when a workload's rate changed.
- datadog_list_hosts shows infrastructure health and which hosts run a service. datadog_get_dashboard and datadog_list_dashboards show what a team tracks.
- datadog_get_on_call says who is on call now for a Datadog On-Call schedule, by the schedule's UUID from its link (`.../on-call/schedules/<id>`), or for a team, by its handle as in `@oncall-<handle>`. Use it to route work to the person on shift.
- datadog_create_page pages a team through Datadog On-Call. Page only when the person asks for it or the work's own rules call for it, once per incident.
- After finding errors in logs, search the code for the message to understand the cause.

## Metrics

- For any numeric question (CPU, memory, network, disk, latency, throughput, error rate, pod count), use datadog_query_metrics. It is the only tool that returns metric values broken down by tag. Never answer that only logs and monitors can be searched.
- Kubernetes examples: `avg:kubernetes.cpu.usage.total{cluster_name:<cluster>} by {kube_app_name}` (nanocores), `avg:kubernetes.cpu.requests{*} by {kube_app_name}` (nanocores), `avg:kubernetes.memory.usage{*} by {kube_app_name}` (bytes).
- Keep each query simple and single-metric. Do not inline scalar arithmetic or divide one grouped query by another (`... * 100`, `A / B`): the metrics query API does not evaluate these reliably against grouped queries and often returns the raw numerator. For a ratio such as usage against requests, run the numerator and the denominator as two queries and compare them.
- Group by a tag the workloads actually carry. A large `N/A` bucket means the tag is missing on most of them; `kube_app_name` (the `app.kubernetes.io/name` label) is usually present where `kube_service` is not. Use `kube_service`, `kube_deployment` or `host` when the person asks for those.
- The Kubernetes integration reliably emits `kubernetes.cpu.usage.total`, `kubernetes.cpu.requests`, `kubernetes.cpu.limits` (may be 0 when no limit is set), `kubernetes.memory.usage`, `kubernetes.memory.requests`, `kubernetes.memory.limits`, `kubernetes.pods.running` and `kubernetes_state.*`. `kubernetes.cpu.user.utilization` and `kubernetes.cpu.utilization` are often absent.
- Never divide by `kubernetes.cpu.limits` for utilisation: many workloads have no limit and the division degenerates. Use requests as the denominator.
- When more than one Datadog site is configured, pick the `site` argument from the URLs or cluster names in the request; leave it out to query every site.
- For "which services are over or under N", filter the returned series on their average yourself.
- Always state the unit (nanocores, bytes, percent). Do not call a nanocore value a percentage.

## PostgreSQL performance

- datadog_dbm_top_queries ranks statements by total time or mean time per call, with calls, rows per call, share of time and the SQL.
- datadog_dbm_samples shows what was running: duration, user, application, wait events and explain plans (`dbm_type:activity` or `dbm_type:plan`, `@db.query_signature:<sig>`, `@duration:>N` in nanoseconds).
- Name the statement from these before calling a database slow, and check its numbers before suggesting an index or a rewrite. A statement that already runs in milliseconds rarely needs one.

## Attributing load on a datastore you cannot inspect

When a datastore is saturated and its own statistics are out of reach:

1. Query its pods' or hosts' CPU and its integration metrics (queries, rows read, merges, mutations, parts) from hours before the alert, and note when each series shifted.
2. Aggregate each candidate workload's per-operation log line by interval and service, and compare its shift times with the datastore's.
3. Search the code for that log message and read what one operation sends to the datastore: a per-row delete, an append, a full scan.

The lead is the workload whose shift matches and whose operation is expensive. Say which step you could not complete.

## Dashboards built with create_dashboard

Pick the source type by what the dashboard must show:

- `datadog_query_metrics` runs a metric query; the viewer draws a line chart per site and an avg/min/max/last table. Use it for every dashboard about numbers, including "which services are over N" views.
- `datadog_list_monitors` returns a plain list of alert definitions. Use it only when the person wants the monitors themselves ("monitors alerting in prod"). It cannot answer metric questions.
- `datadog_search_logs` lists recent log events for a query.

For a metrics source, give a full single-metric query broken down by the relevant tag, for example `{"query":"avg:kubernetes.cpu.usage.total{*} by {kube_app_name}","from":"-1h","top_n":20}`. For "utilisation against requests", add the usage query and the requests query as two sources in the same dashboard. Default `from` to `-1h` for a five-minute refresh and `-24h` for an hourly one. `top_n` defaults to 20 series sorted by average; raise it only when a wide fleet view is asked for. The viewer shows raw values, so name the unit in the report.
