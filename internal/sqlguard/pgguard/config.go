package pgguard

import (
	"regexp"

	pg "github.com/pganalyze/pg_query_go/v6"

	"github.com/justmike1/arbetern/internal/sqlguard"
)

func notConfig(format string, args ...any) error {
	return sqlguard.Reject(sqlguard.NotConfig, format, args...)
}

// Config accepts a Select that reads configuration tables of one tenant by named columns, never a denied one.
func (g *Guard) Config(sql string) (sqlguard.Checked, error) {
	st, err := g.parse(sql)
	if err != nil {
		return sqlguard.Checked{}, err
	}
	var denied []*regexp.Regexp
	for _, t := range st.tables {
		if t.schema == "" {
			return sqlguard.Checked{}, notConfig("name the tenant schema: <tenant>.%s", t.name)
		}
		k := t.qualified()
		switch {
		case g.configShared[k]:
		case !g.shared[t.schema] && g.configTenant[t.name]:
			k = t.name
		default:
			return sqlguard.Checked{}, notConfig("%s is not a configuration table", t.qualified())
		}
		denied = append(denied, g.configDenied[k]...)
	}
	err = first(st.root, func(n *pg.Node) error {
		cr := n.GetColumnRef()
		if cr == nil {
			return nil
		}
		names, star := columnNames(cr)
		if star {
			return notConfig("name the columns; * is not allowed")
		}
		column := names[len(names)-1]
		for _, p := range denied {
			if p.MatchString(column) {
				return notConfig("column %s is not readable (connection or credential data)", column)
			}
		}
		return nil
	})
	if err != nil {
		return sqlguard.Checked{}, err
	}
	if err := wholeRows(st, sqlguard.NotConfig); err != nil {
		return sqlguard.Checked{}, err
	}
	return st.checked(0), nil
}
