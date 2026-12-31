# PostgreSQL Integration

Sessions can read one or more PostgreSQL databases: inspect a schema, count and
break down records, read a few records by id, and read configuration. The model
sees schemas and aggregates, not rows; what each tool may return is in
[DATABASES.md](DATABASES.md).

The integration is **read-only**, enforced in four layers:

1. **A guard** parses every statement with PostgreSQL's own parser and refuses
   anything but one SELECT within the rules of the tool that sent it (see
   [DATABASES.md](DATABASES.md#every-statement)).
2. **One statement per call, on the wire.** The statement goes over the
   extended query protocol, which refuses a second statement, so nothing in it
   can commit or leave the transaction.
3. **A read-only transaction that is always rolled back.** Every session also
   starts with `default_transaction_read_only = on`, a 10-second
   `statement_timeout` and a 5-second `lock_timeout`, whatever the connection
   URL says.
4. **A role that can only read.** This is the real boundary; the layers above
   keep a mistake from reaching it. See [A read-only role](#a-read-only-role).

## Access

Each kind of read is its own integration id: `postgres` (schema and
aggregates), `postgres-lookup` (rows by id) and `postgres-config`
(configuration rows). A person reaches a tool when the access policy lists
them under that id's `read`, and a service principal when the id is in its
`read` list. Every query runs as the role in its connection URL, so the policy
decides who may ask and the role's grants decide what can be read. See
[ACCESS.md](ACCESS.md).

## Tools

| Tool | Integration id | Description |
|---|---|---|
| `postgres_schema` | `postgres` | With no `schema`, the schemas and their table counts; with a `schema`, its tables and views with row estimates; with a `table` too, its columns, and whether each is in the primary key or leads an index |
| `postgres_aggregate` | `postgres` | One SELECT whose every output column is an aggregate or a GROUP BY key. Takes `sql` and `row_limit` (1-1000, default 200) |
| `postgres_lookup` | `postgres-lookup` | At most 20 rows by id, text masked, within an hourly row budget per person. Offered when `DATABASE_MASKING_KEY` is set |
| `postgres_config` | `postgres-config` | Rows of the configuration tables the data policy names, with secrets inside values masked. Offered when the policy names tables and the masking key is set |

Every tool takes `connection`, which names the database and is required when
more than one is configured. Values come back in PostgreSQL's text form, SQL
`NULL` as `NULL`, with newlines and tabs escaped. A value longer than 4 KB is
cut with `…`, and a result stops at its row cap or 1 MB of values, whichever
comes first, and says so.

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
  picks a database by that name, and the **Connections** page lists them.
- An invalid URL disables the integration with a startup log line that gives
  its position in the list, never its text.

Connections open on first use, at most four per database. Each database is
probed in the background until it answers, and the tool is offered once any of
them has; the **Connections** page names any that have not answered yet.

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

```

Grant no other predefined role. The tools refuse server state, so the role
needs no `pg_read_all_stats`, and none of `pg_signal_backend`,
`pg_read_server_files` or `pg_execute_server_program`.

## Helm

Set the key in `secretValues` (see [`helm/values.yaml`](../helm/values.yaml)):

```yaml
secretValues:
  postgres-dsns: "postgres://…,postgres://…"
```

The chart sets `POSTGRES_DSNS` only when the key is present. Lookups and
configuration reads also need `database-masking-key` in `secretValues` and,
for configuration reads, the tables in `databases.policy`; see
[DATABASES.md](DATABASES.md).

## Attribution

Every call sets `application_name` to `arbetern:<session>:<tool>` for its
transaction and stamps `/* arbetern session=… tool=… */` on the statement, so
`pg_stat_activity` and the server log tell arbetern's sessions apart:

```sql
SELECT pid, state, query_start, application_name FROM pg_stat_activity WHERE application_name LIKE 'arbetern:%';
```

## Limits

- One statement per call, without bind parameters, within the rules in
  [DATABASES.md](DATABASES.md#every-statement).
- A statement is cancelled after 10 seconds, or after 5 seconds waiting for a
  lock.
- An error comes back as its condition name and SQLSTATE only: a message can
  quote the data a statement read.
