---
name: postgres-queries
description: Use when the request needs data from PostgreSQL, such as inspecting a schema, counting or breaking down records, reading a few records by id, or reading configuration.
integrations: [postgres]
---

# PostgreSQL queries

The PostgreSQL tools never hand back a table's rows in bulk. Each answers one kind of question, and a person may hold some and not others. Assume every database is a production primary, where a careless scan competes with real traffic: every statement runs read-only and is cancelled after 10 seconds.

## Pick the tool

- **postgres_schema** shows schemas, then a schema's tables with row estimates, then a table's columns with which ones are in the primary key or lead an index. Start here. Never invent table or column names.
- **postgres_aggregate** answers counts, sums, distributions and trends. Every output column must be an aggregate (`count`, `sum`, `avg`, `min`, `max`, `percentile_cont`, …) or a GROUP BY key.
- **postgres_lookup** reads a few rows by id: at most 20 per call, and a limited number per person per hour. Text that is not an enum-like label comes back masked as `m:<hash>`, and equal values hash alike, so you can still compare and join on it.
- **postgres_config** reads configuration tables only, by named columns, with secrets inside values masked.

## Rules every statement follows

- One SELECT. Name tables as `<schema>.<table>`. Read one tenant schema at a time, plus shared schemas.
- No server state (`pg_stat_*`, `pg_catalog`, locks, settings), no file, large-object or dblink access, and no `query_to_xml` and the like.
- Aggregates must not return their inputs: `string_agg`, `array_agg`, `json_agg` and `xmlagg` are refused, and so are window functions and subqueries in the select list.
- A lookup filters its first table by `<id column> = <value>` or `IN (<values>)` at the top of WHERE, joins others on equal columns, and names its columns. The planner must expect at most 20 rows and no full read of a large table, so filter by a column that leads an index.

When a statement is refused, the error says which rule and how to rewrite it. If the answer truly needs a refused shape, say so in one line and hand the person the statement to run with their own access.

## Explaining load

The statistics views are server state and are refused. For slow statements, locks and load, use the Datadog database tools (`datadog_dbm_top_queries`, `datadog_dbm_samples`) instead.

## More than one database

Each configured database is a `connection`. Name it on every call when there are several. When the same tables live in several databases, run the same SQL on each and label each result with its database.

## Large results

When a result is wide or long and the answer goes to Slack, post it with upload_snippet and summarise the key numbers in one to three lines.
