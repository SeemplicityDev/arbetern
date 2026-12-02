---
name: postgres-queries
description: Use when the request needs read-only SQL on PostgreSQL, such as inspecting a schema, answering a data question, or explaining a slow query, lock waits or table bloat from the statistics views.
integrations: [postgres]
---

# PostgreSQL queries

postgres_query runs one read-only statement in a read-only transaction that is always rolled back. Assume every database is a production primary, where a careless scan competes with real traffic.

## What the guard refuses

More than one statement per call, a write keyword anywhere outside quotes (double-quote a column whose name is one), `SET`, transaction control, and functions with effects outside the transaction: `pg_terminate_backend`, `pg_cancel_backend`, `set_config`, advisory locks, `pg_notify`, `dblink`, `lo_*`, server file access such as `pg_read_file`, statistics resets and `query_to_xml`. If a statement is refused, rewrite it into an allowed form. When the only answer needs a refused statement, say so in one line and hand the person the statement to run.

## Query discipline

- Discover before you guess: `information_schema.tables` and `information_schema.columns` for tables and columns, `pg_indexes` for indexes. Never invent table or column names.
- Size before you scan: `pg_class.reltuples` estimates the row count for free and `pg_total_relation_size('<schema>.<table>')` gives the size. Do not `count(*)` a large table to find out.
- Always bound the scan: filter on an indexed column, give an explicit time window, and name only the columns you need. Never run an unbounded `SELECT *`.
- Aggregate in SQL instead of pulling rows back. `row_limit` caps the result (default 1000, maximum 10000), and a truncated result hides rows your totals need.
- `EXPLAIN` shows the plan without running the query. `EXPLAIN (ANALYZE, BUFFERS)` runs it, so use it only on a query you would run anyway. Every statement is cancelled after 60 seconds.
- Schema-qualify tables as `<schema>.<table>` and double-quote mixed-case identifiers.

## Explaining load

- `pg_stat_activity` shows what runs now (`state`, `wait_event`, `query_start`, `query`); `pg_blocking_pids(pid)` shows who blocks whom.
- `pg_stat_statements`, where the extension is installed, ranks statements by `total_exec_time`, `calls` and `mean_exec_time`.
- `pg_stat_user_tables` compares sequential and index scans and shows dead tuples next to the last autovacuum, the usual answer to "why is this table slow or bloated"; `pg_stat_user_indexes` shows indexes nothing uses.

## More than one database

- Each configured database is a `connection`. Name it on every call when there are several; the tool prints the database above the rows.
- When the same tables live in several databases, run the same SQL on each and label each result with its database. Never assume one query sees everything.

## Large results

When a result is wide or long and the answer goes to Slack, post it with upload_snippet and summarise the key numbers in one to three lines.
