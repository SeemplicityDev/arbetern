# Datadog Integration

Sessions can search and count logs, query metrics, look at monitors, hosts and
dashboards, find the PostgreSQL statements that cost the most, see who is on
call, and page a team. They use Datadog's REST API on its US site
(`datadoghq.com`), its EU site (`datadoghq.eu`) or both.

`datadog_create_page` is the only tool that writes. Nothing creates, edits or
mutes a monitor, a dashboard or anything else in Datadog.

## Access

The integration id is `datadog`. Every tool but `datadog_create_page` is a
read: a person reaches them when the access policy lists them under
`integrations.datadog.read`, and a service principal when `datadog` is in its
`read` list. `write` on `datadog` adds paging and nothing else. Every call uses
the deployment's keys, so the policy decides who may ask and the application
key decides what can be read. See [ACCESS.md](ACCESS.md).

## Tools

| Tool | Description |
|---|---|
| `datadog_search_logs` | The newest logs that match a search query, with their tags and attributes: 20 unless asked for more, 50 at most, and whether there are more. Default window: the last hour |
| `datadog_logs_aggregate` | Counts over every matching log, without sampling, for the largest values of up to four facets, with the p50, p95 and p99 of a numeric `measure`. With `interval`, counts over time for the ten largest groups and when each changed level. Default window: the last 14 days |
| `datadog_query_metrics` | The series of a metric query, up to 50, with the average, minimum, maximum and last value of each, and for the top ten when they changed level. Default window: the last hour |
| `datadog_list_monitors` | How many monitors match a search in the syntax of Datadog's Manage Monitors page, such as `status:Alert tag:env:prod`, or plain words of their names and messages, and the first 20 of them, 50 at most: state, type, the start of the message, tags and link |
| `datadog_get_monitor` | One monitor by its id: its query, its whole message, state, tags and creator |
| `datadog_list_hosts` | Hosts with whether they are up, their apps, tags and platform |
| `datadog_list_dashboards` | How many dashboards hold the given words in their title or description, and the first 20 of them, 50 at most, with their id, description, author and link |
| `datadog_get_dashboard` | One dashboard by its id: its description, layout and the titles and types of its widgets |
| `datadog_dbm_top_queries` | PostgreSQL statements ranked by total time or by mean time per call, from Database Monitoring's query metrics, with calls and rows per call. `baseline_days` compares each with the days before. Default window: the last 24 hours |
| `datadog_dbm_samples` | What was running on a PostgreSQL database: each statement's longest duration, users, applications and wait events, how often it blocked others or was blocked, and its explain plans. Datadog keeps these for 15 days. Default window: the last hour |
| `datadog_get_on_call` | Who is on call now, for a Datadog On-Call schedule by its id or a team by its handle; for a team also whom each step of its escalation policy reaches |
| `datadog_create_page` | Pages a team, or one person, through Datadog On-Call, which notifies whoever is on call by the team's own routing and escalation |

- **Which site.** With both sites configured, a call that names no `site` asks
  both and answers in one section per site. A monitor, a dashboard, a schedule
  or a team is looked for on one site after the other. A page goes to one site,
  so with both configured `datadog_create_page` needs `site`.
- **Times.** `from` and `to` take an offset from now (`-15m`, `now-7d`), an
  ISO 8601 time (UTC without an offset) or unix seconds or milliseconds. The two
  log tools also take Datadog's own date math, such as `now/d`.

The log and metric signals of [projects](PROJECTS.md) read Datadog too, and so
can the [dashboards](WORKFLOWS.md#dashboards) that arbetern queries itself. Both
use the keys below.

## Credentials

Each site takes an API key and an application key, and is used once both are
set:

| Environment variable | Site |
|---|---|
| `DD_API_KEY_US`, `DD_APP_KEY_US` | `datadoghq.com` |
| `DD_API_KEY_EU`, `DD_APP_KEY_EU` | `datadoghq.eu` |

Startup logs the sites in use:

```json
{"level":"INFO","msg":"integration enabled","component":"server","integration":"datadog","site":"US (datadoghq.com), EU (datadoghq.eu)"}
```

An application key can do what its owner can, narrowed to the scopes it is
given. Make its owner a Datadog service account whose role allows what you want
from this table and no more, and give the key the same scopes:

| Scope | Needed by |
|---|---|
| `logs_read_data` | `datadog_search_logs`, `datadog_logs_aggregate` |
| `timeseries_query` | `datadog_query_metrics`, `datadog_dbm_top_queries` |
| `monitors_read` | `datadog_list_monitors`, `datadog_get_monitor` |
| `hosts_read` | `datadog_list_hosts` |
| `dashboards_read` | `datadog_list_dashboards`, `datadog_get_dashboard` |
| `on_call_read` | `datadog_get_on_call` |
| `teams_read` | `datadog_get_on_call`, to find a team by its handle |
| `on_call_page` | `datadog_create_page`. Leave it out where nobody should be paged |

`datadog_dbm_samples` is the exception: it needs an application key without
scopes, whose owner may read Database Monitoring. Such a key can do all its
owner can, which makes the owner's role the only bound.

## Helm

Set the keys in `secretValues` (see [`helm/values.yaml`](../helm/values.yaml)):

```yaml
secretValues:
  dd-api-key-us: "…"
  dd-app-key-us: "…"
  # dd-api-key-eu: "…"
  # dd-app-key-eu: "…"
```

The chart wires each into its environment variable only when the key is present.

## Reliability

- `408`, `429` and `5xx` answers and transport errors are retried up to four
  times with backoff, for as long as Datadog's rate-limit header asks, up to 30
  seconds at a time.
- A page is repeated only after a `429`, which Datadog answers before it does
  anything, so one call never pages twice.
- The keys travel in request headers and are never logged.

## Troubleshooting

**`403` with "the Datadog application key needs the On-Call Read scope"**
- The key lacks `on_call_read`. The same message names `teams_read` or
  `on_call_page` when one of those is missing.

**`403` with "DBM samples and plans need an application key without scopes"**
- See [Credentials](#credentials).

**`no Datadog client configured for site "eu"`**
- Only one of the EU site's two keys is set, or neither.
