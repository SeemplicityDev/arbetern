package clickhouse

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const catalogLimit = 2000

// Databases lists the databases the user can see, server state left out.
func (c *Client) Databases(ctx context.Context, connection string, call Call) (*Result, error) {
	return c.Run(ctx, connection, call,
		"SELECT name FROM system.databases WHERE lower(name) NOT IN ('system', 'information_schema') ORDER BY name",
		catalogLimit, DefaultLimits, nil)
}

// Tables lists a database's tables with ClickHouse's own row and byte counts and their keys.
func (c *Client) Tables(ctx context.Context, connection string, call Call, database string) (*Result, error) {
	return c.Run(ctx, connection, call,
		"SELECT name, engine, total_rows, total_bytes, sorting_key, partition_key FROM system.tables "+
			"WHERE database = {database:String} AND NOT is_temporary ORDER BY name",
		catalogLimit, DefaultLimits, map[string]string{"database": database})
}

// Columns describes a table's columns and their key roles, without defaults, which can be literal values.
func (c *Client) Columns(ctx context.Context, connection string, call Call, database, table string) (*Result, error) {
	return c.Run(ctx, connection, call,
		"SELECT name, type, is_in_sorting_key, is_in_primary_key, is_in_partition_key FROM system.columns "+
			"WHERE database = {database:String} AND table = {table:String} ORDER BY position",
		catalogLimit, DefaultLimits, map[string]string{"database": database, "table": table})
}

// SlowQuery selects the slowest statements over one database.
type SlowQuery struct {
	Database      string
	Hours         int
	MinDurationMS int
	Limit         int
	FailedOnly    bool
	Client        string
	// Companions are prefixes of databases a tenant's statements may read beside its own.
	Companions []string
}

// ShapeChars is how much of a statement's shape SlowQueries returns.
const ShapeChars = 6000

// SlowQueries reads system.query_log through one fixed statement: shapes without literals, errors by name, one tenant, none of arbetern's.
func (c *Client) SlowQueries(ctx context.Context, connection string, call Call, q SlowQuery) (*Result, error) {
	params := map[string]string{"database": q.Database}
	var where strings.Builder
	for i, p := range q.Companions {
		name := "companion" + strconv.Itoa(i)
		params[name] = p
		fmt.Fprintf(&where, " OR startsWith(d, {%s:String})", name)
	}
	companions := where.String()
	where.Reset()
	if q.FailedOnly {
		where.WriteString(" AND exception_code != 0")
	}
	if q.Client != "" {
		params["client"] = q.Client
		where.WriteString(" AND startsWith(http_user_agent, {client:String})")
	}
	stmt := fmt.Sprintf(`SELECT hostName() AS host, event_time, query_duration_ms, read_rows, read_bytes, memory_usage, result_rows,
  round(ProfileEvents['OSCPUVirtualTimeMicroseconds'] / 1e6, 1) AS cpu_seconds,
  if(exception_code = 0, '', errorCodeToName(exception_code)) AS error,
  splitByChar(' ', http_user_agent)[1] AS client,
  arrayStringConcat(arraySort(arrayDistinct(arrayMap(t -> splitByChar('.', t)[-1], tables))), ',') AS tables,
  toString(normalized_query_hash) AS shape_id,
  substring(normalizeQuery(query), 1, %d) AS query_shape,
  length(normalizeQuery(query)) AS shape_chars,
  (SELECT min(event_time) FROM system.query_log) AS log_starts
FROM system.query_log
WHERE event_date >= toDate(now() - INTERVAL %d HOUR) AND event_time >= now() - INTERVAL %d HOUR
  AND is_initial_query AND type != 'QueryStart' AND query_kind = 'Select'
  AND has(databases, {database:String})
  AND arrayAll(d -> d = {database:String}%s, databases)
  AND query_duration_ms >= %d AND NOT startsWith(log_comment, %s)%s
ORDER BY query_duration_ms DESC
LIMIT %d`,
		ShapeChars, q.Hours, q.Hours, companions, q.MinDurationMS, quote(CommentPrefix), where.String(), q.Limit)
	return c.Run(ctx, connection, call, stmt, 0, DefaultLimits, params)
}

// Estimate runs EXPLAIN ESTIMATE on a guarded stmt: the parts, rows and marks per table it would read.
func (c *Client) Estimate(ctx context.Context, connection string, call Call, stmt string) (*Result, error) {
	return c.Run(ctx, connection, call, "EXPLAIN ESTIMATE "+stmt, 0, DefaultLimits, nil)
}

func quote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}
