package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/clickhouse"
	"github.com/justmike1/arbetern/integrations/databricks"
	"github.com/justmike1/arbetern/integrations/postgres"
	"github.com/justmike1/arbetern/internal/budget"
	"github.com/justmike1/arbetern/internal/dbpolicy"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/masking"
	"github.com/justmike1/arbetern/internal/sqlguard"
	"github.com/justmike1/arbetern/internal/sqlguard/chguard"
	"github.com/justmike1/arbetern/internal/sqlguard/pgguard"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	defaultDBRows = 200
	maxDBRows     = 1000
	// lookupSeqScanRows is the largest table a lookup may read whole.
	lookupSeqScanRows = 10_000
)

// DataAccess is what the database tools share: the data policy, its guards, the masking key and the lookup budget.
type DataAccess struct {
	Policy *dbpolicy.Policy
	PG     *pgguard.Guard
	CH     *chguard.Guard
	DBX    *pgguard.Databricks
	Masker *masking.Masker
	Budget *budget.Budget
}

// NewDataAccess builds the guards from p; m and b may be nil.
func NewDataAccess(p *dbpolicy.Policy, m *masking.Masker, b *budget.Budget) *DataAccess {
	return &DataAccess{
		Policy: p,
		PG: pgguard.New(pgguard.Options{
			SharedSchemas: p.SharedSchemas,
			IDColumn:      p.IDColumnPattern(),
			ConfigTenant:  p.Config.Tenant,
			ConfigShared:  p.Config.Shared,
			ConfigDenied:  p.DeniedColumns(),
		}),
		CH:     chguard.New(chguard.Options{SharedDatabases: p.SharedDatabases, IDColumn: p.IDColumnPattern()}),
		DBX:    pgguard.NewDatabricks(p.Databricks.Catalogs),
		Masker: m,
		Budget: b,
	}
}

func (d *DataAccess) lookups() bool { return d != nil && d.Masker != nil && d.Budget != nil }

// A name the masking rules call sensitive outweighs the safe-text list, so api_key stays masked under .+_key.
func (d *DataAccess) shownAsIs(column string, safeType bool) bool {
	return safeType || (d.Policy.SafeText(column) && !d.Masker.SensitiveName(column))
}

func (d *DataAccess) configReads() bool {
	return d != nil && d.Masker != nil && d.Policy.HasConfigTables()
}

type dbArgs struct {
	SQL        string  `json:"sql"`
	Connection string  `json:"connection"`
	RowLimit   flexInt `json:"row_limit"`
	Schema     string  `json:"schema"`
	Database   string  `json:"database"`
	Table      string  `json:"table"`
}

func (a dbArgs) rows() int {
	n := int(a.RowLimit)
	if n <= 0 {
		return defaultDBRows
	}
	return min(n, maxDBRows)
}

func dbParams(connections []string, properties map[string]any, required ...string) string {
	properties["connection"] = map[string]any{"type": "string", "enum": connections,
		"description": "Which configured connection to read. The result names the one it came from."}
	if len(connections) > 1 {
		required = append(required, "connection")
	}
	if required == nil {
		required = []string{}
	}
	schema, _ := json.Marshal(map[string]any{"type": "object", "properties": properties, "required": required})
	return string(schema)
}

func sqlProperty(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func rowLimitProperty() map[string]any {
	return map[string]any{"type": "integer", "description": fmt.Sprintf("Most rows to return, 1..%d. Defaults to %d; a longer result is marked truncated.", maxDBRows, defaultDBRows)}
}

// dbAudit is a database call's one log line, which never holds a statement's text or a value it returned.
type dbAudit struct {
	tool, caller, session, connection, fingerprint string
	started                                        time.Time
}

func (h *GeneralHandler) audit(tool, caller, connection, fingerprint string) *dbAudit {
	return &dbAudit{tool: tool, caller: caller, session: h.sessionID, connection: connection, fingerprint: fingerprint, started: time.Now()}
}

func (a *dbAudit) done(decision string, rows, bytes int) {
	fp := a.fingerprint
	if fp == "" {
		fp = "-"
	}
	dbAuditLogger.Info("database tool call", logs.ToolAttr(a.tool), callerAttr(a.caller), logs.SessionAttr(a.session), logs.ConnectionAttr(a.connection), fingerprintAttr(fp), decisionAttr(decision), rowsAttr(rows), logs.BytesAttr(int64(bytes)), logs.DurationAttr(time.Since(a.started)))
}

// fail records why a call stopped and returns what the model sees.
func (a *dbAudit) fail(action string, err error) string {
	var r *sqlguard.Rejection
	switch {
	case errors.As(err, &r):
		a.done("refused:"+string(r.Code), 0, 0)
		return "Error: the statement was refused: " + err.Error()
	case errors.Is(err, budget.ErrExhausted):
		a.done("refused:budget", 0, 0)
		return "Error: the hourly lookup budget is used up. Use the aggregate tool, or wait."
	}
	var pq *postgres.QueryError
	var cq *clickhouse.QueryError
	var dq *databricks.QueryError
	var unreachable interface{ Detail() string }
	decision := "error"
	switch {
	case errors.As(err, &pq):
		decision += ":" + pq.Name
	case errors.As(err, &cq):
		decision += ":" + cq.Name
	case errors.As(err, &dq):
		decision += ":" + dq.Name
	case errors.As(err, &unreachable):
		decision += ":unreachable"
		logger.Warn("a database could not be reached", logs.ToolAttr(a.tool), logs.DetailAttr(unreachable.Detail()))
	}
	a.done(decision, 0, 0)
	return fmt.Sprintf("Error %s: %v", action, err)
}

var cellEscapes = strings.NewReplacer("\r", `\r`, "\n", `\n`, "\t", `\t`)

// render shows a result under a heading, with one line per note.
func render(heading, connection string, columns []string, rows [][]string, truncated bool, notes ...string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%s — %d row(s)*\n_connection: %s_\n", heading, len(rows), connection)
	for _, n := range notes {
		if n != "" {
			sb.WriteString("_" + n + "_\n")
		}
	}
	if truncated {
		sb.WriteString("_(more rows matched than are shown; aggregate or filter further)_\n")
	}
	switch {
	case len(columns) == 0:
		sb.WriteString("\n_The statement returned no columns._\n")
	case len(rows) == 0:
		sb.WriteString("\n_No rows returned._\n")
	default:
		sb.WriteString(text.Table{Headers: columns, Rows: rows, Hint: text.HintSQL}.String())
	}
	return sb.String()
}

func cells(row []*string, mask func(i int, v string) string) []string {
	out := make([]string, len(row))
	for i, v := range row {
		switch {
		case v == nil:
			out[i] = "NULL"
		case mask != nil:
			out[i] = cellEscapes.Replace(mask(i, *v))
		default:
			out[i] = cellEscapes.Replace(*v)
		}
	}
	return out
}

var (
	identifierRe = regexp.MustCompile(`^[A-Za-z0-9_.$-]{1,128}$`)
	clientRe     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,80}$`)
)

func lookupNote(masked []string, remaining, limit int) string {
	note := fmt.Sprintf("%d of %d lookup rows left this hour", max(remaining, 0), limit)
	if len(masked) > 0 {
		note = "masked as m:<hash> (equal values hash alike): " + strings.Join(masked, ", ") + " · " + note
	}
	return note
}
