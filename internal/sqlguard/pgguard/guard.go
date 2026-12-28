// Package pgguard checks statements on the parse tree PostgreSQL itself builds, before they reach a database:
// PostgreSQL's, and Databricks' where the two share their syntax.
package pgguard

import (
	"errors"
	"regexp"
	"slices"
	"sort"
	"strings"

	pg "github.com/pganalyze/pg_query_go/v6"
	pgquery "github.com/wasilibs/go-pgquery"

	"github.com/justmike1/arbetern/internal/sqlguard"
)

// MaxIDs is the most ids one lookup may ask for.
const MaxIDs = 20

var (
	errFound        = errors.New("found")
	defaultIDColumn = regexp.MustCompile(`(?i)^(id|.+_id)$`)
	builtinShared   = []string{"public", "information_schema"}
)

// Read data, change state or wait, outside what a read-only transaction stops.
var forbidden = map[string]bool{
	"pg_read_file": true, "pg_read_binary_file": true, "pg_stat_file": true, "pg_sleep": true, "pg_sleep_for": true,
	"pg_sleep_until": true, "pg_terminate_backend": true, "pg_cancel_backend": true, "pg_reload_conf": true,
	"pg_rotate_logfile": true, "pg_promote": true, "pg_switch_wal": true, "pg_create_restore_point": true,
	"pg_backup_start": true, "pg_backup_stop": true, "pg_start_backup": true, "pg_stop_backup": true,
	"set_config": true, "current_setting": true, "pg_logical_emit_message": true, "pg_notify": true,
	"pg_stat_statements_reset": true, "loread": true, "lowrite": true, "pg_import_system_collations": true,
}

// The *_to_xml family dumps a whole query, table or schema into one value, from SQL given as text and never parsed here.
var forbiddenPrefixes = []string{
	"pg_ls_", "lo_", "dblink", "pg_advisory", "pg_try_advisory", "pg_stat_reset", "pg_file_", "pg_replication_",
	"query_to_xml", "table_to_xml", "cursor_to_xml", "schema_to_xml", "database_to_xml",
}

// Options configures a Guard. Regular expressions match case-insensitively.
type Options struct {
	// SharedSchemas hold no single tenant's data; public and information_schema always count.
	SharedSchemas []string
	// IDColumn matches the columns a lookup may filter by; nil means id and *_id.
	IDColumn *regexp.Regexp
	// ConfigTenant names the configuration tables found in each tenant schema.
	ConfigTenant []string
	// ConfigShared names schema.table configuration tables outside the tenant schemas.
	ConfigShared []string
	// ConfigDenied maps a ConfigTenant or ConfigShared name to columns no statement may name.
	ConfigDenied map[string][]*regexp.Regexp
}

// Guard checks statements against one deployment's options. It is safe for concurrent use.
type Guard struct {
	shared       map[string]bool
	idColumn     *regexp.Regexp
	configTenant map[string]bool
	configShared map[string]bool
	configDenied map[string][]*regexp.Regexp
}

// New returns a Guard for o.
func New(o Options) *Guard {
	g := &Guard{
		shared:       set(append(slices.Clone(builtinShared), o.SharedSchemas...)),
		idColumn:     o.IDColumn,
		configTenant: set(o.ConfigTenant),
		configShared: set(o.ConfigShared),
		configDenied: map[string][]*regexp.Regexp{},
	}
	if g.idColumn == nil {
		g.idColumn = defaultIDColumn
	}
	for k, v := range o.ConfigDenied {
		g.configDenied[strings.ToLower(k)] = v
	}
	return g
}

func set(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[strings.ToLower(strings.TrimSpace(n))] = true
	}
	return out
}

