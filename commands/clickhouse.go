package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/justmike1/arbetern/integrations/clickhouse"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/sqlguard"
	"github.com/justmike1/arbetern/internal/sqlguard/chguard"
	"github.com/justmike1/arbetern/llm"
)

const (
	// ClickHouse has no planner estimate, so a lookup the sorting key can't narrow fails instead of scanning.
	lookupRowsToRead = 1_000_000
	slowMaxHours     = 168
	slowMaxLimit     = 20
)

var (
	chSafeType = regexp.MustCompile(`^(U?Int\d+|Float\d+|Decimal.*|Bool|Date|Date32|DateTime.*|UUID|Nothing)$`)
	chWrapper  = regexp.MustCompile(`^(Nullable|LowCardinality|Array)\((.*)\)$`)
)

func chSafe(typ string) bool {
	for {
		m := chWrapper.FindStringSubmatch(typ)
		if m == nil {
			return chSafeType.MatchString(typ)
		}
		typ = m[2]
	}
}

type slowQueryArgs struct {
	Connection    string   `json:"connection"`
	Database      string   `json:"database"`
	Hours         *flexInt `json:"hours"`
	MinDurationMS *flexInt `json:"min_duration_ms"`
	Limit         *flexInt `json:"limit"`
	FailedOnly    bool     `json:"failed_only"`
	Client        string   `json:"client"`
}

func (h *GeneralHandler) clickhouseSQLTools() []llm.Tool {
	if h.clickhouseClient == nil || !h.clickhouseClient.QueryReady() || h.data == nil {
		return nil
	}
	conns := h.clickhouseClient.Connections()
	tools := []llm.Tool{
		functionTool(ToolClickHouseSchema,
			"Show what a ClickHouse connection holds, without reading any row. With no database: its databases. With a database: its tables with engine, ClickHouse's own row and byte counts, and sorting and partition keys. With a database and a table: its columns, each with type and whether it is in the sorting, primary or partition key. Read it before writing SQL for the other ClickHouse tools.",
			dbParams(conns, map[string]any{
				"database": map[string]string{"type": "string", "description": "A database to list the tables of."},
				"table":    map[string]string{"type": "string", "description": "A table of database to describe."},
			})),
		functionTool(ToolClickHouseAggregate,
			"Run one read-only SELECT on ClickHouse whose every output column is an aggregate (count(), sum, avg, uniqExact, quantile, countIf, …) or a GROUP BY key, and return its rows. Rows of a table never come back: *, plain columns, window functions, subqueries in the select list, and aggregates that return their inputs (groupArray, groupUniqArray, topK, *Map, any -State) are refused. Name every table as <database>.<table>; a statement reads at most one tenant database and never system or information_schema. Table functions, dictionaries, and SETTINGS or FORMAT clauses are refused. The server stops a statement after 20 seconds.",
			dbParams(conns, map[string]any{
				"sql":       sqlProperty("One SELECT of aggregates, e.g. SELECT severity, count() FROM <database>.<table> GROUP BY severity."),
				"row_limit": rowLimitProperty(),
			}, "sql")),
		functionTool(ToolClickHouseSlowQueries,
			"The slowest SELECTs that read one database, from ClickHouse's query log: per statement the host, time, duration, rows and bytes read, memory, CPU seconds, result rows, the error's name, the client (the first word of the HTTP user agent), the tables, and the statement's shape with every literal replaced by ? (lists by ?..). Values never come back. Each replica keeps its own log, so a result is one replica's view (host); call again to sample another. log_starts says how far back the log goes: an empty result for an older window does not mean it was fast.",
			dbParams(conns, map[string]any{
				"database":        map[string]string{"type": "string", "description": "The database the statements read."},
				"hours":           map[string]string{"type": "integer", "description": fmt.Sprintf("How far back to look, 1..%d. Default 24.", slowMaxHours)},
				"min_duration_ms": map[string]string{"type": "integer", "description": "Only statements at least this slow. Default 10000."},
				"limit":           map[string]string{"type": "integer", "description": fmt.Sprintf("Most statements to return, 1..%d. Default 10.", slowMaxLimit)},
				"failed_only":     map[string]string{"type": "boolean", "description": "Only statements that failed."},
				"client":          map[string]string{"type": "string", "description": "Only statements whose HTTP user agent starts with this."},
			}, "database")),
		functionTool(ToolClickHouseEstimate,
			"Estimate how much of each table one SELECT would read, without reading it: EXPLAIN ESTIMATE's parts, rows and marks per table. Any SELECT the aggregate tool's scope rules accept may be estimated, so two versions of a filter can be compared. A filter that is not on the sorting key's leading columns reads the whole table.",
			dbParams(conns, map[string]any{
				"sql": sqlProperty("One SELECT, e.g. SELECT count() FROM <database>.<table> WHERE <sorting key column> = 1."),
			}, "sql")),
	}
	if h.data.lookups() {
		tools = append(tools, functionTool(ToolClickHouseLookup,
			fmt.Sprintf("Read a few rows by id from ClickHouse. Send one plain SELECT: filter its first FROM table at the top of WHERE or PREWHERE by <id column> = <value> or <id column> IN (<up to %d values>), name the columns, and join other tables only on equal columns. No *, CTE, UNION, subquery, aggregate, ARRAY JOIN, SAMPLE, GROUP BY, LIMIT BY or OFFSET. A lookup may read at most %d rows, so filter on the sorting key (clickhouse_schema shows it). Numbers, booleans, dates, times and UUIDs come back as they are; other values are masked as m:<hash> (equal values hash alike) unless their column holds an enum-like label such as a status or a type. Each person may read %d rows an hour.",
				chguard.MaxIDs, lookupRowsToRead, h.data.Budget.Limit()),
			dbParams(conns, map[string]any{
				"sql": sqlProperty("One SELECT by id, e.g. SELECT id, status, created FROM <database>.<table> WHERE id IN (12, 15)."),
			}, "sql")))
	}
	return tools
}

