package pgguard

import (
	pg "github.com/pganalyze/pg_query_go/v6"

	"github.com/justmike1/arbetern/internal/sqlguard"
)

// Built-in aggregates that reduce their inputs to one value. A function not listed here covers no column.
var aggregates = map[string]bool{
	"avg": true, "bit_and": true, "bit_or": true, "bit_xor": true, "bool_and": true, "bool_or": true, "count": true,
	"every": true, "max": true, "min": true, "sum": true, "any_value": true, "corr": true, "covar_pop": true,
	"covar_samp": true, "regr_avgx": true, "regr_avgy": true, "regr_count": true, "regr_intercept": true,
	"regr_r2": true, "regr_slope": true, "regr_sxx": true, "regr_sxy": true, "regr_syy": true, "stddev": true,
	"stddev_pop": true, "stddev_samp": true, "variance": true, "var_pop": true, "var_samp": true, "mode": true,
	"percentile_cont": true, "percentile_disc": true, "rank": true, "dense_rank": true, "percent_rank": true,
	"cume_dist": true, "grouping": true,
}

// Aggregates that return their inputs, so one row can carry a whole column.
var collecting = map[string]bool{
	"array_agg": true, "string_agg": true, "json_agg": true, "jsonb_agg": true, "json_agg_strict": true,
	"jsonb_agg_strict": true, "json_object_agg": true, "jsonb_object_agg": true, "json_object_agg_strict": true,
	"jsonb_object_agg_strict": true, "json_object_agg_unique": true, "jsonb_object_agg_unique": true,
	"json_object_agg_unique_strict": true, "jsonb_object_agg_unique_strict": true, "json_objectagg": true,
	"json_arrayagg": true, "xmlagg": true, "range_agg": true, "multirange_agg": true, "group_concat": true,
	"listagg": true,
}

// vocabulary names the functions the aggregate rule turns on, in one dialect.
type vocabulary struct {
	aggregate  func(*pg.FuncCall) bool
	collecting map[string]bool
}

var postgresWords = vocabulary{aggregate: isAggregate, collecting: collecting}

func notAggregate(format string, args ...any) error {
	return sqlguard.Reject(sqlguard.NotAggregate, format, args...)
}

// Aggregate accepts a Select whose every output column is an aggregate or a GROUP BY key.
func (g *Guard) Aggregate(sql string) (sqlguard.Checked, error) {
	st, err := g.parse(sql)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	if err := st.aggregates(postgresWords); err != nil {
		return sqlguard.Checked{}, err
	}
	return st.checked(0), nil
}

func (st *statement) aggregates(v vocabulary) error {
	// Anywhere, CTEs and subqueries included: an inner string_agg under an outer max() still returns the column.
	err := first(st.root, func(n *pg.Node) error {
		if fc := n.GetFuncCall(); fc != nil {
			if fc.Over != nil {
				return notAggregate("window functions are not allowed")
			}
			if name := funcName(fc); v.collecting[name] {
				return notAggregate("%s() returns its inputs", name)
			}
		}
		if n.GetJsonArrayAgg() != nil || n.GetJsonObjectAgg() != nil {
			return notAggregate("JSON_ARRAYAGG and JSON_OBJECTAGG return their inputs")
		}
		if sl := n.GetSubLink(); sl != nil && sl.SubLinkType == pg.SubLinkType_ARRAY_SUBLINK {
			return notAggregate("ARRAY(subquery) returns its inputs")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, sel := range outerSelects(st.sel) {
		if err := v.checkProjection(sel); err != nil {
			return err
		}
	}
	return nil
}

// outerSelects returns the SELECTs whose rows are the result: each side of a UNION, INTERSECT or EXCEPT.
func outerSelects(sel *pg.SelectStmt) []*pg.SelectStmt {
	if sel.Op == pg.SetOperation_SETOP_NONE {
		return []*pg.SelectStmt{sel}
	}
	return append(outerSelects(sel.Larg), outerSelects(sel.Rarg)...)
}

func (v vocabulary) checkProjection(sel *pg.SelectStmt) error {
	keys, err := groupKeys(sel)
	if err != nil {
		return err
	}
	for _, target := range sel.TargetList {
		val := target.GetResTarget().GetVal()
		if keys[key(val)] {
			continue
		}
		err := first(val, func(n *pg.Node) error {
			if n.GetSubLink() != nil {
				return notAggregate("a subquery in the select list is not allowed")
			}
			if cr := n.GetColumnRef(); cr != nil {
				if _, star := columnNames(cr); star {
					return notAggregate("%s returns rows; use count(*) or name aggregates", columnText(cr))
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err := v.covered(val, keys); err != nil {
			return err
		}
	}
	return nil
}

// covered refuses a column that is neither inside an aggregate nor inside a GROUP BY key.
func (v vocabulary) covered(val *pg.Node, keys map[string]bool) error {
	var err error
	walk(val, func(n *pg.Node) bool {
		if err != nil || keys[key(n)] {
			return false
		}
		if fc := n.GetFuncCall(); fc != nil && v.aggregate(fc) {
			return false
		}
		if cr := n.GetColumnRef(); cr != nil {
			err = notAggregate("column %s is neither aggregated nor in GROUP BY", columnText(cr))
			return false
		}
		return true
	})
	return err
}

func isAggregate(fc *pg.FuncCall) bool {
	return fc.AggStar || fc.AggWithinGroup || fc.AggDistinct || fc.AggFilter != nil || len(fc.AggOrder) > 0 ||
		aggregates[funcName(fc)]
}

func groupKeys(sel *pg.SelectStmt) (map[string]bool, error) {
	keys := map[string]bool{}
	aliases := map[string]*pg.Node{}
	for _, t := range sel.TargetList {
		if rt := t.GetResTarget(); rt.GetName() != "" {
			aliases[rt.GetName()] = rt.GetVal()
		}
	}
	var add func(*pg.Node) error
	add = func(n *pg.Node) error {
		if gs := n.GetGroupingSet(); gs != nil {
			for _, c := range gs.Content {
				if err := add(c); err != nil {
					return err
				}
			}
			return nil
		}
		if row := n.GetRowExpr(); row != nil {
			for _, a := range row.Args {
				if err := add(a); err != nil {
					return err
				}
			}
		}
		if c := n.GetAConst(); c != nil && c.GetIval() != nil {
			i := int(c.GetIval().GetIval())
			if i < 1 || i > len(sel.TargetList) {
				return notAggregate("GROUP BY %d is out of range", i)
			}
			keys[key(sel.TargetList[i-1].GetResTarget().GetVal())] = true
			return nil
		}
		if cr := n.GetColumnRef(); cr != nil && len(cr.Fields) == 1 {
			if v, ok := aliases[cr.Fields[0].GetString_().GetSval()]; ok {
				keys[key(v)] = true
			}
		}
		keys[key(n)] = true
		return nil
	}
	for _, n := range sel.GroupClause {
		if err := add(n); err != nil {
			return nil, err
		}
	}
	return keys, nil
}
