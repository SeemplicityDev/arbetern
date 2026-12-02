package commands

import (
	"context"
	"log"

	"github.com/justmike1/arbetern/integrations/postgres"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) postgresTools() []llm.Tool {
	if !h.postgresClient.Ready() {
		return nil
	}
	return []llm.Tool{
		functionTool(ToolPostgresQuery,
			"Run one read-only SQL statement on a PostgreSQL database and return the rows as a table. It runs in a read-only transaction that is always rolled back, and is cancelled after 60 seconds. SELECT, WITH, VALUES, TABLE, SHOW and EXPLAIN (also EXPLAIN ANALYZE of a SELECT) are allowed. Writes, DDL, more than one statement per call, and functions with effects outside the transaction (pg_terminate_backend, set_config, advisory locks, dblink, file and large-object access) are refused. Do not guess at the schema: list tables from information_schema.tables and columns from information_schema.columns, and read the pg_stat_* views for activity and statistics.",
			sqlToolParams(
				"One read-only statement, e.g. SELECT table_schema, table_name FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog', 'information_schema'). Double-quote identifiers that are mixed-case or collide with a keyword.",
				"Maximum rows to return (1..10000). Defaults to 1000; a longer result is marked truncated.",
				h.postgresClient.Connections())),
	}
}

func (h *GeneralHandler) executePostgresTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	if name != ToolPostgresQuery {
		return "", false
	}
	if errMsg := requireReady("PostgreSQL", h.postgresClient); errMsg != "" {
		return errMsg, true
	}
	args, errMsg := parseToolArgs[sqlToolArgs](argsJSON)
	if errMsg != "" {
		return errMsg, true
	}
	res, err := h.postgresClient.Query(ctx, args.Connection, args.SQL, int(args.RowLimit))
	if err != nil {
		return integrationToolErr(integrationPostgres, "running the PostgreSQL query", userID, channelID, err), true
	}
	log.Printf("[user=%s channel=%s] %s (connection=%s, rows=%d, truncated=%t)", userID, channelID, name, res.Connection, len(res.Rows), res.Truncated)
	return postgres.FormatResult(res), true
}