func (h *GeneralHandler) executeClickHouseSQLTool(ctx context.Context, userID, _, name, argsJSON string) (string, bool) {
	switch name {
	case ToolClickHouseSchema, ToolClickHouseAggregate, ToolClickHouseLookup, ToolClickHouseSlowQueries, ToolClickHouseEstimate:
	default:
		return "", false
	}
	if h.clickhouseClient == nil || !h.clickhouseClient.QueryReady() {
		return "Error: no ClickHouse SQL connection has answered yet. It may still be starting; try again shortly.", true
	}
	if h.data == nil {
		return "Error: the database tools are not configured in this deployment.", true
	}
	call := clickhouse.Call{Session: h.sessionID, Tool: name}
	if name == ToolClickHouseSlowQueries {
		args, errMsg := parseToolArgs[slowQueryArgs](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		return h.clickhouseSlowQueries(ctx, userID, call, args), true
	}
	args, errMsg := parseToolArgs[dbArgs](argsJSON)
	if errMsg != "" {
		return errMsg, true
	}
	switch name {
	case ToolClickHouseSchema:
		return h.clickhouseSchema(ctx, userID, call, args), true
	case ToolClickHouseAggregate:
		return h.clickhouseAggregate(ctx, userID, call, args), true
	case ToolClickHouseLookup:
		return h.clickhouseLookup(ctx, userID, call, args), true
	default:
		return h.clickhouseEstimate(ctx, userID, call, args), true
	}
}

func (h *GeneralHandler) clickhouseSchema(ctx context.Context, caller string, call clickhouse.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, "")
	var res *clickhouse.Result
	var err error
	heading := "ClickHouse databases"
	switch {
	case a.Database == "" && a.Table != "":
		return "Error: name the database of the table."
	case a.Database == "":
		res, err = h.clickhouseClient.Databases(ctx, a.Connection, call)
	case a.Table == "":
		heading = "Tables of " + a.Database
		res, err = h.clickhouseClient.Tables(ctx, a.Connection, call, a.Database)
	default:
		heading = "Columns of " + a.Database + "." + a.Table
		res, err = h.clickhouseClient.Columns(ctx, a.Connection, call, a.Database, a.Table)
	}
	if err != nil {
		return audit.fail("reading the ClickHouse schema", err)
	}
	audit.connection = res.Connection
	audit.done("ok", len(res.Rows), res.Bytes)
	return render(heading, res.Connection, chColumns(res), chRows(res, nil), res.Truncated)
}

