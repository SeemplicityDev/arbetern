---
name: databricks-sql
description: Use when the request needs read-only SQL on a Databricks SQL warehouse, such as Unity Catalog tables, Delta table details, job history, DBU usage, billing or a spend forecast from system tables.
integrations: [databricks]
---

# Databricks SQL

databricks_query runs read-only SQL on the configured SQL warehouse, over Unity Catalog tables and the Databricks system tables.

## What is allowed

- Read-only statements only: SELECT, WITH, SHOW, DESCRIBE, EXPLAIN, VALUES, plus DECLARE/SET/USE for session setup. Mutations (INSERT, UPDATE, DELETE, MERGE, CREATE, DROP, ALTER, TRUNCATE, GRANT) are rejected, standalone or hidden inside a WITH or BEGIN block.
- The guard rejects a write keyword anywhere in the statement, so `SHOW CREATE TABLE` is refused too. If a statement is refused, rewrite it into an allowed form; do not retry the same shape and do not report it as an outage.
- A script of several `;`-separated read-only statements is allowed (DECLARE or SET, then a final SELECT). The warehouse returns the result of the last statement.

## Writing the query

- Do not guess at the schema. Discover with `SHOW CATALOGS`, `SHOW SCHEMAS IN <catalog>`, `SHOW TABLES IN <catalog>.<schema>` and `DESCRIBE`, unless the request already supplies the SQL. Fully qualify tables as `<catalog>.<schema>.<table>`.
- Size before you scan: `DESCRIBE DETAIL <table>` gives file count, size and partition columns, the cheapest way to spot a small-file problem or a poor partition choice. `DESCRIBE HISTORY` shows what wrote to a table and when.
- Bound the scan: filter on the partition column with an explicit time window, name only the columns you need, and aggregate in SQL instead of pulling rows back.
- Parameterise, do not concatenate. Put a named marker `:name` in the SQL and pass the value in `parameters` (`[{"name":"since","value":"2026-01-01","type":"DATE"}]`).
- `system.billing.usage` answers DBU and cost questions; the query history and job tables answer "what is slow" and "what failed".
- AI functions such as `ai_forecast()`, `ai_query()` and `vector_search()` work inside a SELECT or WITH. For a spend forecast, select the history in a CTE and pass it to `ai_forecast()`: `WITH history AS (SELECT usage_date, sum(usage_quantity) ... WHERE usage_date >= :since GROUP BY usage_date) SELECT * FROM ai_forecast(TABLE(history), horizon => 30)`.
- `row_limit` caps the result (default 1000, maximum 10000). Aggregate rather than raising it: a truncated result silently hides rows your totals need.

## More than one workspace

- The query runs on the default workspace unless you pass `host`, a workspace URL. Only approved workspaces are accepted; an unknown host is rejected with the list of permitted ones.
- When the data is split across several workspaces that each hold their own slice under the same catalog name, run the same SQL once per workspace and label each result with the workspace it came from. The tool prints the workspace above the rows. Never assume one query sees everything.
- Leave `warehouse_id` off. A warehouse in the target workspace is chosen for you, and an id from one workspace does not exist in another.
- A workspace that holds customer data is refused with the connection to use instead. Read it with `databricks_schema` and `databricks_aggregate`, which return its schema and aggregates and never its rows. Without those tools you may not read it: say so.

## Large results

When a result is wide or long and the answer goes to Slack, post it with upload_snippet and summarise the key numbers in one to three lines.
