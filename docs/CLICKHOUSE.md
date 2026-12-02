# ClickHouse Integration

arbetern integrates with **ClickHouse** so sessions can:

- pull an organization's **usage-cost report** from the **ClickHouse Cloud API**
  — a per-day, per-entity breakdown of spend in **ClickHouse Credits (CHC)**
  across services, data warehouses and ClickPipes (`clickhouse_usage_cost`); and
- run **read-only SQL** against the databases and tables of one or more
  ClickHouse servers, on ClickHouse Cloud or self-hosted, via their HTTP
  interface (`clickhouse_query`).

The two surfaces are configured independently — enable either or both.

## Access

The integration id is `clickhouse`. Both tools are reads: a person reaches them
when the access policy lists them under `integrations.clickhouse.read`, and a
service principal when `clickhouse` is in its `read` list. Every query runs as
the database user of its connection, so the policy decides who may ask and that
user's grants decide what can be read. See [ACCESS.md](ACCESS.md).

The billing tool hits the read-only endpoint
`GET /v1/organizations/{organizationId}/usageCost` and returns the grand total
plus the daily per-entity cost records for the requested window. The query tool
POSTs read-only SQL to the HTTP interface of the connection it names and returns
the result rows.

## Required Credentials

Authentication uses **HTTP Basic auth** with a ClickHouse Cloud **API key** (a
key ID as the username and a key secret as the password). Create the key in the
ClickHouse Cloud console and note your **organization ID**, then expose:

| Environment Variable | Required | Description |
|---|---|---|
| `CLICKHOUSE_KEY_ID` | for billing | Cloud API key ID (HTTP Basic username) |
| `CLICKHOUSE_KEY_SECRET` | for billing | Cloud API key secret (HTTP Basic password) |
| `CLICKHOUSE_ORGANIZATION_ID` | for billing | Organization ID the usage-cost report covers (a UUID) |
| `CLICKHOUSE_QUERY_DSNS` | for SQL query | Comma-separated `http(s)://<user>:<password>@<host>:<port>/<database>` URLs, one per server (see [Connections](#connections)) |

The two surfaces are independent: set the three `CLICKHOUSE_KEY_*` /
`CLICKHOUSE_ORGANIZATION_ID` values to enable the billing tool
(`clickhouse_usage_cost`), and/or set `CLICKHOUSE_QUERY_DSNS` to enable the
read-only SQL query tool (`clickhouse_query`). Each tool is advertised only once
its own connectivity check succeeds. A lightweight background probe (a minimal
single-day `usageCost` call for billing, a `SELECT 1` on each SQL connection —
the same paths and permissions the tools use) is attempted and retried, so a
tool becomes available once its first call succeeds; until then it is not
advertised to the model. Startup logs:

```
ClickHouse integration enabled (organization: 00000000-0000-0000-0000-000000000000)
ClickHouse SQL enabled (connections: analytics, otel)
```

## Setup

1. **Find your organization ID.** In the ClickHouse Cloud console open
   **Organization** settings; the organization ID (a UUID) is shown there and in
   the console URL.

2. **Create an API key.** In the console go to **Organization → API Keys →
   New API key**. Give it a name and the **organization-level** role needed to
   read billing/usage data. The console returns a **key ID** and a **key
   secret** — copy the secret immediately (it is shown only once).

3. **Grant least privilege.** The key only needs to read the organization's
   usage cost. Prefer the most restrictive role your organization offers and
   avoid granting service-admin scope to a reporting key.

> The key authenticates at the organization scope; the connector is read-only by
> construction (it only issues `GET …/usageCost`), but the role you assign is the
> real boundary on what the key can do.

## SQL Query Interface (read-only)

The `clickhouse_query` tool runs read-only SQL against a ClickHouse server's
own **HTTP interface**: port **8443** for HTTPS on ClickHouse Cloud, usually
**8123** (HTTP) or **8443** (HTTPS) on a self-hosted server. It is
intentionally **generic**: it exposes the raw read-only query capability
(`SHOW` / `DESCRIBE` / `EXISTS` / `SELECT`) so a session can discover databases
and tables and count or aggregate rows. Any business-specific mapping — e.g.
which database belongs to a given tenant, or which table holds a particular kind
of record — belongs in a **skill**, never in arbetern's source.

### Connections

`CLICKHOUSE_QUERY_DSNS` holds one URL per server, separated by commas:

```
https://<user>:<password>@<host>:8443,http://<user>:<password>@<other-host>:8123/<database>
```

- The scheme, host and port are the server's HTTP interface; for ClickHouse
  Cloud, find the HTTPS endpoint under **Connect** in the console.
- The user and password authenticate with HTTP Basic. Percent-encode special
  characters in them (`@` as `%40`, `:` as `%3A`, `/` as `%2F`, `,` as `%2C`).
- The path optionally names the default database for unqualified table names.
  Nothing else may follow the host: no query string, no settings.
- A connection is named after its default database, or after its host (with
  the port when it is not 8123 for `http` or 8443 for `https`) when it names
  none. When two share a name, the ones with a database are named
  `host/database`; two URLs for the same server and database are refused. The
  model picks a connection by that name, and the Integrations page lists them
  with any that have not answered yet.
- An invalid URL disables the integration with a startup log line that gives
  its position in the list, never its text.

The servers must be reachable from arbetern's server pods; private addresses,
such as a ClickHouse Service in the same cluster, are fine.

### Set up a read-only database user

Create (or reuse) a database user that can only read on every server, and put
it in that server's URL:

```sql
CREATE USER arbetern_ro IDENTIFIED BY 'REPLACE_ME' SETTINGS readonly = 2;
GRANT SELECT, SHOW TABLES, SHOW DATABASES ON *.* TO arbetern_ro;
```

### Defense in depth

Read-only is enforced two ways: the recommended `readonly`/SELECT-only user
**and** an in-code guard that rejects any statement which is not clearly
read-only before it is ever sent. Only `SELECT` / `WITH` / `SHOW` / `DESCRIBE` /
`EXISTS` / `EXPLAIN` are permitted; `INSERT` / `ALTER` / `CREATE` / `DROP` /
`DELETE` / `SET` / `SYSTEM` commands and any other write or state change are
refused (whether standalone or hidden inside a `WITH …` prefix), as are table
functions that reach outside the database (`url`, `s3`, `remote`, `file`, …).
The `system.*` tables stay readable. `grafana_query_sql` uses the same guard.
Result sets are capped server-side via `max_result_rows`.

### Attribution

Every query is sent with the HTTP `User-Agent: arbetern/clickhouse-connector`,
which ClickHouse records as `http_user_agent` in `system.query_log`. You can
therefore see exactly which queries came from arbetern:

```sql
SELECT event_time, user, query
FROM system.query_log
WHERE http_user_agent LIKE 'arbetern/%'
ORDER BY event_time DESC
LIMIT 20;
```

## Helm Deployment

Static credentials via the chart's secret values:

```yaml
createSecret: true

secretValues:
  clickhouse-key-id: "your-clickhouse-key-id"
  clickhouse-key-secret: "your-clickhouse-key-secret"
  clickhouse-organization-id: "00000000-0000-0000-0000-000000000000"
  # Optional — read-only SQL on one or more servers (clickhouse_query):
  clickhouse-query-dsns: "https://arbetern_ro:REPLACE_ME@abc123.us-east-1.aws.clickhouse.cloud:8443,http://arbetern_ro:REPLACE_ME@clickhouse.example.internal:8123/otel"
```

Or create the secret manually:

```bash
kubectl create secret generic arbetern-secrets \
  --from-literal=clickhouse-key-id=... \
  --from-literal=clickhouse-key-secret=... \
  --from-literal=clickhouse-organization-id=...
```

The chart only emits the `CLICKHOUSE_*` env vars when `clickhouse-key-id` is
non-empty in `secretValues`, so leaving the block unset cleanly disables the
billing integration. `CLICKHOUSE_QUERY_DSNS` is emitted independently when
`clickhouse-query-dsns` is non-empty.

## Available Tool

| Tool | Description |
|---|---|
| **clickhouse_usage_cost** | Retrieve the organization usage-cost report for a date range. Returns the grand total plus a per-day, per-entity breakdown (service / data warehouse / ClickPipe) in ClickHouse Credits (CHC) and a cost-by-category split (compute, storage, backup, data transfer). Accepts `from_date` (required, `YYYY-MM-DD`), `to_date` (required, `YYYY-MM-DD`, inclusive) and an optional `filters` array of resource-tag filters |
| **clickhouse_query** | Run read-only SQL on a configured ClickHouse connection and return the rows as a table, under the connection's name. Use `SHOW DATABASES` / `SHOW TABLES FROM <db>` to discover schema, `DESCRIBE <db>.<table>` / `EXISTS TABLE <db>.<table>` to inspect, and `SELECT …` (e.g. `SELECT count() FROM <db>.<table>`) to count or aggregate. Accepts `sql` (required), `connection` (required when more than one is configured) and an optional `row_limit` (1..10000, default 1000). Non-read-only statements are rejected |

### Parameters

```json
{
  "from_date": "2024-12-01",
  "to_date": "2024-12-31",
  "filters": ["tag:Environment=Production"]
}
```

- **from_date / to_date** are ISO-8601 dates evaluated in **UTC**. `to_date` is
  inclusive and may be at most **30 days after** `from_date` (a maximum 31-day
  window). Wider windows are rejected client-side before the request is sent.
- **filters** is optional and currently supports **resource-tag** filters only,
  e.g. `tag:Environment=Production`. Omit it for the whole organization.

## Example Requests

```
@Arbetern what did we spend on ClickHouse last week
@Arbetern which ClickHouse service is driving cost this month
@Arbetern ClickHouse spend from 2024-12-01 to 2024-12-31 filtered to tag:Environment=Production
@Arbetern in ClickHouse, list the databases
@Arbetern in ClickHouse, show create table acme.findings
@Arbetern which tables in ClickHouse are the largest on disk
```

## Limitations

- **Billing tool = usage cost only.** `clickhouse_usage_cost` wraps the billing
  usage-cost endpoint only; other ClickHouse Cloud APIs (services, keys,
  members, …) are not exposed.
- **Read-only.** `clickhouse_usage_cost` issues a single `GET …/usageCost`;
  `clickhouse_query` refuses any statement that is not clearly read-only and is
  best paired with a SELECT-only database user. Neither ever creates, modifies
  or deletes anything.
- **31-day window.** For `clickhouse_usage_cost`, `to_date` may be at most 30
  days after `from_date`. Split a longer period into multiple calls.
- **Cost unit is CHC.** Amounts are reported in ClickHouse Credits, not a fiat
  currency. The grand total, per-entity totals and category rollup are all in
  CHC.
- **Query result cap.** `clickhouse_query` returns at most `row_limit` rows
  (default 1000, max 10000); larger result sets are capped server-side and
  marked truncated.
- **One connection per call.** A question about data spread over several
  servers takes one call per connection.