func (h *GeneralHandler) clickhouseAggregate(ctx context.Context, caller string, call clickhouse.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, sqlguard.Fingerprint(a.SQL))
	checked, err := h.data.CH.Aggregate(a.SQL)
	if err != nil {
		return audit.fail("running the ClickHouse aggregate", err)
	}
	res, err := h.clickhouseClient.Run(ctx, a.Connection, call, checked.SQL, a.rows(), clickhouse.DefaultLimits, nil)
	if err != nil {
		return audit.fail("running the ClickHouse aggregate", err)
	}
	audit.connection = res.Connection
	audit.done("ok", len(res.Rows), res.Bytes)
	return render("ClickHouse aggregate", res.Connection, chColumns(res), chRows(res, nil), res.Truncated,
		fmt.Sprintf("rows read: %d", res.RowsRead))
}

func (h *GeneralHandler) clickhouseLookup(ctx context.Context, caller string, call clickhouse.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, sqlguard.Fingerprint(a.SQL))
	if !h.data.lookups() {
		return audit.fail("looking up ClickHouse rows", sqlguard.Reject(sqlguard.NotLookup, "lookups are not configured in this deployment"))
	}
	checked, err := h.data.CH.Lookup(a.SQL)
	if err != nil {
		return audit.fail("looking up ClickHouse rows", err)
	}
	reservation, err := h.data.Budget.Reserve(ctx, caller, chguard.MaxIDs)
	if err != nil {
		return audit.fail("looking up ClickHouse rows", err)
	}
	used := 0
	settle := func() int { return h.data.Budget.Settle(context.WithoutCancel(ctx), reservation, used) }
	limits := clickhouse.DefaultLimits
	limits.MaxRowsToRead = lookupRowsToRead
	res, err := h.clickhouseClient.Run(ctx, a.Connection, call, checked.SQL, chguard.MaxIDs, limits, nil)
	if err == nil && res.Truncated {
		err = sqlguard.Reject(sqlguard.NotLookup, "more than %d rows matched; narrow the ids", chguard.MaxIDs)
	}
	if err != nil {
		settle()
		return audit.fail("looking up ClickHouse rows", err)
	}
	var masked []string
	safe := make([]bool, len(res.Columns))
	for i, c := range res.Columns {
		if safe[i] = h.data.shownAsIs(c.Name, chSafe(c.Type)); !safe[i] {
			masked = append(masked, c.Name)
		}
	}
	rows := chRows(res, func(i int, v string) string {
		if safe[i] {
			return v
		}
		return h.data.Masker.Hash(v)
	})
	used = len(rows)
	remaining := settle()
	audit.connection = res.Connection
	audit.done("ok", len(rows), res.Bytes)
	return render("ClickHouse lookup", res.Connection, chColumns(res), rows, false,
		lookupNote(masked, remaining, h.data.Budget.Limit()),
		fmt.Sprintf("tables: %s · rows read: %d", strings.Join(checked.Tables, ", "), res.RowsRead))
}

func (h *GeneralHandler) clickhouseEstimate(ctx context.Context, caller string, call clickhouse.Call, a dbArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, sqlguard.Fingerprint(a.SQL))
	checked, err := h.data.CH.Select(a.SQL)
	if err != nil {
		return audit.fail("estimating the ClickHouse query", err)
	}
	res, err := h.clickhouseClient.Estimate(ctx, a.Connection, call, checked.SQL)
	if err != nil {
		return audit.fail("estimating the ClickHouse query", err)
	}
	audit.connection = res.Connection
	audit.done("ok", len(res.Rows), res.Bytes)
	return render("ClickHouse estimate", res.Connection, chColumns(res), chRows(res, nil), false,
		"rows and marks are what the primary key can't skip, per table")
}

