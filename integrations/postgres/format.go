package postgres

import (
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/internal/text"
)

// FormatResult renders a result as a table under the name of the database it came from.
func FormatResult(r *Result) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*PostgreSQL query — %d row(s)*\n_database: %s_\n", len(r.Rows), r.Connection)
	if r.Truncated {
		sb.WriteString("_(more rows matched than are shown — aggregate or filter in SQL)_\n")
	}
	switch {
	case len(r.Columns) == 0:
		sb.WriteString("\n_The statement returned no columns._\n")
	case len(r.Rows) == 0:
		sb.WriteString("\n_No rows returned._\n")
	default:
		sb.WriteString(text.Table{Headers: r.Columns, Rows: r.Rows, Hint: text.HintSQL}.String())
	}
	return sb.String()
}
