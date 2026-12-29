package databricks

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/justmike1/arbetern/internal/dsn"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/sqlguard"
)

const (
	wrapAlias    = "arbetern_q"
	probeTimeout = 30 * time.Second
	catalogLimit = 2000
)

// dataWorkspace holds data that only Schemas, Tables, Columns and Run read.
type dataWorkspace struct {
	name  string
	host  string
	ready atomic.Bool
}

// Call names who runs a statement, so the workspace's query history attributes it.
type Call struct {
	Session string
	Tool    string
}

func (c Call) stamp(sql string) string {
	return "/* arbetern session=" + sqlguard.Tag(c.Session) + " tool=" + sqlguard.Tag(c.Tool) + " */ " + sql
}

// AddDataWorkspaces closes the named workspaces to Query and opens them to Schemas, Tables, Columns and Run. Call it before the client is used.
func (c *Client) AddDataWorkspaces(hosts map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(hosts)) {
		host := NormalizeHost(hosts[name])
		if err := validateWorkspaceHost(host); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		c.data = append(c.data, &dataWorkspace{name: name, host: host})
		c.dataNames = append(c.dataNames, name)
	}
	for _, w := range c.data {
		safego.Go("databricks: probe "+w.name, func() { c.probe(w) })
	}
	return nil
}

// probe waits until the workspace accepts the sign-in, admits this address and shows a warehouse to run on.
func (c *Client) probe(w *dataWorkspace) {
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		_, err := c.discoverWarehouse(ctx, w.host)
		cancel()
		if err == nil {
			w.ready.Store(true)
			logger.Info("workspace connected", logs.ConnectionAttr(w.name))
			return
		}
		logger.Warn("a workspace is not reachable yet", logs.ConnectionAttr(w.name), logs.ErrAttr(err))
		time.Sleep(httpx.Backoff(attempt, 0))
	}
}

func (c *Client) dataName(host string) string {
	for _, w := range c.data {
		if strings.EqualFold(w.host, host) {
			return w.name
		}
	}
	return ""
}

// DataReady reports whether any data workspace has answered.
func (c *Client) DataReady() bool {
	return c != nil && slices.ContainsFunc(c.data, func(w *dataWorkspace) bool { return w.ready.Load() })
}

// Connections returns the names of the data workspaces, sorted.
func (c *Client) Connections() []string {
	if c == nil {
		return nil
	}
	return c.dataNames
}

// NotConnected returns the data workspaces that have not answered yet.
func (c *Client) NotConnected() []string {
	if c == nil {
		return nil
	}
	var out []string
	for _, w := range c.data {
		if !w.ready.Load() {
			out = append(out, w.name)
		}
	}
	return out
}

// Schemas lists the schemas of catalogs as <catalog>.<schema>.
func (c *Client) Schemas(ctx context.Context, connection string, call Call, catalogs []string) (*QueryResult, error) {
	out := &QueryResult{Columns: []Column{{Name: "schema"}}}
	for _, catalog := range catalogs {
		res, err := c.read(ctx, connection, call, "SHOW SCHEMAS IN "+quote(catalog), catalogLimit)
		if err != nil {
			return nil, err
		}
		out.Connection, out.Truncated = res.Connection, out.Truncated || res.Truncated
		for _, r := range res.Rows {
			if len(r) > 0 && r[0] != "information_schema" {
				out.Rows = append(out.Rows, []string{catalog + "." + r[0]})
			}
		}
	}
	return out, nil
}

// Tables lists a schema's tables and views.
func (c *Client) Tables(ctx context.Context, connection string, call Call, catalog, schema string) (*QueryResult, error) {
	res, err := c.read(ctx, connection, call, "SHOW TABLES IN "+quote(catalog)+"."+quote(schema), catalogLimit)
	if err != nil {
		return nil, err
	}
	out := &QueryResult{Connection: res.Connection, Truncated: res.Truncated, Columns: []Column{{Name: "table"}}}
	for _, name := range res.column("tableName") {
		out.Rows = append(out.Rows, []string{name})
	}
	return out, nil
}

// Columns describes a table's columns and which of them its files are partitioned or clustered by.
func (c *Client) Columns(ctx context.Context, connection string, call Call, catalog, schema, table string) (*QueryResult, error) {
	res, err := c.read(ctx, connection, call, "DESCRIBE TABLE "+quote(catalog)+"."+quote(schema)+"."+quote(table), catalogLimit)
	if err != nil {
		return nil, err
	}
	out := &QueryResult{Connection: res.Connection, Truncated: res.Truncated, Columns: []Column{{Name: "column"}, {Name: "type"}, {Name: "key"}, {Name: "comment"}}}
	names, types, comments := res.column("col_name"), res.column("data_type"), res.column("comment")
	at, section := map[string]int{}, ""
	for i, name := range names {
		switch {
		case strings.HasPrefix(name, "# Partition"):
			section = "partition"
		case strings.HasPrefix(name, "# Cluster"):
			section = "clustering"
		// DESCRIBE follows the columns with other sections, each under a "# " heading.
		case strings.HasPrefix(name, "# ") && !strings.HasPrefix(name, "# col_name"):
			section = "other"
		case name == "" || strings.HasPrefix(name, "#"):
		case section == "":
			at[name] = len(out.Rows)
			out.Rows = append(out.Rows, []string{name, types[i], "", comments[i]})
		default:
			if row, ok := at[name]; ok && section != "other" {
				out.Rows[row][2] = section
			}
		}
	}
	return out, nil
}

// Run executes a guarded stmt wrapped to stop after limit+1 rows, cutting a longer result to limit and marking it truncated.
func (c *Client) Run(ctx context.Context, connection string, call Call, stmt string, limit int) (*QueryResult, error) {
	return c.read(ctx, connection, call, fmt.Sprintf("SELECT * FROM (%s\n) AS %s LIMIT %d", stmt, wrapAlias, limit+1), limit)
}

func (c *Client) read(ctx context.Context, connection string, call Call, stmt string, limit int) (*QueryResult, error) {
	i, err := dsn.Index(c.Connections(), connection)
	if err != nil {
		return nil, err
	}
	w := c.data[i]
	warehouse, err := c.discoverWarehouse(ctx, w.host)
	if err != nil {
		return nil, err
	}
	res, err := c.execute(ctx, w.host, warehouse, call.stamp(stmt), nil, limit)
	if err != nil {
		return nil, queryError(err)
	}
	w.ready.Store(true)
	res.Connection = w.name
	return res, nil
}

// column returns one column's cells by its name; SQL NULL, like a column that is not there, is an empty cell.
func (r *QueryResult) column(name string) []string {
	i := slices.IndexFunc(r.Columns, func(c Column) bool { return strings.EqualFold(c.Name, name) })
	out := make([]string, len(r.Rows))
	for j, row := range r.Rows {
		if i >= 0 && i < len(row) && row[i] != "NULL" {
			out[j] = row[i]
		}
	}
	return out
}

func quote(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }

// QueryError keeps only the error class of a failed statement, as a message can quote the data it read.
type QueryError struct{ Name string }

func (e *QueryError) Error() string { return "the query failed: " + e.Name }

var errorClass = regexp.MustCompile(`\[([A-Z][A-Z0-9_]*(?:\.[A-Z0-9_]+)*)\]`)

func queryError(err error) error {
	var failed *statementFailure
	if !errors.As(err, &failed) {
		return err
	}
	if m := errorClass.FindStringSubmatch(failed.msg); m != nil {
		return &QueryError{Name: m[1]}
	}
	return &QueryError{Name: cmp.Or(failed.code, failed.state)}
}
