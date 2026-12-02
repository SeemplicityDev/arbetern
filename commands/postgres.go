package commands

import (
	"context"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/postgres"
	"github.com/justmike1/arbetern/internal/sqlguard"
	"github.com/justmike1/arbetern/internal/sqlguard/pgguard"
	"github.com/justmike1/arbetern/llm"
)

// Types whose values a lookup shows as they are: booleans, numbers, dates and times, uuids, and arrays of those.
var pgSafeTypes = map[uint32]bool{
	16: true, 20: true, 21: true, 23: true, 26: true, 700: true, 701: true, 1700: true, 1082: true, 1083: true,
	1114: true, 1184: true, 1186: true, 1266: true, 2950: true, 1000: true, 1016: true, 1005: true, 1007: true,
	1021: true, 1022: true, 1231: true, 1182: true, 1115: true, 1185: true, 2951: true,
}

func (h *GeneralHandler) postgresTools() []llm.Tool {
	if !h.postgresClient.Ready() || h.data == nil {
		return nil
	}
	conns := h.postgresClient.Connections()
	tools := []llm.Tool{
		functionTool(ToolPostgresSchema,
			"Show what a PostgreSQL database holds, without reading any row. With no schema: its schemas and how many tables each has. With a schema: its tables and views with the planner's row estimate. With a schema and a table: its columns, each with type, nullability, and whether it is in the primary key or leads an index. Read it before writing SQL for the other PostgreSQL tools.",
			dbParams(conns, map[string]any{
				"schema": map[string]string{"type": "string", "description": "A schema to list the tables of."},
				"table":  map[string]string{"type": "string", "description": "A table of schema to describe."},
			})),
		functionTool(ToolPostgresAggregate,
			"Run one read-only SELECT on a PostgreSQL database whose every output column is an aggregate (count, sum, avg, min, max, percentile_cont, …) or a GROUP BY key, and return its rows. Rows of a table never come back: *, plain columns, window functions, subqueries in the select list, and aggregates that return their inputs (string_agg, array_agg, json_agg, xmlagg, …) are refused. Name tables as <schema>.<table>. A statement reads at most one tenant schema besides shared ones, and never server state (pg_stat_*, pg_catalog, locks, settings). It runs in a read-only transaction and is cancelled after 10 seconds.",
			dbParams(conns, map[string]any{
				"sql":       sqlProperty("One SELECT of aggregates, e.g. SELECT status, count(*) FROM <schema>.<table> GROUP BY status."),
				"row_limit": rowLimitProperty(),
			}, "sql")),
	}
	if h.data.lookups() {
		tools = append(tools, functionTool(ToolPostgresLookup,
			fmt.Sprintf("Read a few rows by id from a PostgreSQL database. Send one plain SELECT: filter its first FROM table at the top of WHERE by <id column> = <value> or <id column> IN (<up to %d values>), name the columns, and join other tables only on equal columns. No *, CTE, UNION, subquery, aggregate, GROUP BY or OFFSET. The planner must expect at most %d rows and no full read of a table over %d rows, so filter by an indexed id (postgres_schema shows which columns lead an index). Numbers, booleans, dates, times and uuids come back as they are; other text is masked as m:<hash> (equal values hash alike) unless its column holds an enum-like label such as a status or a type. Each person may read %d rows an hour.",
				pgguard.MaxIDs, pgguard.MaxIDs, lookupSeqScanRows, h.data.Budget.Limit()),
			dbParams(conns, map[string]any{
				"sql": sqlProperty("One SELECT by id, e.g. SELECT o.id, o.status, o.created_at FROM <schema>.orders o WHERE o.id IN (12, 15)."),
			}, "sql")))
	}
	if h.data.configReads() {
		tools = append(tools, functionTool(ToolPostgresConfig,
			"Read configuration rows from a PostgreSQL database, by named columns, from one tenant schema at a time and only from these tables: "+
				strings.Join(h.data.PG.ConfigTables(), ", ")+". Columns that hold connection details or credentials are refused, even in WHERE, and secrets, emails and keys inside values are masked as m:<hash>. Use postgres_aggregate for anything else.",
			dbParams(conns, map[string]any{
				"sql":       sqlProperty("One SELECT over the configuration tables, e.g. SELECT id, name, enabled FROM <tenant>.<table> ORDER BY id."),
				"row_limit": rowLimitProperty(),
			}, "sql")))
	}
	return tools
}

