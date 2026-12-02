package chguard

import (
	"slices"
	"strconv"
	"strings"

	ch "github.com/AfterShip/clickhouse-sql-parser/parser"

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
	q := st.query
	if q.With != nil || q.InnerQuery != nil || q.UnionAll != nil || q.UnionDistinct != nil || q.Except != nil || q.Intersect != nil {
		return sqlguard.Checked{}, notLookup("one plain SELECT only: no WITH, UNION or parentheses")
	}
	ch.Walk(q, func(n ch.Expr) bool {
		switch n := n.(type) {
		case *ch.SelectQuery:
			if n != q {
				err = notLookup("subqueries are not allowed")
			}
		case *ch.SubQuery:
			err = notLookup("subqueries are not allowed")
		case *ch.WindowFunctionExpr:
			err = notLookup("aggregates and window functions are not allowed")
		case *ch.FunctionExpr:
			switch {
			case isAggregate(n.Name.Name) || isCollecting(n.Name.Name):
				err = notLookup("aggregates and window functions are not allowed")
			case strings.EqualFold(n.Name.Name, "columns"):
				err = notLookup("name the columns; COLUMNS() is not allowed")
			}
		case *ch.Ident:
			if n.Name == "*" {
				err = notLookup("name the columns; * is not allowed")
			}
		case *ch.NestedIdentifier:
			if n.DotIdent != nil && n.DotIdent.Name == "*" {
				err = notLookup("name the columns; * is not allowed")
			}
		case *ch.JoinExpr:
			if slices.Contains(n.Modifiers, "ARRAY") {
				err = notLookup("ARRAY JOIN is not allowed; join tables only")
			}
		case *ch.JoinTableExpr:
			if n.SampleRatio != nil {
				err = notLookup("SAMPLE is not allowed")
			}
		}
		return err == nil
	})
	if err != nil {
		return sqlguard.Checked{}, err
	}
	for _, item := range q.SelectItems {
		if len(item.Modifiers) > 0 {
			return sqlguard.Checked{}, notLookup("%s modifiers are not allowed", ch.Format(item.Modifiers[0].Name))
		}
	}
	switch {
	case q.GroupBy != nil || q.Having != nil:
		return sqlguard.Checked{}, notLookup("GROUP BY and HAVING are not allowed")
	case q.LimitBy != nil:
		return sqlguard.Checked{}, notLookup("LIMIT BY is not allowed")
	case q.Limit != nil && q.Limit.Offset != nil:
		return sqlguard.Checked{}, notLookup("OFFSET is not allowed")
	case q.Limit != nil && !smallLimit(q.Limit.Limit):
		return sqlguard.Checked{}, notLookup("LIMIT must be a number up to %d", MaxIDs)
	case q.From == nil:
		return sqlguard.Checked{}, notLookup("the first FROM item must be a table")
	}
	main, err := joinChain(q.From.Expr)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	var predicates []ch.Expr
	if q.Where != nil {
		predicates = append(predicates, conjuncts(q.Where.Expr)...)
	}
	if q.Prewhere != nil {
		predicates = append(predicates, conjuncts(q.Prewhere.Expr)...)
	}
	ids := 0
	for _, p := range predicates {
		ids = max(ids, g.idFilter(p, main))
	}
	if ids == 0 {
		return sqlguard.Checked{}, notLookup("filter %s by its id: <id column> = <value> or IN (<values>)", main.qualified())
	}
	if ids > MaxIDs {
		return sqlguard.Checked{}, notLookup("%d ids; at most %d per call", ids, MaxIDs)
	}
	return st.checked(ids), nil
}

func smallLimit(e ch.Expr) bool {
	num, ok := e.(*ch.NumberLiteral)
	if !ok {
		return false
	}
	n, err := strconv.Atoi(num.Literal)
	return err == nil && n >= 0 && n <= MaxIDs
}

