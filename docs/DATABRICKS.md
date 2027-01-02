# Databricks Integration

arbetern integrates with the **Databricks SQL Statement Execution API** so
sessions can run read-only SQL against a Databricks SQL warehouse and
return the results as a table — ad-hoc analytics over Unity Catalog tables and
Databricks system tables (cost/DBU reporting from `system.billing.usage`, job
run history, lineage, etc.).

The same service principal can also serve the models sessions run on;
see [Model provider](#model-provider).

## Access

The integration id is `databricks`. `databricks_query` is a read: a person
reaches it when the access policy lists them under
`integrations.databricks.read`, and a service principal when `databricks` is in
its `read` list. Every query runs as the one configured service principal of
the workspace, so the policy decides who may ask and Unity Catalog grants
decide what can be read. See [ACCESS.md](ACCESS.md).

`databricks_query` returns rows as they are. Workspaces that hold customer data
are better read as schema and aggregates only, through two other tools with a
grant of their own; see [Data workspaces](#data-workspaces).

Each `databricks_query` call runs **read-only SQL** on the warehouse. The `sql` may be a single
statement or a script of several `;`-separated statements (e.g. `DECLARE`/`SET`
session variables followed by a `SELECT`); the warehouse returns the result of
the last statement. The client validates **every** statement and rejects
mutating ones (`INSERT` / `UPDATE` / `DELETE` / `MERGE` / `CREATE` / `DROP` /
`ALTER` / `TRUNCATE` / `GRANT` / …) — standalone or hidden inside a `WITH` /
`BEGIN` block. Only `SELECT`, `WITH`, `SHOW`, `DESCRIBE`, `EXPLAIN`, `VALUES`
and a small set of read/session statements (`DECLARE` / `SET` / `USE`) are
allowed.

## Required Credentials

Authentication uses the **OAuth 2.0 machine-to-machine (client-credentials)
grant** against the workspace token endpoint (`{host}/oidc/v1/token`, scope
`all-apis`). Create a **workspace service principal**, generate an OAuth
secret for it, and grant it access to a SQL warehouse (see RBAC below), then
expose:

| Environment Variable | Required | Description |
|---|---|---|
| `DATABRICKS_HOST` | yes | Default workspace URL, e.g. `https://dbc-1234abcd-5678.cloud.databricks.com`. A bare hostname is accepted and normalised to `https://` |
| `DATABRICKS_CLIENT_ID` | yes | Service principal OAuth client ID (its application ID) |
| `DATABRICKS_CLIENT_SECRET` | yes | Service principal OAuth secret |
| `DATABRICKS_WAREHOUSE_ID` | no | Default SQL warehouse ID (from the warehouse's **Connection details** tab). When unset, a warehouse the principal can use is selected automatically in whichever workspace a query targets |
| `DATABRICKS_ALLOWED_HOSTS` | no | Comma-separated extra workspace URLs a single query may be redirected to. See [Querying several workspaces](#querying-several-workspaces) |

arbetern enables the `databricks_query` tool only when **all three** required values are
set. The OAuth token exchange is attempted in the background and retried, so
the tool becomes available once the first handshake succeeds; until then it is
not advertised to the model. Startup logs:

```json
{"level":"INFO","msg":"integration enabled","component":"server","integration":"databricks","url":"https://dbc-....cloud.databricks.com","warehouse":"1234567890abcdef"}
```

## Setup & RBAC

1. **Create a service principal.** In the workspace admin settings (or via the
   account console) create a service principal and add it to the workspace.

2. **Generate an OAuth secret.** On the service principal, create an OAuth
   secret — this yields the client ID / client secret pair used above. (This
   is OAuth M2M, *not* a personal access token.)

3. **Grant warehouse access.** Give the service principal **CAN USE** on the
   target SQL warehouse so it can submit statements:
   - SQL Warehouses → your warehouse → **Permissions** → add the service
     principal with **Can use**.

4. **Grant data access (Unity Catalog).** Grant the principal `USE CATALOG` /
   `USE SCHEMA` and `SELECT` on the catalogs/schemas you want queryable.
   For Databricks **system tables** (e.g. cost analysis), grant `SELECT` on the
   relevant system schema:

   ```sql
   GRANT USE CATALOG ON CATALOG system TO `<service-principal-application-id>`;
   GRANT USE SCHEMA  ON SCHEMA  system.billing TO `<service-principal-application-id>`;
   GRANT SELECT      ON SCHEMA  system.billing TO `<service-principal-application-id>`;
   ```

> Grant only the catalogs/schemas that are genuinely needed. The connector is
> read-only by construction, but Unity Catalog grants are still the real
> boundary on what data a session can see.

> Every request is sent with the HTTP `User-Agent: arbetern/databricks-connector`,
> so queries this connector runs are attributable to arbetern in the workspace's
> audit logs.

## Helm Deployment

Static credentials via the chart's secret values:

```yaml
createSecret: true

secretValues:
  databricks-host: "https://dbc-1234abcd-5678.cloud.databricks.com"
  databricks-client-id: "00000000-0000-0000-0000-000000000000"
  databricks-client-secret: "dose..."
  databricks-warehouse-id: "1234567890abcdef"
```

Or create the secret manually:

```bash
kubectl create secret generic arbetern-secrets \
  --from-literal=databricks-host=https://dbc-....cloud.databricks.com \
  --from-literal=databricks-client-id=... \
  --from-literal=databricks-client-secret=... \
  --from-literal=databricks-warehouse-id=...
```

The chart only emits the `DATABRICKS_*` env vars when `databricks-host` is
non-empty in `secretValues`, so leaving the block unset cleanly disables the
integration.

## Model provider

With `MODEL_PROVIDER=databricks` (chart value `models.provider: databricks`)
the session gateway sends every model call to the workspace's AI Gateway
instead of the Anthropic API. For Claude models sessions notice no difference:
both speak the Anthropic Messages API. The workspace's other models can run
sessions too, see [Other models](#other-models).

| | |
|---|---|
| Endpoint | `{DATABRICKS_HOST}/ai-gateway/anthropic/v1/messages` for models on the `messages` API, which every Claude model is, and `{DATABRICKS_HOST}/ai-gateway/mlflow/v1/chat/completions` for models on the `chat` API |
| Identity | The service principal above. Both uses share one cached OAuth token per workspace; `ANTHROPIC_API_KEY` is not needed. |
| Model names | A model's ID gets the prefix on the way out: `example-model` is sent as `system.ai.example-model`. `DATABRICKS_MODEL_PREFIX` changes the prefix: `databricks-` for serving endpoints, `<catalog>.<schema>.` for model services of your own (for example with rate limits, guardrails or fallbacks). An ID that already starts with the prefix or with `databricks-` is sent as it is, so the models of [`MODELS`](CONFIGURATION.md#models) and of workflows may also be written in these forms. |
| Model list | For the [model families](CONFIGURATION.md#model-families) of `MODELS`, arbetern lists the model services of the prefix's schema (`GET /api/2.1/unity-catalog/model-services?parent=schemas/system.ai`), or the workspace's serving endpoints when the prefix is `databricks-`, and runs each family on its newest release that answers. |
| Prompt caching | The `cache_control` blocks a session sends reach Databricks as they are, except that a workflow run which follows another closely asks for its instructions and tools to be [kept for an hour](SESSIONS.md#what-every-model-call-carries) (`"ttl": "1h"`). If Databricks refuses a call for that, the gateway sends it again without and asks for the usual life from then on. Cache reads and writes are counted from `usage` as on the Anthropic API, and the tokens written for an hour from its `cache_creation.ephemeral_1h_input_tokens`. |
| Thinking, tools, images, streaming | Passed through unchanged. |
| Effort | The gateway sets the effort of a person's session on every call: the strongest its model accepts for a hard request, the model's `usual_effort` for any other. On Databricks the strongest is `high` for Claude Haiku and `max` for the other Claude models; `effort` in `MODELS` changes it per model. |
| Context compaction | Done by the session engine before the context fills, the same on both providers. |
| Beta flags | Not forwarded: Databricks documents the generally available Messages API only. |
| Cost | The billing page prices a call at the rate the price table lists for the model on Databricks (`databricks/system.ai.<id>`), else at the model's public per-token rate; set `LLM_PRICE_OVERRIDES` to the rates Databricks bills you. |

The workspace needs Unity Catalog and a region where its AI Gateway serves the
Claude models. The service principal needs the **Workspace access** (or
**Consumer access**) entitlement and permission to query the model services it
is sent to: `EXECUTE` on them, with `USE CATALOG` and `USE SCHEMA` on their
catalog and schema. The same two privileges let it list them, which a model
family needs, and the list holds only the model services it may use. If the
workspace has IP access lists, they must admit the addresses arbetern's pods
connect from.

```yaml
models:
  provider: databricks

secretValues:
  databricks-host: "https://dbc-1234abcd-5678.cloud.databricks.com"
  databricks-client-id: "00000000-0000-0000-0000-000000000000"
  databricks-client-secret: "REPLACE"
```

Switching back is `models.provider: anthropic` with `anthropic-api-key` in
the Secret.

### Other models

A model of the workspace that is not a Claude model runs sessions once it is
listed in `MODELS` (chart value `models.lineup`), next to the Claude models
that should stay on offer:

```yaml
models:
  provider: databricks
  lineup:
    - {id: haiku, level: 1, work: [other]}
    - {id: sonnet, level: 2}
    - {id: opus, level: 3}
    - {id: example-model, name: "Example Model", api: messages, effort: high}
    - {id: other-model, name: "Other Model", level: 2, effort: xhigh}
```

An `id` without a version is a [model family](CONFIGURATION.md#model-families)
here too: `gpt-astra` or `gemini-helium` runs on the newest release of that
family the workspace lists, under that release's name.

Such a model runs through one of two APIs, chosen by the entry's `api`:

| | `api: messages` | `api: chat` (the default) |
|---|---|---|
| For | The families Databricks translates the Anthropic Messages API for. Its documentation lists GPT, Gemini, GLM, Kimi and DeepSeek models. | Every other model. |
| Tools | Sent in the Anthropic form, as for a Claude model. | Function tools in the OpenAI form. Databricks documents limits for them: 32 tools at most and no parallel calls. A model that takes tools only through another API cannot run sessions on this one. |
| Effort | Sent as a thinking budget, which Databricks reads as the effort: `low`, `medium` or `high`. An entry cannot ask for more. | Sent as `reasoning_effort`. |
| What a session may send | What it may send for a Claude model. Databricks ignores `top_k` and stop sequences for these models, and uses prompt-caching markers only for GPT models. | The model, the messages, the tools and their choice, the output limit, sampling settings, stop sequences, the response format and streaming. Any other field is refused. |
| Usage | Read from the `usage` of each answer, as for a Claude model. | Read from the `usage` of each answer; for a stream the gateway asks for it. |

For both:

| | |
|---|---|
| Name | `id` is the model's name without the prefix: `example-model` is sent as `system.ai.example-model`. Write a serving endpoint as it is named, `databricks-…`; a name in that form or with the prefix is always called as written. |
| Effort | Set only when the entry sets `effort`; without it the model runs at its own default. |
| Cost | A model the price table does not know shows as unpriced on the Usage page and is picked after every priced model: give it a price in `LLM_PRICE_OVERRIDES`. A family's new release that the table does not list yet is ranked at the price of the release before it. |
| Token limits | Taken from the price table's entry for the model on Databricks. Where it has none, or one that cannot be right, the session engine uses its own figures, which are small for a model it does not know: set `context` and `output` on the entry. |
| When it runs | Like every model of the list: when the [planner's route](PLANNER.md#the-route-model-and-pod-size) asks for its level and kind of work and it is the cheapest that takes them, or when a person or a descriptor names it. An entry without a `level`, like the first one above, runs only when named. |

## Available Tool

| Tool | Description |
|---|---|
| **databricks_schema**, **databricks_aggregate** | Offered when the data policy names a data workspace. See [Data workspaces](#data-workspaces) |
| **databricks_query** | Run read-only SQL against a SQL warehouse and return the rows as a table. Accepts `sql` (required — one statement or a `;`-separated read-only script), an optional `parameters` array of `{name, value, type}` bound to `:name` markers, an optional `row_limit` (default 1000, max 10000), and optional `host` / `warehouse_id` overrides that redirect this one statement to another workspace. Polls the statement to completion and walks result chunks up to `row_limit`. Mutating statements are rejected |

### Querying several workspaces

`DATABRICKS_HOST` / `DATABRICKS_WAREHOUSE_ID` are **defaults, not a hard
binding**. A single query may be redirected to another workspace by passing
`host` to `databricks_query`, which is how one report covers data that is
physically split across workspaces — most commonly one
workspace per region, each holding only that region's rows under the same
catalog name:

```json
{
  "sql": "SELECT tenant, count(*) AS events FROM analytics.silver.events GROUP BY tenant",
  "host": "https://dbc-us-5678.cloud.databricks.com",
  "row_limit": 500
}
```

Rules that make this safe and predictable:

- **The same service principal must be a member of every workspace you
  target.** There is one client ID/secret; the client-credentials grant is
  exchanged separately at each workspace's own `{host}/oidc/v1/token`, and
  tokens are cached per workspace. Grant the principal **CAN USE** on a
  warehouse and the necessary Unity Catalog grants in each one.
- **`host` alone is enough.** A warehouse ID exists inside exactly one
  workspace, so the configured default is never reused against a different
  host — a warehouse is discovered in the target workspace instead: a
  serverless one if there is one, then the smallest, then one that is running.
  The choice is cached per workspace and logged. Pass
  `warehouse_id` only to pin a specific one, and then only with its own `host`.
- **Only allow-listed workspaces are reachable.** `host` must appear in
  `DATABRICKS_ALLOWED_HOSTS` (the default host is always permitted). With
  that variable unset, every host override is rejected and the integration
  behaves exactly as before. Each entry must additionally be a bare `https`
  origin on a Databricks-owned domain — no path, query string or userinfo.
- **Readiness still tracks the default workspace only,** so an unreachable
  secondary workspace never un-advertises the tool.

The allowlist is a security boundary, not just validation: the
service-principal secret is sent as HTTP Basic auth to `{host}/oidc/v1/token`,
so an unchecked host taken from a prompt would be a credential-exfiltration
path. Keep the list to the workspaces you actually report on.

```yaml
secretValues:
  databricks-host: "https://dbc-eu-1234.cloud.databricks.com"
  databricks-warehouse-id: "1234567890abcdef"
  databricks-allowed-hosts: "https://dbc-eu-1234.cloud.databricks.com,https://dbc-us-5678.cloud.databricks.com"
```

Each query result is labelled with the workspace it ran on (rendered above
the rows), so a report fanning out across regions can attribute every result
set correctly.

### Data workspaces

Name the workspaces that hold customer data in the
[data policy](DATABASES.md#the-data-policy), with the catalogs to read there:

```yaml
databases:
  policy:
    databricks:
      workspaces:
        eu: https://dbc-eu-1234.cloud.databricks.com
        us: https://dbc-us-5678.cloud.databricks.com
      catalogs: [analytics]
```

The same service principal signs in to them, so it must be a member of each one,
with **CAN USE** on a SQL warehouse and read on the catalogs. From then on:

- `databricks_schema` lists the schemas, tables and columns of those catalogs.
- `databricks_aggregate` runs one SELECT whose every output column is an
  aggregate or a GROUP BY key. [DATABASES.md](DATABASES.md) has the rules.
- Both take `connection`, one of the names above, and belong to the integration
  id `databricks-data`. Grant it in the access policy; holding `databricks` is not
  enough.
- `databricks_query` refuses these workspaces, whatever
  `DATABRICKS_ALLOWED_HOSTS` says.

The two tools appear once a workspace has accepted the sign-in and shown a
warehouse. Until then the **Connections** page lists it under **Not connected
yet**, and the log says why. If the workspace has an IP access list, it must
admit the addresses arbetern's pods connect from.

### Parameters, not string concatenation

Always bind user-supplied values with **named parameter markers** (`:name`)
rather than concatenating them into the SQL. This avoids injection and quoting
bugs. Named parameters are preferred over `DECLARE` / `SET` variables, though a
read-only `DECLARE`/`SET` … `SELECT` script is also accepted when you genuinely
need session variables:

```json
{
  "sql": "SELECT sku_name, sum(usage_quantity) AS dbus FROM system.billing.usage WHERE usage_date >= :since GROUP BY sku_name ORDER BY dbus DESC",
  "parameters": [
    { "name": "since", "value": "2024-01-01", "type": "DATE" }
  ],
  "row_limit": 100
}
```

### AI / forecasting functions

Databricks AI SQL functions such as `ai_forecast()`, `ai_query()` and
`vector_search()` are supported when invoked inside a `SELECT` / `WITH`.
For a forecast, selecting the historical series in a CTE and passing it to
`ai_forecast()` in the outer query is usually cleaner than a multi-statement
`DECLARE` block:

```sql
WITH history AS (
  SELECT usage_date, sum(usage_quantity) AS dbus
  FROM system.billing.usage
  WHERE usage_date >= :since
  GROUP BY usage_date
)
SELECT * FROM ai_forecast(TABLE(history), horizon => 30)
```

## Example Requests

```
@Arbetern query databricks for last 30 days of DBU usage by sku from system.billing.usage
@Arbetern forecast next month's databricks spend from system.billing.usage
@Arbetern show me the columns of system.billing.usage in databricks
@Arbetern which delta tables have the worst small-file ratio
```

## Limitations

- **Read-only only.** Every statement in the request must be read-only; mutating
  statements are rejected before the warehouse is hit, whether standalone or
  inside a `WITH` / `BEGIN` block. A `;`-separated script of read-only
  statements (e.g. `DECLARE`/`SET` … `SELECT`) is allowed; it returns the result
  of the last statement.
- **Inline results.** Results are fetched inline (JSON), capped by `row_limit`
  (max 10000) and by the API's 25 MiB inline ceiling. The table handed to the
  model shows every cell in full and stops at 64 KiB, with a note saying how many
  rows were left out. Large exports should be narrowed with SQL aggregation or a
  tighter `row_limit`.
- **Cold warehouses.** A stopped SQL warehouse takes time to start; the first
  query after idle may run near the client's poll budget before returning.
