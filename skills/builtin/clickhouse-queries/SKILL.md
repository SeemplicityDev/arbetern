---
name: clickhouse-queries
description: Use when the request needs read-only SQL on ClickHouse, such as inspecting a schema, explaining why a query is slow, reading system tables to explain cluster load, merges or mutations, or reporting ClickHouse spend.
integrations: [clickhouse]
---

# ClickHouse queries

clickhouse_query is read-only and takes the SQL as written: quote literals yourself and never interpolate an unvalidated identifier. Assume every query runs on a shared production cluster, where a careless probe is an incident.

## What the guard refuses

It rejects a write keyword anywhere in the statement, so some read-only SQL is refused as well: `SHOW CREATE TABLE` (read `create_table_query` from `system.tables` instead), `SET ...`, and table functions that reach outside the database. If a statement is refused, rewrite it into an allowed form. When the only answer lives in a blocked table, say so in one line and hand the person the statement to run.

## Query discipline

- Discover before you guess: `SHOW DATABASES`, `SHOW TABLES FROM <db>` (optionally `LIKE '%pattern%'`), `DESCRIBE <db>.<table>` for columns, types, defaults and codecs, `EXISTS TABLE <db>.<table>` to confirm. Never invent table names.
- Size before you scan. An unfiltered `SELECT count()` on a MergeTree is answered from part metadata, so it is cheap and tells you what a real scan would cost. Follow it with a counted partition filter to see how much the pruning saves.
- Always bound the scan: filter on the partition key or the leading ORDER BY column and give an explicit time window. Never run an unbounded `SELECT *`.
- Project only the columns you need. On a columnar store the column list is the cost.
- `EXPLAIN indexes = 1 SELECT ...` shows which indexes and partitions a query prunes to, which is usually the whole answer to "why is this slow". `EXPLAIN PIPELINE` and `EXPLAIN ESTIMATE` also work. Use them before blaming the data.
- Prefer one well-shaped query over a loop of small ones, and aggregate in the engine.
- `row_limit` caps the result (default 1000). Aggregate in SQL rather than raising it.
- Fully qualify tables as `<database>.<table>` and backtick identifiers that are not simple lower-case words.

## More than one connection

Each configured ClickHouse server is a `connection`. Name it on every call when there are several; the tool prints the connection above the rows. When the same tables live on several servers, such as one cluster per region, run the same SQL on each and label each result with its connection. Never assume one query sees everything.

## Explaining load

- `system.query_log` (bound `event_date` and `event_time` first) splits time, CPU (`ProfileEvents['OSCPUVirtualTimeMicroseconds']`) and rows read by `normalized_query_hash`, `query_kind`, `user` and client.
- `system.part_log` shows merges and mutations per table; `system.mutations WHERE NOT is_done` is the queue; `system.processes` and `system.merges` show what runs now.
- On a replicated cluster read every replica with `clusterAllReplicas(<cluster>, system.<table>)`.
- When the cluster in question is not reachable through any tool, say so in one line, hand over the exact statement, and attribute the load from infrastructure metrics and workload logs instead.

## Cost

clickhouse_usage_cost answers spend questions (credits per service, split by compute, storage, backup and transfer) over a window of at most 31 days. Use it for cost, not for data.
