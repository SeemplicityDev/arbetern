// Package chguard checks ClickHouse statements on their parse tree before they reach a server.
package chguard

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	ch "github.com/AfterShip/clickhouse-sql-parser/parser"

	"github.com/justmike1/arbetern/internal/sqlguard"
)

// MaxIDs is the most ids one lookup may ask for.
const MaxIDs = 20

var defaultIDColumn = regexp.MustCompile(`(?i)^(id|.+_id)$`)

// ServerDatabases hold server state, such as other sessions' queries with their values.
var ServerDatabases = map[string]bool{"system": true, "information_schema": true}

// Scalar functions that read outside the tenant's tables, wait, run things, or reveal settings and roles.
var forbidden = map[string]bool{
	"sleep": true, "sleepeachrow": true, "joinget": true, "joingetornull": true, "initializeaggregation": true,
	"file": true, "url": true, "s3": true, "hdfs": true, "remote": true, "remotesecure": true, "cluster": true,
	"clusterallreplicas": true, "getmacro": true, "getserverport": true, "catboostevaluate": true,
	"evalmlmethod": true, "filesystemavailable": true, "filesystemcapacity": true, "filesystemunreserved": true,
	"currentprofiles": true, "enabledprofiles": true, "defaultprofiles": true, "currentroles": true,
	"enabledroles": true, "defaultroles": true, "getsetting": true, "getclienthttpheader": true,
}

// Options configures a Guard.
type Options struct {
	// SharedDatabases hold no single tenant's data.
	SharedDatabases []string
	// IDColumn matches the columns a lookup may filter by; nil means id and *_id.
	IDColumn *regexp.Regexp
}

// Guard checks statements against one deployment's options. It is safe for concurrent use.
type Guard struct {
	shared   map[string]bool
	idColumn *regexp.Regexp
}

// New returns a Guard for o.
func New(o Options) *Guard {
	g := &Guard{shared: map[string]bool{}, idColumn: o.IDColumn}
	for _, d := range o.SharedDatabases {
		g.shared[strings.ToLower(strings.TrimSpace(d))] = true
	}
	if g.idColumn == nil {
		g.idColumn = defaultIDColumn
	}
	return g
}

type statement struct {
	sql    string
	query  *ch.SelectQuery
	tables []table
}

type table struct {
	database, name, alias string
}

func (t table) qualified() string { return t.database + "." + t.name }

func refuse(format string, args ...any) error {
	return sqlguard.Reject(sqlguard.Refused, format, args...)
}

// Select accepts one SELECT over <database>.<table> names of one tenant, with no server state, table function, SETTINGS or FORMAT.
func (g *Guard) Select(sql string) (sqlguard.Checked, error) {
	st, err := g.parse(sql)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	return st.checked(0), nil
}

func (g *Guard) parse(sql string) (*statement, error) {
	text := strings.TrimRight(strings.TrimSpace(sql), "; \t\r\n")
	if text == "" {
		return nil, refuse("the statement is empty")
	}
	stmts, err := ch.NewParser(text).ParseStmts()
	if err != nil {
		return nil, refuse("the statement does not parse: %s", firstLine(err.Error()))
	}
	if len(stmts) != 1 {
		return nil, refuse("expected one statement, found %d", len(stmts))
	}
	q, ok := stmts[0].(*ch.SelectQuery)
	if !ok {
		return nil, refuse("only a SELECT is accepted")
	}
	st := &statement{sql: text, query: q}
	if err := st.inspect(); err != nil {
		return nil, err
	}
	if err := g.scope(st); err != nil {
		return nil, err
	}
	return st, nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

func (st *statement) inspect() error {
	ctes := map[string]bool{}
	var tables []table
	var err error
	ch.Walk(st.query, func(n ch.Expr) bool {
		switch n := n.(type) {
		case *ch.SelectQuery:
			if n.Settings != nil {
				err = refuse("a SETTINGS clause is not allowed; the tool sets the limits")
			} else if n.Format != nil {
				err = refuse("a FORMAT clause is not allowed; the tool sets the format")
			}
		case *ch.CTEStmt:
			if name, ok := n.Expr.(*ch.Ident); ok {
				ctes[strings.ToLower(name.Name)] = true
			}
		case *ch.FunctionExpr:
			if name := strings.ToLower(n.Name.Name); forbidden[name] || strings.HasPrefix(name, "dict") {
				err = refuse("%s() is not allowed", name)
			}
		case *ch.TableFunctionExpr:
			err = refuse("the table function %s is not allowed; read tables as <database>.<table>", ch.Format(n.Name))
		case *ch.TableExpr:
			t, ok := tableOf(n)
			if ok {
				tables = append(tables, t)
			}
		}
		return err == nil
	})
	if err != nil {
		return err
	}
	for _, t := range tables {
		if t.database == "" && ctes[t.name] {
			continue
		}
		if t.database == "" {
			return refuse("name the database: <database>.%s", t.name)
		}
		st.tables = append(st.tables, t)
	}
	return nil
}

func tableOf(te *ch.TableExpr) (table, bool) {
	expr, alias := te.Expr, ""
	if a, ok := expr.(*ch.AliasExpr); ok {
		expr = a.Expr
		if id, ok := a.Alias.(*ch.Ident); ok {
			alias = strings.ToLower(id.Name)
		}
	}
	id, ok := expr.(*ch.TableIdentifier)
	if !ok || id.Table == nil {
		return table{}, false
	}
	t := table{name: strings.ToLower(id.Table.Name)}
	if id.Database != nil {
		t.database = strings.ToLower(id.Database.Name)
	}
	t.alias = alias
	if t.alias == "" {
		t.alias = t.name
	}
	return t, true
}

func (g *Guard) scope(st *statement) error {
	tenants := map[string]bool{}
	for _, t := range st.tables {
		if ServerDatabases[t.database] {
			return refuse("%s is server state, which is not available", t.database)
		}
		if !g.shared[t.database] {
			tenants[t.database] = true
		}
	}
	if len(tenants) > 1 {
		names := make([]string, 0, len(tenants))
		for d := range tenants {
			names = append(names, d)
		}
		sort.Strings(names)
		return refuse("reads %d databases (%s); one tenant database per statement", len(names), strings.Join(names, ", "))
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
