package chguard

import (
	"strconv"
	"strings"

	ch "github.com/AfterShip/clickhouse-sql-parser/parser"

	"github.com/justmike1/arbetern/internal/sqlguard"
)

// Aggregates that reduce their inputs to one value, before combinators. Every quantile* and median* is one too.
var aggregates = map[string]bool{
	"count": true, "sum": true, "avg": true, "min": true, "max": true, "any": true, "anylast": true, "anyheavy": true,
	"any_value": true, "first_value": true, "last_value": true, "argmin": true, "argmax": true, "uniq": true,
	"uniqexact": true, "uniqcombined": true, "uniqcombined64": true, "uniqhll12": true, "uniqtheta": true,
	"uniqupto": true, "stddevpop": true, "stddevsamp": true, "varpop": true, "varsamp": true, "stddevpopstable": true,
	"stddevsampstable": true, "varpopstable": true, "varsampstable": true, "covarpop": true, "covarsamp": true,
	"covarpopstable": true, "covarsampstable": true, "corr": true, "corrstable": true, "skewpop": true,
	"skewsamp": true, "kurtpop": true, "kurtsamp": true, "entropy": true, "avgweighted": true, "sumwithoverflow": true,
	"sumkahan": true, "sumcount": true, "deltasum": true, "deltasumtimestamp": true, "exponentialmovingaverage": true,
	"intervallengthsum": true, "maxintersections": true, "maxintersectionsposition": true, "rankcorr": true,
	"simplelinearregression": true, "boundingratio": true, "singlevalueornull": true, "retention": true,
	"windowfunnel": true, "sequencematch": true, "sequencecount": true, "groupbitand": true, "groupbitor": true,
	"groupbitxor": true, "groupbitmap": true, "theilsu": true, "cramersv": true, "cramersvbiascorrected": true,
	"contingency": true, "meanztest": true, "studentttest": true, "welchttest": true, "mannwhitneyutest": true,
	"kolmogorovsmirnovtest": true, "histogram": true, "sparkbar": true, "grouping": true,
}

// Combinators keep an aggregate an aggregate; -State and friends are refused as collecting.
var combinators = []string{"ordefault", "ornull", "foreach", "distinct", "resample", "argmin", "argmax", "array", "merge", "if"}

// Aggregates that return their inputs; every -State is refused too, as its serialized state holds them.
var collectingPrefixes = []string{
	"grouparray", "groupuniqarray", "groupconcat", "group_concat", "topk", "approx_top", "summap", "minmap", "maxmap",
	"avgmap", "largesttrianglethreebuckets", "lttb", "flamegraph",
}

func isAggregate(name string) bool {
	n := strings.ToLower(name)
	for {
		if aggregates[n] || strings.HasPrefix(n, "quantile") || strings.HasPrefix(n, "median") {
			return true
		}
		stripped := false
		for _, c := range combinators {
			if len(n) > len(c) && strings.HasSuffix(n, c) {
				n, stripped = n[:len(n)-len(c)], true
				break
			}
		}
		if !stripped {
			return false
		}
	}
}

