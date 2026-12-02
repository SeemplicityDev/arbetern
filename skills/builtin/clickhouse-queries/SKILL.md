---
name: clickhouse-queries
description: Use when the request needs data from ClickHouse, such as inspecting a schema, counting or breaking down records, reading a few records by id, explaining why a query is slow, or reporting ClickHouse spend.
integrations: [clickhouse]
---

# ClickHouse queries

The ClickHouse tools never hand back a table's rows in bulk. Each answers one kind of question, and a person may hold some and not others. Assume every query runs on a shared production cluster, where a careless probe is an incident. The server stops a statement after 20 seconds, and nothing a statement says can lift a limit.

## Pick the tool

- **clickhouse_schema** shows databases, then a database's tables with row counts and sorting keys, then a table's columns with which ones are in the sorting or primary key. Start here. Never invent table names.
- **clickhouse_aggregate** answers counts, sums, distributions and trends. Every output column must be an aggregate (`count()`, `sum`, `uniqExact`, `quantile(0.9)(x)`, `countIf`, …) or a GROUP BY key.
- **clickhouse_lookup** reads a few rows by id: at most 20 per call, and a limited number per person per hour. Values other than numbers, dates, UUIDs and enum-like labels come back masked as `m:<hash>`, and equal values hash alike.
- **clickhouse_estimate** shows how many parts, rows and marks a SELECT would read, without reading. Compare two versions of a filter with it.
- **clickhouse_slow_queries** lists the slowest statements that read one database, with their shape (every literal a `?`), cost and error name. Use it to explain why a page or job is slow.
- **clickhouse_usage_cost** answers spend questions over at most 31 days. Use it for cost, not for data.

## Rules every statement follows

- One SELECT. Name every table as `<database>.<table>`. Read one tenant database at a time.
- No `system` or `information_schema`, no table functions (`url`, `s3`, `remote`, `merge`, `numbers`, …), no dictionaries, and no SETTINGS or FORMAT clause.
- Aggregates must not return their inputs: `groupArray*`, `groupUniqArray`, `topK`, `*Map` and every `-State` are refused, and so are window functions and subqueries in the select list.
- A lookup filters its first table by `<id column> = <value>` or `IN (<values>)` in WHERE or PREWHERE, joins others on equal columns, and names its columns. It may read at most a million rows, so filter on the sorting key.

When a statement is refused, the error says which rule and how to rewrite it. If the answer truly needs a refused shape, say so in one line and hand the person the statement to run with their own access.

## Query discipline

- Size before you scan: clickhouse_schema shows row counts for free, and clickhouse_estimate shows what a filter prunes.
- Bound every scan by the partition key or the leading sorting-key column, with an explicit time window.
- Prefer one well-shaped aggregate over a loop of small ones.

## More than one connection

Each configured ClickHouse server is a `connection`. Name it on every call when there are several. When the same tables live on several servers, such as one cluster per region, run the same SQL on each and label each result with its connection. Each replica keeps its own query log, so call clickhouse_slow_queries again to sample another.
