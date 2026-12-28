package pgguard

import (
	"maps"
	"slices"
	"strings"
	"unicode"

	pg "github.com/pganalyze/pg_query_go/v6"

	"github.com/justmike1/arbetern/internal/sqlguard"
)

// Databricks' own aggregates that reduce their inputs to one value, and the ones it shares with PostgreSQL.
var databricksAggregates = extend(aggregates,
	"approx_count_distinct", "approx_percentile", "percentile_approx", "percentile", "median", "count_if", "try_sum",
	"try_avg", "max_by", "min_by", "first", "last", "first_value", "last_value", "mean", "std", "skewness", "kurtosis",
	"grouping_id")

var databricksWords = vocabulary{
	aggregate: func(fc *pg.FuncCall) bool { return databricksAggregates[funcName(fc)] },
	collecting: extend(collecting, "collect_list", "collect_set", "approx_top_k", "approx_top_k_accumulate",
		"approx_top_k_combine", "histogram_numeric", "bitmap_construct_agg"),
}

// Functions that reach files, networks, models, secrets or code, or that name a column or table by a string.
var databricksForbidden = extend(nil,
	"http_request", "remote_query", "secret", "try_secret", "list_secrets", "java_method", "reflect", "try_reflect",
	"vector_search", "identifier")

var databricksForbiddenPrefixes = []string{"ai_", "read_"}

// Table functions that read nothing but their arguments.
var databricksGenerators = extend(nil, "explode", "explode_outer", "posexplode", "posexplode_outer", "inline", "inline_outer")

func extend(names map[string]bool, more ...string) map[string]bool {
	out := maps.Clone(names)
	if out == nil {
		out = map[string]bool{}
	}
	for _, n := range more {
		out[n] = true
	}
	return out
}

// Databricks checks statements that read only the given catalogs. It is safe for concurrent use.
type Databricks struct{ catalogs map[string]bool }

// NewDatabricks returns a guard for statements over catalogs.
func NewDatabricks(catalogs []string) *Databricks { return &Databricks{catalogs: set(catalogs)} }

// Reads reports whether statements may read catalog.
func (d *Databricks) Reads(catalog string) bool { return d.catalogs[strings.ToLower(catalog)] }

// Aggregate accepts one SELECT over <catalog>.<schema>.<table> names whose every output column is an aggregate or a GROUP BY key.
func (d *Databricks) Aggregate(sql string) (sqlguard.Checked, error) {
	if strings.ContainsFunc(sql, ambiguous) {
		return sqlguard.Checked{}, refuse("backslashes, backticks, double quotes and non-ASCII spaces are not allowed; write text in single quotes and names bare")
	}
	st, err := parseSelect(sql)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	if err := st.inspect(databricksCall); err != nil {
		return sqlguard.Checked{}, err
	}
	if err := d.scope(st); err != nil {
		return sqlguard.Checked{}, err
	}
	if err := st.aggregates(databricksWords); err != nil {
		return sqlguard.Checked{}, err
	}
	return st.checked(0), nil
}

// PostgreSQL's lexer and Databricks' read these differently, so the statement checked would not be the one that runs.
func ambiguous(r rune) bool {
	return r == '\\' || r == '`' || r == '"' || r > unicode.MaxASCII && unicode.IsSpace(r)
}

func databricksCall(fc *pg.FuncCall) error {
	name := funcName(fc)
	switch {
	// SUBSTRING(a FROM 1) and its like parse as pg_catalog functions; any other qualified name is a user's function.
	case len(fc.Funcname) > 1 && fc.Funcname[0].GetString_().GetSval() != "pg_catalog":
		return refuse("the user-defined function %s() is not allowed", name)
	case listed(name, databricksForbidden, databricksForbiddenPrefixes):
		return refuse("%s() is not allowed: it reaches outside the query", name)
	// Databricks expands f(*) to every column, whatever f is.
	case fc.AggStar && name != "count":
		return notAggregate("%s(*) returns rows; use count(*)", name)
	case (name == "max_by" || name == "min_by") && len(fc.Args) > 2:
		return notAggregate("%s() with a third argument returns that many inputs", name)
	}
	return nil
}

func (d *Databricks) scope(st *statement) error {
	for _, t := range st.tables {
		switch {
		case t.catalog == "" || !d.catalogs[t.catalog]:
			return refuse("name each table as <catalog>.<schema>.<table>, in catalog %s", strings.Join(slices.Sorted(maps.Keys(d.catalogs)), " or "))
		case t.schema == "information_schema":
			return refuse("information_schema is not available; the schema tool lists schemas, tables and columns")
		}
	}
	return first(st.root, func(n *pg.Node) error {
		if n.GetRangeTableFunc() != nil || n.GetJsonTable() != nil {
			return refuse("table functions are not allowed; read tables as <catalog>.<schema>.<table>")
		}
		for _, f := range n.GetRangeFunction().GetFunctions() {
			fc := &pg.FuncCall{}
			if items := f.GetList().GetItems(); len(items) > 0 && items[0].GetFuncCall() != nil {
				fc = items[0].GetFuncCall()
			}
			if name := funcName(fc); !databricksGenerators[name] {
				return refuse("the table function %s() is not allowed; read tables as <catalog>.<schema>.<table>", name)
			}
		}
		return nil
	})
}
