# PostgreSQL Integration

Sessions can run read-only SQL on one or more PostgreSQL databases: inspect a
schema, answer a data question, or explain a slow query, a lock or table bloat
from the statistics views.

The integration is **read-only**, enforced in four layers:

1. **A guard** refuses anything but one statement that starts with `SELECT`,
   `WITH`, `VALUES`, `TABLE`, `SHOW` or `EXPLAIN`, a write keyword anywhere in
   it, and functions whose effects a transaction does not contain (see
   [Limits](#limits)).
2. **One statement per call, on the wire.** The statement goes over the
   extended query protocol, which refuses a second statement, so nothing in it
   can commit or leave the transaction.
3. **A read-only transaction that is always rolled back.** Every session also
   starts with `default_transaction_read_only = on`, a 60-second
   `statement_timeout` and a 10-second `lock_timeout`, whatever the connection
   URL says.
4. **A role that can only read.** This is the real boundary; the layers above
   keep a mistake from reaching it. See [A read-only role](#a-read-only-role).

## Access

The integration id is `postgres`. `postgres_query` is a read: a person reaches
it when the access policy lists them under `integrations.postgres.read`, and a
service principal when `postgres` is in its `read` list. Every query runs as the
role in its connection URL, so the policy decides who may ask and the role's
grants decide what can be read. See [ACCESS.md](ACCESS.md).

## Tool

| Tool | Description |
|---|---|
| `postgres_query` | Runs one read-only statement and returns the rows as a table. Takes `sql`, `connection` (the database to query, required when more than one is configured) and `row_limit` (1-10000, default 1000) |

Values come back in PostgreSQL's own text form, SQL `NULL` as `NULL`, with
newlines and tabs escaped. A value longer than 4 KB is cut with `…`, and a
result stops at `row_limit` rows or 1 MB of values, whichever comes first, and
says so. A `SELECT`, `WITH`, `VALUES` or `TABLE` statement is read through a
cursor, so the server stops at the row limit instead of sending every row.

## Connections

`POSTGRES_DSNS` holds one `postgres://` (or `postgresql://`) URL per database,
separated by commas:

```
postgres://<user>:<password>@<host>:5432/<database>?sslmode=require,postgres://<user>:<password>@<other-host>:5432/<database>?sslmode=require
```

- Every URL names a database. Any libpq URL parameter works, such as `sslmode`,
  `sslrootcert`, `connect_timeout` or a host list. Only a comma followed by
  `postgres://` or `postgresql://` starts the next URL, so a comma inside a URL
  stays where it is.
- Percent-encode special characters in the user name and password (`@` as
  `%40`, `:` as `%3A`, `/` as `%2F`, `,` as `%2C`).
- A connection is named after its database, such as `app`. When two share a
  database name, both are named `host/database` instead, with the port when it
  is not 5432. Two URLs for the same host and database are refused. The model
  picks a database by that name, and the Integrations page lists them.
- An invalid URL disables the integration with a startup log line that gives
  its position in the list, never its text.

Connections open on first use, at most four per database. Each database is
probed in the background until it answers, and the tool is offered once any of
them has; the Integrations page names any that have not answered yet.

The databases must be reachable from arbetern's server pods, which open the
connections; private addresses are fine.

## A read-only role

```sql
CREATE ROLE arbetern_ro LOGIN PASSWORD 'REPLACE';
ALTER ROLE arbetern_ro SET default_transaction_read_only = on;
GRANT CONNECT ON DATABASE app TO arbetern_ro;

-- Every table, view and sequence (PostgreSQL 14 and later):
GRANT pg_read_all_data TO arbetern_ro;
-- Or schema by schema:
-- GRANT USAGE ON SCHEMA public TO arbetern_ro;
-- GRANT SELECT ON ALL TABLES IN SCHEMA public TO arbetern_ro;
-- ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO arbetern_ro;

-- Optional: pg_stat_statements and the query text of other roles' sessions.
GRANT pg_read_all_stats TO arbetern_ro;
```

Grant no other predefined role, and none of `pg_signal_backend`,
`pg_read_server_files` or `pg_execute_server_program`.

## Helm

Set the key in `secretValues` (see [`helm/values.yaml`](../helm/values.yaml)):

```yaml
secretValues:
  postgres-dsns: "postgres://…,postgres://…"
```

The chart sets `POSTGRES_DSNS` only when the key is present.

## Attribution

Sessions connect with `application_name = arbetern` unless the URL sets
another, so `pg_stat_activity` and the server log show which queries came from
arbetern:

```sql
SELECT pid, state, query_start, query FROM pg_stat_activity WHERE application_name = 'arbetern';
```

## Limits

- One statement per call, without bind parameters. Writes, DDL, `SET`,
  transaction control and `SELECT … INTO` are refused.
- The guard refuses a write keyword anywhere outside quotes, so double-quote a
  column whose name is one, such as `"update"`.
- These functions are refused because a read-only transaction does not stop
  them: `pg_terminate_backend`, `pg_cancel_backend`, `set_config`, advisory
  locks, `pg_notify`, `dblink`, large objects (`lo_*`), server files
  (`pg_read_file`, `pg_ls_*`, `pg_stat_file`), replication slots and origins,
  statistics resets, `pg_reload_conf`, and `query_to_xml` / `cursor_to_xml`,
  which run SQL passed as text. Unicode-escaped identifiers (`U&"…"`) are
  refused too.
- A statement is cancelled after 60 seconds, or after 10 seconds waiting for a
  lock.