func (h *GeneralHandler) clickhouseSlowQueries(ctx context.Context, caller string, call clickhouse.Call, a slowQueryArgs) string {
	audit := h.audit(call.Tool, caller, a.Connection, "")
	q := clickhouse.SlowQuery{Database: a.Database, FailedOnly: a.FailedOnly, Client: a.Client, Companions: h.data.Policy.Diagnose.CompanionPrefixes}
	var bad string
	q.Hours, bad = bounded(a.Hours, "hours", 1, slowMaxHours, 24)
	if bad == "" {
		q.MinDurationMS, bad = bounded(a.MinDurationMS, "min_duration_ms", 0, 3_600_000, 10_000)
	}
	if bad == "" {
		q.Limit, bad = bounded(a.Limit, "limit", 1, slowMaxLimit, 10)
	}
	switch {
	case bad != "":
		return "Error: " + bad
	case !identifierRe.MatchString(a.Database):
		return "Error: database must be a database name."
	case a.Client != "" && !clientRe.MatchString(a.Client):
		return "Error: client must be a plain name, such as the first word of a user agent."
	case chguard.ServerDatabases[strings.ToLower(a.Database)]:
		return "Error: name a tenant's database, not server state."
	}
	res, err := h.clickhouseClient.SlowQueries(ctx, a.Connection, call, q)
	if err != nil {
		return audit.fail("reading slow ClickHouse queries", err)
	}
	audit.connection = res.Connection
	audit.done("ok", len(res.Rows), res.Bytes)
	return render("Slowest SELECTs reading "+a.Database, res.Connection, chColumns(res), chRows(res, nil), false,
		fmt.Sprintf("last %d hours, at least %d ms; query_shape is the statement with every literal replaced by ?", q.Hours, q.MinDurationMS))
}

func bounded(v *flexInt, name string, low, high, fallback int) (int, string) {
	if v == nil {
		return fallback, ""
	}
	n := int(*v)
	if n < low || n > high {
		return 0, fmt.Sprintf("%s must be a whole number from %d to %d.", name, low, high)
	}
	return n, ""
}

func chColumns(res *clickhouse.Result) []string {
	out := make([]string, len(res.Columns))
	for i, c := range res.Columns {
		out[i] = c.Name
	}
	return out
}

func chRows(res *clickhouse.Result, mask func(int, string) string) [][]string {
	out := make([][]string, len(res.Rows))
	for i, r := range res.Rows {
		out[i] = cells(r, mask)
	}
	return out
}

func (h *GeneralHandler) clickhouseBillingTools() []llm.Tool {
	var tools []llm.Tool
	// clickhouse_usage_cost is offered once the client authenticated at least
	// once, so it never advertises itself while the credentials are unusable.
	if h.clickhouseClient != nil && h.clickhouseClient.Ready() {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolClickHouseUsageCost,
				Description: "Retrieve the ClickHouse Cloud organization usage-cost report for a date range. Returns the grand total plus a per-day, per-entity breakdown of spend in ClickHouse Credits (CHC), where each entity is a service, data warehouse or ClickPipe, plus a cost-by-category split (compute, storage, backup, data transfer). Use for questions like 'what did we spend on ClickHouse last week / this month' or 'which service is driving ClickHouse cost'. The window is capped at 31 days: to_date may be at most 30 days after from_date. Dates are ISO-8601 (YYYY-MM-DD) and evaluated in UTC. Optionally narrow by resource tag via 'filters' (e.g. \"tag:Environment=Production\").",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"from_date":{"type":"string","description":"Start date of the report window, inclusive. ISO-8601 date YYYY-MM-DD (UTC), e.g. 2024-12-01."},
						"to_date":{"type":"string","description":"End date of the report window, inclusive. ISO-8601 date YYYY-MM-DD (UTC). Must be on or after from_date and at most 30 days after it (max 31-day window)."},
						"filters":{"type":"array","items":{"type":"string"},"description":"Optional resource-tag filters, e.g. [\"tag:Environment=Production\"]. Only tag filters are supported. Omit for the whole organization."}
					},
					"required":["from_date","to_date"]
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executeClickHouseBillingTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolClickHouseUsageCost:
		if errMsg := requireReady("ClickHouse", h.clickhouseClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			FromDate string   `json:"from_date"`
			ToDate   string   `json:"to_date"`
			Filters  []string `json:"filters"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.FromDate) == "" || strings.TrimSpace(args.ToDate) == "" {
			return "Error: from_date and to_date are required (YYYY-MM-DD).", true
		}
		res, err := h.clickhouseClient.GetUsageCost(ctx, args.FromDate, args.ToDate, args.Filters)
		if err != nil {
			return fmt.Sprintf("Error fetching ClickHouse usage cost: %v", err), true
		}
		callLogger(userID, channelID).Info("read the ClickHouse usage cost", logs.OrganizationAttr(res.OrganizationID), logs.FromAttr(res.FromDate), logs.UntilAttr(res.ToDate), logs.CountAttr(len(res.Records)), grandTotalAttr(res.GrandTotalCHC))
		return clickhouse.FormatUsageCost(res), true

	default:
		return "", false
	}
}