// joinChain returns the first table of a FROM clause whose joins each name a table and an equality of columns.
func joinChain(e ch.Expr) (table, error) {
	first, rest := e, ch.Expr(nil)
	if j, ok := e.(*ch.JoinExpr); ok {
		first, rest = j.Left, j.Right
	}
	main, err := joinedTable(first)
	if err != nil {
		return table{}, notLookup("the first FROM item must be a table")
	}
	for rest != nil {
		j, ok := rest.(*ch.JoinExpr)
		if !ok || len(j.Modifiers) == 0 {
			return table{}, notLookup("read one table, joining others with JOIN … ON, not commas")
		}
		if _, err := joinedTable(j.Left); err != nil {
			return table{}, err
		}
		if !onEquality(j.Constraints) {
			return table{}, notLookup("each join needs ON <column> = <column expression>")
		}
		rest = j.Right
	}
	return main, nil
}

func joinedTable(e ch.Expr) (table, error) {
	if jt, ok := e.(*ch.JoinTableExpr); ok && jt.Table != nil {
		if t, ok := tableOf(jt.Table); ok {
			return t, nil
		}
	}
	return table{}, notLookup("join tables only")
}

func onEquality(c ch.Expr) bool {
	switch c := c.(type) {
	case *ch.UsingClause:
		return c.Using != nil && len(c.Using.Items) > 0
	case *ch.OnClause:
		if c.On == nil {
			return false
		}
		for _, item := range c.On.Items {
			for _, p := range conjuncts(item) {
				if equalsColumn(p) {
					return true
				}
			}
		}
	}
	return false
}

func conjuncts(e ch.Expr) []ch.Expr {
	switch n := e.(type) {
	case *ch.ColumnExpr:
		return conjuncts(n.Expr)
	case *ch.BinaryOperation:
		if strings.EqualFold(string(n.Operation), "AND") {
			return append(conjuncts(n.LeftExpr), conjuncts(n.RightExpr)...)
		}
	}
	return []ch.Expr{e}
}

func isColumn(e ch.Expr) bool {
	switch e.(type) {
	case *ch.Ident, *ch.Path, *ch.NestedIdentifier:
		return true
	}
	return false
}

func hasColumn(e ch.Expr) bool {
	_, found := ch.Find(e, isColumn)
	return found
}

func equalsColumn(e ch.Expr) bool {
	b, ok := e.(*ch.BinaryOperation)
	if !ok || b.Operation != "=" {
		return false
	}
	return (isColumn(b.LeftExpr) && hasColumn(b.RightExpr)) || (isColumn(b.RightExpr) && hasColumn(b.LeftExpr))
}

func isLiteral(e ch.Expr) bool {
	switch n := e.(type) {
	case *ch.ColumnExpr:
		return isLiteral(n.Expr)
	case *ch.NumberLiteral, *ch.StringLiteral:
		return true
	case *ch.NegateExpr:
		return isLiteral(n.Expr)
	}
	return false
}

// idFilter returns how many ids p asks for when it is <main>.<id column> = <literal> or IN (<literals>), else 0.
func (g *Guard) idFilter(p ch.Expr, main table) int {
	b, ok := p.(*ch.BinaryOperation)
	if !ok {
		return 0
	}
	var column ch.Expr
	var values []ch.Expr
	switch b.Operation {
	case "=":
		column, values = b.LeftExpr, []ch.Expr{b.RightExpr}
		if !isColumn(column) {
			column, values = b.RightExpr, []ch.Expr{b.LeftExpr}
		}
	case "IN":
		column = b.LeftExpr
		switch list := b.RightExpr.(type) {
		case *ch.ParamExprList:
			if list.Items != nil {
				values = list.Items.Items
			}
		case *ch.ArrayParamList:
			if list.Items != nil {
				values = list.Items.Items
			}
		}
	default:
		return 0
	}
	if !g.idColumnOf(column, main) || len(values) == 0 {
		return 0
	}
	for _, v := range values {
		if !isLiteral(v) {
			return 0
		}
	}
	return len(values)
}

func (g *Guard) idColumnOf(e ch.Expr, main table) bool {
	switch c := e.(type) {
	case *ch.Ident:
		return g.idColumn.MatchString(c.Name)
	case *ch.Path:
		if len(c.Fields) != 2 {
			return false
		}
		return strings.EqualFold(c.Fields[0].Name, main.alias) && g.idColumn.MatchString(c.Fields[1].Name)
	case *ch.NestedIdentifier:
		if c.DotIdent == nil {
			return false
		}
		return strings.EqualFold(c.Ident.Name, main.alias) && g.idColumn.MatchString(c.DotIdent.Name)
	}
	return false
}