func (h *GeneralHandler) executePostgresTool(ctx context.Context, userID, _, name, argsJSON string) (string, bool) {
	switch name {
	case ToolPostgresSchema, ToolPostgresAggregate, ToolPostgresLookup, ToolPostgresConfig:
	default:
		return "", false
	}
	if errMsg := requireReady("PostgreSQL", h.postgresClient); errMsg != "" {
		return errMsg, true
	}
	if h.data == nil {
		return "Error: the database tools are not configured in this deployment.", true
	}
	args, errMsg := parseToolArgs[dbArgs](argsJSON)
	if errMsg != "" {
		return errMsg, true
	}
	call := postgres.Call{Session: h.sessionID, Tool: name}
	switch name {
	case ToolPostgresSchema:
		return h.postgresSchema(ctx, userID, call, args), true
	case ToolPostgresAggregate:
		return h.postgresAggregate(ctx, userID, call, args), true
	case ToolPostgresLookup:
		return h.postgresLookup(ctx, userID, call, args), true
	default:
		return h.postgresConfig(ctx, userID, call, args), true
	}
}

func (h *GeneralHandler) postgresSchema(ctx context.Context, caller string, call postgres.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, "")
	var res *postgres.Result
	var err error
	heading := "PostgreSQL schemas"
	switch {
	case a.Schema == "" && a.Table != "":
		return "Error: name the schema of the table."
	case a.Schema == "":
		res, err = h.postgresClient.Schemas(ctx, a.Connection, call)
	case a.Table == "":
		heading = "Tables of " + a.Schema
		res, err = h.postgresClient.Tables(ctx, a.Connection, call, a.Schema)
	default:
		heading = "Columns of " + a.Schema + "." + a.Table
		res, err = h.postgresClient.Columns(ctx, a.Connection, call, a.Schema, a.Table)
	}
	if err != nil {
		return audit.fail("reading the PostgreSQL schema", err)
	}
	audit.connection = res.Connection
	audit.done("ok", len(res.Rows), res.Bytes)
	return render(heading, res.Connection, pgColumns(res), pgRows(res, nil), res.Truncated)
}

func (h *GeneralHandler) postgresAggregate(ctx context.Context, caller string, call postgres.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, pgguard.Fingerprint(a.SQL))
	checked, err := h.data.PG.Aggregate(a.SQL)
	if err != nil {
		return audit.fail("running the PostgreSQL aggregate", err)
	}
	res, err := h.postgresClient.Run(ctx, a.Connection, call, checked.SQL, a.rows())
	if err != nil {
		return audit.fail("running the PostgreSQL aggregate", err)
	}
	audit.connection = res.Connection
	audit.done("ok", len(res.Rows), res.Bytes)
	return render("PostgreSQL aggregate", res.Connection, pgColumns(res), pgRows(res, nil), res.Truncated)
}

