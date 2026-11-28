---
name: athena-queries
description: Use when the request needs read-only SQL on AWS Athena over the Glue catalog, such as S3-backed tables or the AWS Cost and Usage Report, or asks which Athena workgroups, databases, tables and partitions exist.
integrations: [aws]
---

# Athena queries

aws_athena_query runs read-only Trino SQL over the Glue catalog: S3-backed tables and the Cost and Usage Report.

- `workgroup` and `database` are required and nothing sets them for you. Discover them with aws_athena_catalogs (workgroups) and aws_athena_schema (databases and tables); do not guess.
- aws_athena_schema with a database and a table returns the columns and the partition keys. Read it before writing the query: it tells you which column to prune on.
- Athena charges by bytes scanned. Always filter on a partition key, name the columns you need and aggregate with GROUP BY in SQL.
- A query is cancelled after three minutes. Narrow the window rather than retrying the same statement.
- `max_rows` caps the result (default 500, maximum 5000). Aggregate rather than raising it: a truncated result silently hides rows your totals need.
- The tool takes the SQL as written. Quote literals yourself and never interpolate an unvalidated identifier.
- The guard rejects a write keyword anywhere in the statement. `SHOW CREATE TABLE`, `SET ...` and `EXPLAIN ANALYZE` are refused; rewrite into an allowed form instead of retrying.