func isCollecting(name string) bool {
	n := strings.ToLower(name)
	if strings.HasSuffix(n, "state") {
		return true
	}
	for _, p := range collectingPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

func notAggregate(format string, args ...any) error {
	return sqlguard.Reject(sqlguard.NotAggregate, format, args...)
}

// Aggregate accepts a Select whose every output column is an aggregate or a GROUP BY key.
func (g *Guard) Aggregate(sql string) (sqlguard.Checked, error) {
	st, err := g.parse(sql)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	// Anywhere, CTEs and subqueries included: an inner groupArray under an outer any() still returns the column.
	ch.Walk(st.query, func(n ch.Expr) bool {
		switch n := n.(type) {
		case *ch.WindowFunctionExpr:
			err = notAggregate("window functions are not allowed")
		case *ch.FunctionExpr:
			if isCollecting(n.Name.Name) {
				err = notAggregate("%s() returns its inputs", n.Name.Name)
			} else if strings.EqualFold(n.Name.Name, "columns") {
				err = notAggregate("COLUMNS() returns rows; name aggregates")
			}
		}
		return err == nil
	})
	if err != nil {
		return sqlguard.Checked{}, err
	}
	for _, q := range outerSelects(st.query) {
		if err := checkProjection(q); err != nil {
			return sqlguard.Checked{}, err
		}
	}
	return st.checked(0), nil
}

// outerSelects returns the SELECTs whose rows are the result: each side of a set operation.
func outerSelects(q *ch.SelectQuery) []*ch.SelectQuery {
	var out []*ch.SelectQuery
	if q.InnerQuery != nil {
		out = outerSelects(q.InnerQuery)
	} else {
		out = []*ch.SelectQuery{q}
	}
	for _, next := range []*ch.SelectQuery{q.UnionAll, q.UnionDistinct, q.Except, q.Intersect} {
		if next != nil {
			out = append(out, outerSelects(next)...)
		}
	}
	return out
}

func checkProjection(q *ch.SelectQuery) error {
	keys, err := groupKeys(q)
	if err != nil {
		return err
	}
	for _, item := range q.SelectItems {
		if len(item.Modifiers) > 0 {
			return notAggregate("%s modifiers are not allowed", ch.Format(item.Modifiers[0].Name))
		}
		if keys[ch.Format(item.Expr)] {
			continue
		}
		if err := rowShaped(item.Expr); err != nil {
			return err
		}
		if err := covered(item.Expr, keys, nil); err != nil {
			return err
		}
	}
	return nil
}

// rowShaped refuses a subquery anywhere in an output column, and a * outside count(*).
func rowShaped(e ch.Expr) error {
	var err error
	ch.Walk(e, func(n ch.Expr) bool {
		switch n := n.(type) {
		case *ch.SubQuery, *ch.SelectQuery:
			err = notAggregate("a subquery in the select list is not allowed")
		case *ch.FunctionExpr:
			return !strings.EqualFold(n.Name.Name, "count")
		case *ch.Ident:
			if n.Name == "*" {
				err = notAggregate("* returns rows; use count() or name aggregates")
			}
		case *ch.NestedIdentifier:
			if n.DotIdent != nil && n.DotIdent.Name == "*" {
				err = notAggregate("%s returns rows", ch.Format(n))
			}
		}
		return err == nil
	})
	return err
}

// Lambda parameters, function names, cast types and interval units are identifiers, not columns.
func covered(e ch.Expr, keys, bound map[string]bool) error {
	var err error
	ch.Walk(e, func(n ch.Expr) bool {
		if err != nil || keys[ch.Format(n)] {
			return false
		}
		switch n := n.(type) {
		case *ch.FunctionExpr:
			if !isAggregate(n.Name.Name) && n.Params != nil {
				err = covered(n.Params, keys, bound)
			}
			return false
		case *ch.BinaryOperation:
			if n.Operation == "->" {
				err = covered(n.RightExpr, keys, withParams(bound, n.LeftExpr))
				return false
			}
		case *ch.CastExpr:
			err = covered(n.Expr, keys, bound)
			return false
		case *ch.IntervalExpr:
			err = covered(n.Expr, keys, bound)
			return false
		case *ch.ColumnExpr:
			err = covered(n.Expr, keys, bound)
			return false
		case *ch.Ident:
			if !bound[strings.ToLower(n.Name)] {
				err = notAggregate("column %s is neither aggregated nor in GROUP BY", n.Name)
			}
			return false
		case *ch.Path, *ch.NestedIdentifier:
			err = notAggregate("column %s is neither aggregated nor in GROUP BY", ch.Format(n))
			return false
		}
		return true
	})
	return err
}

func withParams(bound map[string]bool, params ch.Expr) map[string]bool {
	out := map[string]bool{}
	for k := range bound {
		out[k] = true
	}
	ch.Walk(params, func(n ch.Expr) bool {
		if id, ok := n.(*ch.Ident); ok {
			out[strings.ToLower(id.Name)] = true
		}
		return true
	})
	return out
}

func groupKeys(q *ch.SelectQuery) (map[string]bool, error) {
	keys := map[string]bool{}
	if q.GroupBy == nil {
		return keys, nil
	}
	aliases := map[string]ch.Expr{}
	for _, item := range q.SelectItems {
		if item.Alias != nil {
			aliases[item.Alias.Name] = item.Expr
		}
	}
	var leaves []ch.Expr
	flatten(q.GroupBy.Expr, &leaves)
	for _, e := range leaves {
		if num, ok := e.(*ch.NumberLiteral); ok {
			i, err := strconv.Atoi(num.Literal)
			if err != nil || i < 1 || i > len(q.SelectItems) {
				return nil, notAggregate("GROUP BY %s is out of range", num.Literal)
			}
			keys[ch.Format(q.SelectItems[i-1].Expr)] = true
			continue
		}
		if id, ok := e.(*ch.Ident); ok {
			if v, ok := aliases[id.Name]; ok {
				keys[ch.Format(v)] = true
			}
		}
		keys[ch.Format(e)] = true
	}
	return keys, nil
}

func flatten(e ch.Expr, out *[]ch.Expr) {
	switch n := e.(type) {
	case nil:
	case *ch.ColumnExprList:
		for _, item := range n.Items {
			flatten(item, out)
		}
	case *ch.ParamExprList:
		if n.Items != nil {
			flatten(n.Items, out)
		}
	case *ch.ColumnExpr:
		flatten(n.Expr, out)
	default:
		*out = append(*out, e)
	}
}
