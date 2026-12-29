package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/databricks"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/sqlguard/pgguard"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) databricksTools() []llm.Tool {
	var tools []llm.Tool
	if h.databricksClient != nil && h.databricksClient.Ready() {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolDatabricksQuery,
				Description: "Run read-only SQL against a Databricks SQL warehouse and return the result rows as a table. Use for ad-hoc analytics over Unity Catalog tables and Databricks system tables (e.g. system.billing.usage for cost/DBU analysis), including SELECT, WITH (CTEs), SHOW, DESCRIBE, EXPLAIN and VALUES. Runs against the default workspace unless you pass 'host' to target another allow-listed workspace — that is how one report covers several regional workspaces. Passing 'host' alone is enough; the warehouse is resolved for you. You may send a script of several read-only statements separated by semicolons — e.g. one or more DECLARE/SET session variables followed by a final SELECT — and the warehouse returns the result of the LAST statement. EVERY statement must be read-only: INSERT/UPDATE/DELETE/MERGE/CREATE/DROP/ALTER/TRUNCATE/GRANT and other writes are rejected, whether standalone or hidden inside a WITH/BEGIN block. AI/ML SQL functions such as ai_forecast(), ai_query() and vector_search() are supported inside a SELECT/WITH. Still prefer named parameter markers (:name) supplied via the 'parameters' array for user-supplied values — e.g. SELECT * FROM t WHERE day >= :since with parameters [{\"name\":\"since\",\"value\":\"2024-01-01\",\"type\":\"DATE\"}] — since it avoids quoting/injection bugs; use DECLARE/SET only when you genuinely need session variables.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"sql":{"type":"string","description":"Read-only SQL: a single statement, or a script of several read-only statements separated by semicolons (e.g. DECLARE/SET … ; WITH … SELECT …). Only SELECT / WITH / SHOW / DESCRIBE / EXPLAIN / VALUES plus DECLARE / SET / USE for session setup are allowed; mutations are rejected. Prefer :name markers for any user-supplied values and pass them via 'parameters'."},
						"host":{"type":"string","description":"Optional workspace URL to run this statement against, e.g. 'https://dbc-1234.cloud.databricks.com'. Omit to use the default workspace. Only pre-approved workspaces are accepted — an unknown host is rejected and the error lists the permitted ones. Use this to query the same tables in a different region's workspace; pair it with 'warehouse_id' since a warehouse only exists inside one workspace."},
						"warehouse_id":{"type":"string","description":"Optional SQL warehouse ID to execute on. Normally omit it: the default warehouse is used for the default workspace, and for any other 'host' a usable warehouse in that workspace is selected automatically. Only set this to pin a specific warehouse, and then only together with the 'host' it belongs to."},
						"parameters":{
							"type":"array",
							"description":"Named query parameters bound to :name markers in the SQL. Prefer this over string-concatenating values into the SQL (prevents injection and quoting bugs).",
							"items":{
								"type":"object",
								"properties":{
									"name":{"type":"string","description":"Marker name WITHOUT the leading colon (e.g. 'since' binds to :since)."},
									"value":{"type":"string","description":"Parameter value as a string. Databricks casts it per 'type'. Use null only via omission."},
									"type":{"type":"string","description":"Optional SQL type for the bind, e.g. STRING, INT, BIGINT, DOUBLE, DECIMAL(10,2), BOOLEAN, DATE, TIMESTAMP. Defaults to STRING when omitted."}
								},
								"required":["name","value"]
							}
						},
						"row_limit":{"type":"integer","description":"Maximum rows to return (1..10000). Defaults to 1000. Large result sets are truncated with a marker."}
					},
					"required":["sql"]
				}`),
			},
		})
	}
	if h.data == nil || !h.databricksClient.DataReady() {
		return tools
	}
	conns, catalogs := h.databricksClient.Connections(), strings.Join(h.data.Policy.Databricks.Catalogs, ", ")
	return append(tools,
		functionTool(ToolDatabricksSchema,
			"Show what a Databricks data workspace holds, without reading any row, in the catalogs "+catalogs+". With no schema: their schemas. With a schema: its tables and views. With a schema and a table: its columns, each with type, comment, and whether the table's files are partitioned or clustered by it. Read it before writing SQL for databricks_aggregate.",
			dbParams(conns, map[string]any{
				"schema": map[string]string{"type": "string", "description": "A schema to list the tables of, as <catalog>.<schema>."},
				"table":  map[string]string{"type": "string", "description": "A table of schema to describe."},
			})),
		functionTool(ToolDatabricksAggregate,
			"Run one read-only SELECT on a Databricks data workspace whose every output column is an aggregate (count, sum, avg, min, max, count_if, approx_count_distinct, percentile_approx, …) or a GROUP BY key, and return its rows. Rows of a table never come back: *, plain columns, window functions, subqueries in the select list, and aggregates that return their inputs (collect_list, collect_set, array_agg, string_agg, …) are refused. Name every table as <catalog>.<schema>.<table>, in the catalogs "+catalogs+". A table can hold every tenant's rows: to report on one, filter by the column that names the tenant. Write standard SQL: names without quotes, text in single quotes, current_date without parentheses, INTERVAL '7' DAY, and no backslash, QUALIFY, LATERAL VIEW or GROUP BY ALL. Table functions other than explode and inline, user-defined functions and ai_* functions are refused. Filter on a partition or clustering column (databricks_schema shows them) so that a large table is not read whole.",
			dbParams(conns, map[string]any{
				"sql":       sqlProperty("One SELECT of aggregates, e.g. SELECT status, count(*) FROM <catalog>.<schema>.<table> GROUP BY status."),
				"row_limit": rowLimitProperty(),
			}, "sql")))
}

func (h *GeneralHandler) executeDatabricksTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolDatabricksQuery:
		return h.databricksQuery(ctx, userID, channelID, argsJSON), true
	case ToolDatabricksSchema, ToolDatabricksAggregate:
	default:
		return "", false
	}
	if h.data == nil || !h.databricksClient.DataReady() {
		return "Error: no Databricks data workspace has answered yet, or none is configured in this deployment.", true
	}
	args, errMsg := parseToolArgs[dbArgs](argsJSON)
	if errMsg != "" {
		return errMsg, true
	}
	call := databricks.Call{Session: h.sessionID, Tool: name}
	if name == ToolDatabricksSchema {
		return h.databricksSchema(ctx, userID, call, args), true
	}
	return h.databricksAggregate(ctx, userID, call, args), true
}

func (h *GeneralHandler) databricksQuery(ctx context.Context, userID, channelID, argsJSON string) string {
	if errMsg := requireReady("Databricks", h.databricksClient); errMsg != "" {
		return errMsg
	}
	args, errMsg := parseToolArgs[struct {
		SQL        string `json:"sql"`
		Parameters []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
			Type  string `json:"type"`
		} `json:"parameters"`
		Host        string  `json:"host"`
		WarehouseID string  `json:"warehouse_id"`
		RowLimit    flexInt `json:"row_limit"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg
	}
	if strings.TrimSpace(args.SQL) == "" {
		return "Error: sql is required (one or more read-only statements)."
	}
	params := make([]databricks.QueryParam, 0, len(args.Parameters))
	for _, p := range args.Parameters {
		if strings.TrimSpace(p.Name) == "" {
			return "Error: each parameter needs a non-empty name matching a :marker in the SQL."
		}
		params = append(params, databricks.QueryParam{Name: p.Name, Value: p.Value, Type: p.Type})
	}
	res, err := h.databricksClient.Query(ctx, args.SQL, params, databricks.QueryOptions{
		Host:        args.Host,
		WarehouseID: args.WarehouseID,
		RowLimit:    int(args.RowLimit),
	})
	if err != nil {
		return fmt.Sprintf("Error running Databricks query: %v", err)
	}
	callLogger(userID, channelID).Info("ran a Databricks query", logs.URLAttr(res.Host), logs.WarehouseAttr(res.WarehouseID), statementAttr(res.StatementID), rowsAttr(res.RowCount), truncatedAttr(res.Truncated))
	return databricks.FormatQueryResult(res)
}

