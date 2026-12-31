# Databases: what the PostgreSQL, ClickHouse and Databricks tools return

The model sees a database's schema and aggregates, not its rows. A few rows by
id come back with identifying text masked, configuration rows come only from
tables the deployment names, and ClickHouse's slow statements come back with
every literal removed. Nothing hands a table back in bulk.

Connections, users and networking are in [POSTGRES.md](POSTGRES.md),
[CLICKHOUSE.md](CLICKHOUSE.md) and [DATABRICKS.md](DATABRICKS.md). This page
covers what a call may read and return.

For Databricks it covers only the workspaces the
[data policy](#the-data-policy) names. In any other, `databricks_query` returns
rows as they are, so name every workspace that holds customer data.

## Capabilities

Each kind of read is its own integration id in the access policy, so a person
holds only the reads they need. See [ACCESS.md](ACCESS.md).

| Integration id | Tools | What comes back |
|---|---|---|
| `postgres` | `postgres_schema`, `postgres_aggregate` | Schemas, tables with row estimates, columns, and aggregates |
| `postgres-lookup` | `postgres_lookup` | At most 20 rows by id per call, text masked, within an hourly budget per person |
| `postgres-config` | `postgres_config` | Rows of the configuration tables the data policy names, with secrets inside values masked |
| `clickhouse` | `clickhouse_schema`, `clickhouse_aggregate`, `clickhouse_usage_cost` | Databases, tables with row counts and keys, columns, aggregates, and Cloud spend |
| `clickhouse-lookup` | `clickhouse_lookup` | At most 20 rows by id per call, values masked, within the same budget |
| `clickhouse-diagnose` | `clickhouse_slow_queries`, `clickhouse_estimate` | The shape and cost of one database's slowest statements, and how much a SELECT would read |
| `databricks-data` | `databricks_schema`, `databricks_aggregate` | Schemas, tables, columns with their partition and clustering keys, and aggregates of the data workspaces |

The **Connections** page lists the capabilities under their database. A
capability inherits its database's sensitive flag: marking `postgres`
sensitive covers `postgres-lookup` and `postgres-config` too. See
[SENSITIVE.md](SENSITIVE.md). It inherits nothing else: `databricks`, the grant
for `databricks_query`, does not include `databricks-data`.

## Every statement

Statements are parsed before anything is sent: PostgreSQL's with the parser
PostgreSQL itself uses (libpg_query), ClickHouse's with a ClickHouse SQL
parser, and Databricks' with PostgreSQL's parser, so they are written in the
SQL the two share. A statement is refused unless all of the following hold.

- It is exactly one SELECT.
- It writes nothing, not even inside WITH, and locks no rows.
- PostgreSQL: it reads no server state (`pg_catalog`, `pg_toast`, any `pg_*`
  relation such as `pg_stat_activity` or `pg_locks`).
- PostgreSQL: it calls nothing that escapes a read-only transaction. That covers
  files and large objects, `dblink`, advisory locks, `pg_sleep`, `set_config`,
  `current_setting`, `pg_terminate_backend`, statistics resets, and the
  `query_to_xml` family, which runs SQL passed as text.
- ClickHouse: it names every table as `<database>.<table>` and reads neither
  `system` nor `information_schema`.
- ClickHouse: it calls no table function, no dictionary, and nothing that waits,
  reads files or URLs, or reveals settings, roles or HTTP headers.
- ClickHouse: it carries no SETTINGS or FORMAT clause.
- PostgreSQL and ClickHouse: it reads at most one tenant, which is one schema or
  one database, besides those the data policy marks shared.
- Databricks: it names every table as `<catalog>.<schema>.<table>`, in a catalog
  the data policy lists, and does not read `information_schema`.
- Databricks: it calls no table function but `explode` and `inline`, no
  user-defined function, and nothing that reaches files, networks, models,
  secrets or code.
- Databricks: it has no backslash, backtick, double quote or non-ASCII space.
  Databricks reads these differently from the parser, so what was checked would
  not be what runs.

On top of that, each tool has its own rule:

- **Aggregate**: every output column is an aggregate or a GROUP BY key. These
  are refused:
  - `*`;
  - plain columns;
  - window functions;
  - subqueries in the select list;
  - aggregates that return their inputs: `string_agg`, `array_agg`, `json_agg`,
    `xmlagg`, `ARRAY(subquery)`, `groupArray*`, `groupUniqArray`, `topK`,
    `*Map`, every `-State`, `collect_list`, `collect_set` and `approx_top_k`.
    These are refused anywhere in the statement;
  - in Databricks, `*` inside any function but `count(*)`: `struct(*)` is a
    whole row.

  A function the guard does not know as an aggregate covers no column.
- **Lookup**: one plain SELECT. Its first FROM table is filtered at the top of
  WHERE (or PREWHERE) by `<id column> = <literal>` or `IN (<at most 20
  literals>)`. Other tables join on equal columns. These are refused:
  - `*` and whole-row references;
  - CTEs, set operations and subqueries;
  - aggregates and window functions;
  - GROUP BY, OFFSET, ARRAY JOIN, SAMPLE and LIMIT BY.

  Id columns are `id` and `*_id` unless the data policy says otherwise.
- **Config**: every table is a configuration table the data policy names,
  schema-qualified, read by named columns. Its denied columns may not be named
  anywhere, not even in WHERE.

This limits the shape of a result, not which values it can show: a GROUP BY on
a column returns that column's distinct values. The guard is not the only
boundary. The database user, the read-only session, the limits below and the
masking all hold on their own.

## At run time

**PostgreSQL**
- Each call runs in a read-only transaction that is always rolled back.
- Every session has `statement_timeout = 10s` and `lock_timeout = 5s`; the
  databases may be writers.
- The statement goes over the extended protocol, which refuses a second
  statement.
- It is wrapped as `SELECT * FROM (<statement>) LIMIT <n+1>`, so the server
  stops at the row cap.
- Before a lookup runs, `EXPLAIN` must expect at most 20 rows. It must also show
  no sequential scan of a table with more than 10,000 rows, or of unknown size.
- A 21st row fails the lookup.

**ClickHouse**
- Every statement carries its settings, with `readonly=1` last, so neither the
  statement nor a setting after it can change a limit.
- `max_execution_time` is 20 s and `max_memory_usage` is 4 GB.
- `max_rows_to_read` is 2 billion, or 1 million for a lookup. ClickHouse has no
  planner estimate, so a lookup the sorting key can't narrow fails rather than
  scanning the table.
- `max_result_bytes` is 4 MB, with overflow set to throw.
- `wait_end_of_query=1`, so an error is never half a result.

**Databricks**
- The statement is wrapped as `SELECT * FROM (<statement>) LIMIT <n+1>`, so the
  warehouse stops at the row cap.
- It is cancelled when it has not finished after 4 minutes, or when the caller
  gives up.
- A table can hold every tenant's rows, and nothing here separates them. The
  statement has to filter by the column that names the tenant.
- There is no read-only session behind the check, so the service principal's
  grants are the last boundary. Give it `USE CATALOG`, `USE SCHEMA` and `SELECT`
  on the listed catalogs, and nothing that writes.

**Attribution.** Every statement is attributed to arbetern's session and the
tool that sent it:
- PostgreSQL sets `application_name` to `arbetern:<session>:<tool>` and stamps
  `/* arbetern session=… tool=… */` on the statement.
- ClickHouse sets `log_comment` to `arbetern session=… tool=…`.
- Databricks gets the same stamp as PostgreSQL, which its query history keeps.

**Errors.** Messages can quote the data a statement read, so an error comes back
as its name only, such as `undefined_column (SQLSTATE 42703)`,
`TIMEOUT_EXCEEDED (code 159)` or `TABLE_OR_VIEW_NOT_FOUND`. A refusal says which
rule it broke and how to rewrite the statement.

## Masking

`DATABASE_MASKING_KEY` must be at least 32 random bytes. A masked value becomes
`m:` and the first 16 hex characters of its HMAC-SHA256 under that key.

- **Stable hashes.** One key gives equal values equal hashes, so joins and
  distinct counts still work. Keep the key stable.
- **Lookups.** Booleans, numbers, dates, times and UUIDs, and arrays of those,
  come back as they are. Other values are masked, unless the column name matches
  a safe-text pattern: enum-like labels such as `status`, `type`, `category`,
  `*_status` or `is_*`.
- **Configuration rows.** Emails, JWTs, AWS access keys, bearer tokens, private
  keys and IPv4 addresses are masked wherever they appear in a value.
- **Without the key.** If the key is not set, neither lookups nor configuration
  reads are offered.

Masking matches by name and pattern, so it is a best effort: a value in a column
with an unexpected name can get through.

## Lookup budget

Each person may look up `lookup.rows_per_hour` rows (200 by default) over a
sliding hour, whichever replica serves them.

- **Reserve and settle.** A call reserves 20 rows before it reads anything and
  gives back what it did not use.
- **Where the counters live.** The state bucket keeps one small counter per
  person per hour, under `budgets/lookup-rows/`, keyed by a hash of the caller.
- **What the counters hold.** Counts only, never a value.
- **Unattended runs.** A workflow is budgeted under its own name.

## Audit

Every call leaves one log line of the `db-audit` component, and never the statement's text or any value. `duration` is in nanoseconds:

```json
{"time":"2026-01-12T09:14:03.118Z","level":"INFO","msg":"database tool call","component":"db-audit","tool":"postgres_lookup","caller":"U01234","session":"8f3c…","connection":"app","fingerprint":"3f6a…","decision":"ok","rows":2,"bytes":118,"duration":41000000}
```

**Decisions**
- `ok`
- `refused:<rule>`: one of `sql_refused`, `not_aggregate`, `not_lookup`,
  `not_config` or `budget`.
- `error:<name>` and `error:unreachable`. An unreachable connection's network
  error is logged on its own line.

**Fingerprints**
- PostgreSQL and Databricks use libpg_query's fingerprint, which ignores literal
  values.
- ClickHouse uses a hash of the statement.

## The data policy

Helm's `databases.policy` is rendered into `DATABASE_POLICY` as JSON. Every
list extends arbetern's defaults and never replaces them. Tenant layouts,
configuration tables and column conventions belong to the deployment, so they
live in its values, never in this repository.

| Field | Meaning |
|---|---|
| `shared_schemas` | PostgreSQL schemas that hold no single tenant's data. `public` and `information_schema` always count |
| `shared_databases` | ClickHouse databases that hold no single tenant's data |
| `id_column` | The column names a lookup may filter by, as a regular expression. Default `id\|.+_id` |
| `lookup.rows_per_hour` | Rows each person may look up per hour. Default 200 |
| `lookup.safe_text` | More whole-name patterns of text columns a lookup shows unmasked |
| `masking.columns` | More name patterns whose whole value is masked |
| `masking.values` | More named patterns masked inside any text |
| `masking.keep` | Names a column pattern would match that hold nothing personal |
| `config.tenant` | Configuration tables found in each tenant schema |
| `config.shared` | `schema.table` configuration tables outside the tenant schemas |
| `config.denied_columns` | Per table, column patterns no configuration read may name |
| `diagnose.companion_database_prefixes` | Databases a tenant's statements may read beside its own, for `clickhouse_slow_queries` |
| `databricks.workspaces` | Databricks workspaces that hold data, by the connection name the tools use: `{eu: https://…}`. Only `databricks_schema` and `databricks_aggregate` read them; `databricks_query` is refused there, even if `DATABRICKS_ALLOWED_HOSTS` lists the workspace |
| `databricks.catalogs` | The Unity Catalog catalogs those two tools read. Required with `databricks.workspaces` |

An invalid document, a pattern that does not compile, or a workspace URL that is
not one stops arbetern at startup with a log line naming the field.

## Database users

- **PostgreSQL**: a role that can only read the tenant schemas. It needs no
  statistics role, because server state is refused. See
  [POSTGRES.md](POSTGRES.md#a-read-only-role).
- **ClickHouse**: a user with SELECT on the tenant databases. The schema tool
  reads `system.databases`, `system.tables` and `system.columns`, which show
  only what the user is granted. `clickhouse_slow_queries` also needs `SELECT
  ON system.query_log`; without it, it returns `ACCESS_DENIED`. See
  [CLICKHOUSE.md](CLICKHOUSE.md#set-up-a-read-only-database-user).

## Not covered

- Rows are never exported, masked, to a session's sandbox; a lookup is the only
  way to see records.
- Every call uses the connection's own database user, not a temporary user per
  person.
