package postgres

import "context"

const catalogLimit = 2000

// Schemas lists the schemas a role can see with how many tables each holds, server and catalog schemas left out.
func (c *Client) Schemas(ctx context.Context, connection string, call Call) (*Result, error) {
	return c.Query(ctx, connection, call, `SELECT n.nspname AS schema, count(cl.oid) AS tables
FROM pg_namespace n LEFT JOIN pg_class cl ON cl.relnamespace = n.oid AND cl.relkind IN ('r', 'p', 'v', 'm', 'f')
WHERE n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast') AND n.nspname NOT LIKE 'pg\_temp\_%'
  AND n.nspname NOT LIKE 'pg\_toast\_temp\_%'
GROUP BY 1 ORDER BY 1`, catalogLimit)
}

// Tables lists a schema's tables and views with the planner's row estimate, never a full count.
func (c *Client) Tables(ctx context.Context, connection string, call Call, schema string) (*Result, error) {
	return c.Query(ctx, connection, call, `SELECT cl.relname AS table,
  CASE cl.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'partitioned table' WHEN 'v' THEN 'view'
    WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' END AS kind,
  CASE WHEN cl.reltuples < 0 THEN NULL ELSE cl.reltuples::bigint END AS estimated_rows
FROM pg_class cl JOIN pg_namespace n ON n.oid = cl.relnamespace
WHERE n.nspname = $1 AND cl.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT cl.relispartition
ORDER BY 1`, catalogLimit, schema)
}

// Columns describes a table's columns and their key and index roles, without defaults, which can be literal values.
func (c *Client) Columns(ctx context.Context, connection string, call Call, schema, table string) (*Result, error) {
	return c.Query(ctx, connection, call, `SELECT a.attname AS column, format_type(a.atttypid, a.atttypmod) AS type,
  NOT a.attnotnull AS nullable,
  EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = cl.oid AND i.indisprimary AND a.attnum = ANY (i.indkey)) AS primary_key,
  EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = cl.oid AND i.indkey[0] = a.attnum) AS leads_index
FROM pg_attribute a JOIN pg_class cl ON cl.oid = a.attrelid JOIN pg_namespace n ON n.oid = cl.relnamespace
WHERE n.nspname = $1 AND cl.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY a.attnum`, catalogLimit, schema, table)
}