func (h *GeneralHandler) databricksSchema(ctx context.Context, caller string, call databricks.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, "")
	catalog, schema, _ := strings.Cut(a.Schema, ".")
	heading := "Databricks schemas"
	var res *databricks.QueryResult
	var err error
	switch {
	case a.Schema == "" && a.Table != "":
		return "Error: name the schema of the table."
	case a.Schema != "" && (schema == "" || !h.data.DBX.Reads(catalog)):
		return "Error: name the schema as <catalog>.<schema>, in one of the catalogs " + strings.Join(h.data.Policy.Databricks.Catalogs, ", ") + "."
	case a.Schema == "":
		res, err = h.databricksClient.Schemas(ctx, a.Connection, call, h.data.Policy.Databricks.Catalogs)
	case a.Table == "":
		heading = "Tables of " + a.Schema
		res, err = h.databricksClient.Tables(ctx, a.Connection, call, catalog, schema)
	default:
		heading = "Columns of " + a.Schema + "." + a.Table
		res, err = h.databricksClient.Columns(ctx, a.Connection, call, catalog, schema, a.Table)
	}
	if err != nil {
		return audit.fail("reading the Databricks schema", err)
	}
	return audit.databricks(heading, res)
}

func (h *GeneralHandler) databricksAggregate(ctx context.Context, caller string, call databricks.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, pgguard.Fingerprint(a.SQL))
	checked, err := h.data.DBX.Aggregate(a.SQL)
	if err != nil {
		return audit.fail("running the Databricks aggregate", err)
	}
	res, err := h.databricksClient.Run(ctx, a.Connection, call, checked.SQL, a.rows())
	if err != nil {
		return audit.fail("running the Databricks aggregate", err)
	}
	return audit.databricks("Databricks aggregate", res)
}

func (a *dbAudit) databricks(heading string, res *databricks.QueryResult) string {
	columns := make([]string, len(res.Columns))
	for i, c := range res.Columns {
		columns[i] = c.Name
	}
	bytes := 0
	for _, row := range res.Rows {
		for i, v := range row {
			bytes += len(v)
			row[i] = cellEscapes.Replace(v)
		}
	}
	a.connection = res.Connection
	a.done("ok", len(res.Rows), bytes)
	return render(heading, res.Connection, columns, res.Rows, res.Truncated)
}