func (h *GeneralHandler) postgresLookup(ctx context.Context, caller string, call postgres.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, pgguard.Fingerprint(a.SQL))
	if !h.data.lookups() {
		return audit.fail("looking up PostgreSQL rows", sqlguard.Reject(sqlguard.NotLookup, "lookups are not configured in this deployment"))
	}
	checked, err := h.data.PG.Lookup(a.SQL)
	if err != nil {
		return audit.fail("looking up PostgreSQL rows", err)
	}
	reservation, err := h.data.Budget.Reserve(ctx, caller, pgguard.MaxIDs)
	if err != nil {
		return audit.fail("looking up PostgreSQL rows", err)
	}
	used := 0
	settle := func() int { return h.data.Budget.Settle(context.WithoutCancel(ctx), reservation, used) }
	if err := h.checkLookupPlan(ctx, a.Connection, call, checked.SQL); err != nil {
		settle()
		return audit.fail("looking up PostgreSQL rows", err)
	}
	res, err := h.postgresClient.Run(ctx, a.Connection, call, checked.SQL, pgguard.MaxIDs)
	if err == nil && res.Truncated {
		err = sqlguard.Reject(sqlguard.NotLookup, "more than %d rows matched; narrow the ids", pgguard.MaxIDs)
	}
	if err != nil {
		settle()
		return audit.fail("looking up PostgreSQL rows", err)
	}
	var masked []string
	safe := make([]bool, len(res.Columns))
	for i, c := range res.Columns {
		if safe[i] = h.data.shownAsIs(c.Name, pgSafeTypes[c.Type]); !safe[i] {
			masked = append(masked, c.Name)
		}
	}
	rows := pgRows(res, func(i int, v string) string {
		if safe[i] {
			return v
		}
		return h.data.Masker.Hash(v)
	})
	used = len(rows)
	remaining := settle()
	audit.connection = res.Connection
	audit.done("ok", len(rows), res.Bytes)
	return render("PostgreSQL lookup", res.Connection, pgColumns(res), rows, false,
		lookupNote(masked, remaining, h.data.Budget.Limit()), "tables: "+strings.Join(checked.Tables, ", "))
}

// checkLookupPlan refuses a lookup the planner expects to return more than MaxIDs rows or to read a large table whole.
func (h *GeneralHandler) checkLookupPlan(ctx context.Context, connection string, call postgres.Call, stmt string) error {
	plan, err := h.postgresClient.Explain(ctx, connection, call, stmt)
	if err != nil {
		return err
	}
	if plan.Rows > pgguard.MaxIDs {
		return sqlguard.Reject(sqlguard.NotLookup, "the planner expects about %d rows; at most %d", plan.Rows, pgguard.MaxIDs)
	}
	for _, t := range plan.SeqScans {
		n, err := h.postgresClient.EstimatedRows(ctx, connection, call, t)
		if err != nil {
			return err
		}
		if n < 0 || n > lookupSeqScanRows {
			return sqlguard.Reject(sqlguard.NotLookup, "it would read all of %s; filter by an id column that leads an index", t)
		}
	}
	return nil
}

func (h *GeneralHandler) postgresConfig(ctx context.Context, caller string, call postgres.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, pgguard.Fingerprint(a.SQL))
	if !h.data.configReads() {
		return audit.fail("reading PostgreSQL configuration", sqlguard.Reject(sqlguard.NotConfig, "no configuration tables are set up in this deployment"))
	}
	checked, err := h.data.PG.Config(a.SQL)
	if err != nil {
		return audit.fail("reading PostgreSQL configuration", err)
	}
	res, err := h.postgresClient.Run(ctx, a.Connection, call, checked.SQL, a.rows())
	if err != nil {
		return audit.fail("reading PostgreSQL configuration", err)
	}
	audit.connection = res.Connection
	audit.done("ok", len(res.Rows), res.Bytes)
	return render("PostgreSQL configuration rows", res.Connection, pgColumns(res),
		pgRows(res, func(_ int, v string) string { return h.data.Masker.Text(v) }), res.Truncated,
		"secrets, emails and keys inside values are masked as m:<hash>")
}

func pgColumns(res *postgres.Result) []string {
	out := make([]string, len(res.Columns))
	for i, c := range res.Columns {
		out[i] = c.Name
	}
	return out
}

func pgRows(res *postgres.Result, mask func(int, string) string) [][]string {
	out := make([][]string, len(res.Rows))
	for i, r := range res.Rows {
		out[i] = cells(r, mask)
	}
	return out
}