// ConfigTables lists the configuration tables Config accepts, tenant tables as <tenant>.<table>.
func (g *Guard) ConfigTables() []string {
	var out []string
	for t := range g.configTenant {
		out = append(out, "<tenant>."+t)
	}
	for t := range g.configShared {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

type statement struct {
	sql    string
	root   *pg.Node
	sel    *pg.SelectStmt
	ctes   map[string]bool
	tables []table
}

type table struct {
	catalog, schema, name, alias string
}

func (t table) qualified() string {
	if t.schema == "" {
		return t.name
	}
	return t.schema + "." + t.name
}

func refuse(format string, args ...any) error {
	return sqlguard.Reject(sqlguard.Refused, format, args...)
}

// Select accepts one read-only SELECT that reads at most one tenant schema and no server state.
func (g *Guard) Select(sql string) (sqlguard.Checked, error) {
	st, err := g.parse(sql)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	return st.checked(0), nil
}

func (g *Guard) parse(sql string) (*statement, error) {
	st, err := parseSelect(sql)
	if err != nil {
		return nil, err
	}
	if err := st.inspect(postgresCall); err != nil {
		return nil, err
	}
	if err := g.scope(st); err != nil {
		return nil, err
	}
	return st, nil
}

func parseSelect(sql string) (*statement, error) {
	text := strings.TrimRight(strings.TrimSpace(sql), "; \t\r\n")
	if text == "" {
		return nil, refuse("the statement is empty")
	}
	tree, err := pgquery.Parse(text)
	if err != nil {
		return nil, refuse("the statement does not parse: %s", firstLine(err.Error()))
	}
	if n := len(tree.Stmts); n != 1 {
		return nil, refuse("expected one statement, found %d", n)
	}
	st := &statement{sql: text, root: tree.Stmts[0].Stmt, ctes: map[string]bool{}}
	if st.sel = st.root.GetSelectStmt(); st.sel == nil {
		return nil, refuse("only a SELECT is accepted")
	}
	return st, nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

// inspect refuses writes, locks and the calls allowed refuses anywhere in the tree, and records the tables it reads.
func (st *statement) inspect(allowed func(*pg.FuncCall) error) error {
	var tables []table
	err := first(st.root, func(n *pg.Node) error {
		switch {
		case n.GetInsertStmt() != nil, n.GetUpdateStmt() != nil, n.GetDeleteStmt() != nil, n.GetMergeStmt() != nil:
			return refuse("a statement that writes is not allowed, not even inside WITH")
		case n.GetSelectStmt() != nil:
			s := n.GetSelectStmt()
			if s.IntoClause != nil {
				return refuse("SELECT INTO writes a table")
			}
			if len(s.LockingClause) > 0 {
				return refuse("FOR UPDATE and FOR SHARE lock rows")
			}
		case n.GetCommonTableExpr() != nil:
			st.ctes[strings.ToLower(n.GetCommonTableExpr().Ctename)] = true
		case n.GetFuncCall() != nil:
			return allowed(n.GetFuncCall())
		case n.GetRangeVar() != nil:
			rv := n.GetRangeVar()
			t := table{catalog: strings.ToLower(rv.Catalogname), schema: strings.ToLower(rv.Schemaname), name: strings.ToLower(rv.Relname)}
			t.alias = t.name
			if rv.Alias != nil && rv.Alias.Aliasname != "" {
				t.alias = strings.ToLower(rv.Alias.Aliasname)
			}
			tables = append(tables, t)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, t := range tables {
		if t.schema == "" && st.ctes[t.name] {
			continue
		}
		st.tables = append(st.tables, t)
	}
	return nil
}

func postgresCall(fc *pg.FuncCall) error {
	if name := funcName(fc); listed(name, forbidden, forbiddenPrefixes) {
		return refuse("%s() is not allowed: it reaches outside a read-only query", name)
	}
	return nil
}

func listed(name string, names map[string]bool, prefixes []string) bool {
	return names[name] || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

// scope refuses server state (other sessions' SQL, locks, settings, roles, catalog internals) and a second tenant.
func (g *Guard) scope(st *statement) error {
	tenants := map[string]bool{}
	for _, t := range st.tables {
		switch {
		case t.schema == "pg_catalog" || t.schema == "pg_toast" || strings.HasPrefix(t.schema, "pg_temp"):
			return refuse("%s is server state, which is not available", t.qualified())
		case t.schema == "" && strings.HasPrefix(t.name, "pg_"):
			return refuse("%s is server state, which is not available", t.name)
		case t.schema != "" && !g.shared[t.schema]:
			tenants[t.schema] = true
		}
	}
	if len(tenants) > 1 {
		names := make([]string, 0, len(tenants))
		for t := range tenants {
			names = append(names, t)
		}
		sort.Strings(names)
		return refuse("reads %d tenant schemas (%s); one tenant per statement", len(names), strings.Join(names, ", "))
	}
	return nil
}

func (st *statement) checked(ids int) sqlguard.Checked {
	var names []string
	for _, t := range st.tables {
		names = append(names, t.qualified())
	}
	sort.Strings(names)
	return sqlguard.Checked{SQL: st.sql, Tables: slices.Compact(names), IDs: ids}
}

// Fingerprint identifies a statement's shape without its literal values, or by a hash when it does not parse.
func Fingerprint(sql string) string {
	fp, err := pgquery.Fingerprint(sql)
	if err != nil {
		return sqlguard.Fingerprint(sql)
	}
	return fp
}
