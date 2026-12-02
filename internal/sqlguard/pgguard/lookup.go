package pgguard

import (
	"strings"

	pg "github.com/pganalyze/pg_query_go/v6"

	"github.com/justmike1/arbetern/internal/sqlguard"
)

func notLookup(format string, args ...any) error {
	return sqlguard.Reject(sqlguard.NotLookup, format, args...)
}

// Lookup accepts one plain SELECT that reads at most MaxIDs rows by id of its first table, joining others on equal columns.
func (g *Guard) Lookup(sql string) (sqlguard.Checked, error) {
	st, err := g.parse(sql)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	sel := st.sel
	if sel.WithClause != nil || sel.Op != pg.SetOperation_SETOP_NONE || len(sel.ValuesLists) > 0 {
		return sqlguard.Checked{}, notLookup("one plain SELECT only: no WITH, UNION or VALUES")
	}
	err = first(st.root, func(n *pg.Node) error {
		switch {
		case n != st.root && n.GetSelectStmt() != nil, n.GetSubLink() != nil, n.GetRangeSubselect() != nil:
			return notLookup("subqueries are not allowed")
		case n.GetFuncCall() != nil:
			fc := n.GetFuncCall()
			if fc.Over != nil || isAggregate(fc) || collecting[funcName(fc)] {
				return notLookup("aggregates and window functions are not allowed")
			}
		case n.GetJsonArrayAgg() != nil, n.GetJsonObjectAgg() != nil:
			return notLookup("aggregates and window functions are not allowed")
		case n.GetColumnRef() != nil:
			if _, star := columnNames(n.GetColumnRef()); star {
				return notLookup("name the columns; * is not allowed")
			}
		case n.GetRangeFunction() != nil, n.GetRangeTableFunc() != nil:
			return notLookup("read tables only, not functions")
		}
		return nil
	})
	if err != nil {
		return sqlguard.Checked{}, err
	}
	switch {
	case len(sel.GroupClause) > 0, sel.HavingClause != nil:
		return sqlguard.Checked{}, notLookup("GROUP BY and HAVING are not allowed")
	case sel.LimitOffset != nil:
		return sqlguard.Checked{}, notLookup("OFFSET is not allowed")
	case sel.LimitCount != nil && !smallLimit(sel.LimitCount):
		return sqlguard.Checked{}, notLookup("LIMIT must be a number up to %d", MaxIDs)
	}
	if len(sel.FromClause) != 1 {
		return sqlguard.Checked{}, notLookup("read one table, joining others with JOIN … ON, not commas")
	}
	main, err := joinTree(sel.FromClause[0])
	if err != nil {
		return sqlguard.Checked{}, err
	}
	ids := 0
	for _, p := range conjuncts(sel.WhereClause) {
		ids = max(ids, g.idFilter(p, main))
	}
	if ids == 0 {
		return sqlguard.Checked{}, notLookup("filter %s by its id: <id column> = <value> or IN (<values>)", main.qualified())
	}
	if ids > MaxIDs {
		return sqlguard.Checked{}, notLookup("%d ids; at most %d per call", ids, MaxIDs)
	}
	if err := wholeRows(st, sqlguard.NotLookup); err != nil {
		return sqlguard.Checked{}, err
	}
	return st.checked(ids), nil
}

func smallLimit(n *pg.Node) bool {
	c := n.GetAConst()
	return c != nil && c.GetIval() != nil && c.GetIval().GetIval() >= 0 && c.GetIval().GetIval() <= MaxIDs
}

// joinTree returns the first table of a FROM item whose joins each name a table and an equality of columns.
func joinTree(n *pg.Node) (table, error) {
	if rv := n.GetRangeVar(); rv != nil {
		t := table{schema: strings.ToLower(rv.Schemaname), name: strings.ToLower(rv.Relname)}
		t.alias = t.name
		if rv.Alias != nil && rv.Alias.Aliasname != "" {
			t.alias = strings.ToLower(rv.Alias.Aliasname)
		}
		return t, nil
	}
	j := n.GetJoinExpr()
	if j == nil {
		return table{}, notLookup("the first FROM item must be a table")
	}
	if j.IsNatural {
		return table{}, notLookup("NATURAL JOIN is not allowed; join on named columns")
	}
	right := j.Rarg.GetRangeVar()
	if right == nil && j.Rarg.GetJoinExpr() == nil {
		return table{}, notLookup("join tables only")
	}
	if len(j.UsingClause) == 0 && !onEquality(j.Quals) {
		return table{}, notLookup("each join needs ON <column> = <column expression>")
	}
	if j.Rarg.GetJoinExpr() != nil {
		if _, err := joinTree(j.Rarg); err != nil {
			return table{}, err
		}
	}
	return joinTree(j.Larg)
}

func onEquality(quals *pg.Node) bool {
	for _, c := range conjuncts(quals) {
		if equalsColumn(c) {
			return true
		}
	}
	return false
}

// idFilter returns how many ids p asks for when it is <main>.<id column> = <literal> or IN (<literals>), else 0.
func (g *Guard) idFilter(p *pg.Node, main table) int {
	e := p.GetAExpr()
	if e == nil {
		return 0
	}
	var column *pg.Node
	var values []*pg.Node
	switch {
	case isOperator(e, pg.A_Expr_Kind_AEXPR_OP, "="):
		column, values = e.Lexpr, []*pg.Node{e.Rexpr}
		if column.GetColumnRef() == nil {
			column, values = e.Rexpr, []*pg.Node{e.Lexpr}
		}
	case isOperator(e, pg.A_Expr_Kind_AEXPR_IN, "="):
		column, values = e.Lexpr, e.Rexpr.GetList().GetItems()
	default:
		return 0
	}
	cr := column.GetColumnRef()
	if cr == nil {
		return 0
	}
	names, star := columnNames(cr)
	if star || len(names) == 0 || len(names) > 2 || !g.idColumn.MatchString(names[len(names)-1]) {
		return 0
	}
	if len(names) == 2 && names[0] != main.alias {
		return 0
	}
	if len(values) == 0 {
		return 0
	}
	for _, v := range values {
		if !literal(v) {
			return 0
		}
	}
	return len(values)
}

// wholeRows refuses a bare table or CTE name used as a value, which returns its whole row (row_to_json(t), t::text).
func wholeRows(st *statement, code sqlguard.Code) error {
	names := map[string]bool{}
	for _, t := range st.tables {
		names[t.alias] = true
	}
	for c := range st.ctes {
		names[c] = true
	}
	return first(st.root, func(n *pg.Node) error {
		if cr := n.GetColumnRef(); cr != nil {
			if parts, star := columnNames(cr); !star && len(parts) == 1 && names[parts[0]] {
				return sqlguard.Reject(code, "%s is a whole row; name its columns", parts[0])
			}
		}
		return nil
	})
}
