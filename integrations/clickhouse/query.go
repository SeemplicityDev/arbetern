package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/justmike1/arbetern/internal/dsn"
)

const (
	queryFormat      = "JSONCompactStrings"
	wrapAlias        = "arbetern_q"
	maxCellBytes     = 4 << 10
	attributionChars = 64
)

var (
	defaultHTTPPorts = map[string]string{"http": "8123", "https": "8443"}
	unsafeChars      = regexp.MustCompile(`[^A-Za-z0-9_.:-]`)
	exceptionName    = regexp.MustCompile(`\(([A-Z][A-Z0-9_]{2,})\)`)
)

// Call names who runs a statement, so system.query_log attributes it.
type Call struct {
	Session string
	Tool    string
}

func tag(s string) string {
	s = unsafeChars.ReplaceAllString(s, "_")
	if len(s) > attributionChars {
		s = s[:attributionChars]
	}
	if s == "" {
		return "-"
	}
	return s
}

// LogComment is the log_comment arbetern's statements carry; slow-query reads leave those out.
func (c Call) LogComment() string {
	return CommentPrefix + "session=" + tag(c.Session) + " tool=" + tag(c.Tool)
}

// CommentPrefix starts the log_comment of every statement arbetern sends.
const CommentPrefix = "arbetern "

// Limits caps one statement on the server.
type Limits struct {
	MaxExecutionSeconds int
	MaxMemoryBytes      int64
	MaxRowsToRead       int64
	MaxResultBytes      int64
}

// DefaultLimits suit a statement that aggregates.
var DefaultLimits = Limits{MaxExecutionSeconds: 20, MaxMemoryBytes: 4_000_000_000, MaxRowsToRead: 2_000_000_000, MaxResultBytes: 4_000_000}

// Column is one result column with its ClickHouse type.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Result is what a statement returned; a nil value is SQL NULL.
type Result struct {
	Connection string
	Columns    []Column
	Rows       [][]*string
	Truncated  bool
	RowsRead   int64
	Bytes      int
}

type queryResponse struct {
	Meta       []Column    `json:"meta"`
	Data       [][]*string `json:"data"`
	Statistics struct {
		RowsRead int64 `json:"rows_read"`
	} `json:"statistics"`
}

type connection struct {
	name     string
	endpoint string
	user     string
	password string
	database string
	ready    atomic.Bool
}

func parseConnections(raw string) ([]*connection, []string, error) {
	urls, err := dsn.Split(raw, "http://", "https://")
	if err != nil {
		return nil, nil, err
	}
	conns := make([]*connection, len(urls))
	targets := make([]dsn.Target, len(urls))
	for i, s := range urls {
		u, err := url.Parse(s)
		// The parse error quotes the URL, password included.
		if err != nil || u.Hostname() == "" || u.User == nil || u.User.Username() == "" {
			return nil, nil, fmt.Errorf("connection %d is not an http(s)://user:password@host:port/database URL; percent-encode special characters in the user name and password", i+1)
		}
		database := strings.Trim(u.Path, "/")
		if strings.Contains(database, "/") || u.RawQuery != "" || u.Fragment != "" {
			return nil, nil, fmt.Errorf("connection %d may name a database after the host and nothing else", i+1)
		}
		password, _ := u.User.Password()
		scheme := strings.ToLower(u.Scheme)
		conns[i] = &connection{
			endpoint: scheme + "://" + u.Host,
			user:     u.User.Username(),
			password: password,
			database: database,
		}
		host := strings.ToLower(u.Hostname())
		if port := u.Port(); port != "" && port != defaultHTTPPorts[scheme] {
			host += ":" + port
		}
		targets[i] = dsn.Target{Host: host, Database: database}
	}
	names, err := dsn.Names(targets)
	if err != nil {
		return nil, nil, err
	}
	for i, conn := range conns {
		conn.name = names[i]
	}
	return conns, names, nil
}

// Run executes stmt under lim, binding params to {name:Type} placeholders; a positive limit caps rows as Postgres's Run does.
func (c *Client) Run(ctx context.Context, connection string, call Call, stmt string, limit int, lim Limits, params map[string]string) (*Result, error) {
	i, err := dsn.Index(c.names, connection)
	if err != nil {
		return nil, err
	}
	conn := c.connections[i]
	if limit > 0 {
		stmt = fmt.Sprintf("SELECT * FROM (%s\n) AS %s LIMIT %d", stmt, wrapAlias, limit+1)
	}
	var resp queryResponse
	if err := c.post(ctx, conn, stmt, settings(conn, call, lim, params), &resp); err != nil {
		return nil, err
	}
	res := &Result{Connection: conn.name, Columns: resp.Meta, RowsRead: resp.Statistics.RowsRead}
	for _, row := range resp.Data {
		if limit > 0 && len(res.Rows) == limit {
			res.Truncated = true
			break
		}
		for j, v := range row {
			if v != nil && len(*v) > maxCellBytes {
				cut := (*v)[:maxCellBytes] + "…"
				row[j] = &cut
			}
			if row[j] != nil {
				res.Bytes += len(*row[j])
			}
		}
		res.Rows = append(res.Rows, row)
	}
	return res, nil
}

// readonly=1 goes last, so nothing after it, the statement included, can change a limit.
func settings(conn *connection, call Call, lim Limits, params map[string]string) string {
	pairs := [][2]string{{"default_format", queryFormat}}
	if conn.database != "" {
		pairs = append(pairs, [2]string{"database", conn.database})
	}
	for k, v := range params {
		pairs = append(pairs, [2]string{"param_" + k, v})
	}
	pairs = append(pairs,
		[2]string{"log_comment", call.LogComment()},
		[2]string{"max_execution_time", strconv.Itoa(lim.MaxExecutionSeconds)},
		[2]string{"max_memory_usage", strconv.FormatInt(lim.MaxMemoryBytes, 10)},
		[2]string{"max_rows_to_read", strconv.FormatInt(lim.MaxRowsToRead, 10)},
		[2]string{"read_overflow_mode", "throw"},
		[2]string{"max_result_bytes", strconv.FormatInt(lim.MaxResultBytes, 10)},
		[2]string{"result_overflow_mode", "throw"},
		[2]string{"wait_end_of_query", "1"},
		[2]string{"readonly", "1"},
	)
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = url.QueryEscape(p[0]) + "=" + url.QueryEscape(p[1])
	}
	return strings.Join(parts, "&")
}

func (c *Client) post(ctx context.Context, conn *connection, stmt, query string, out *queryResponse) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, conn.endpoint+"/?"+query, strings.NewReader(stmt))
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	req.SetBasicAuth(conn.user, conn.password)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("the query ran out of time")
		}
		return &unreachableError{name: conn.name, err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return queryError(resp.Header.Get("X-ClickHouse-Exception-Code"), body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("the response does not decode")
	}
	conn.ready.Store(true)
	return nil
}

// QueryError keeps only the exception code and name of a failed statement, as a message can quote the data it read.
type QueryError struct {
	Code string
	Name string
}

func (e *QueryError) Error() string {
	if e.Code == "" {
		return "the query failed: " + e.Name
	}
	return fmt.Sprintf("the query failed: %s (code %s)", e.Name, e.Code)
}

func queryError(code string, body []byte) error {
	name := "UNKNOWN"
	if m := exceptionName.FindAllSubmatch(body, -1); len(m) > 0 {
		name = string(m[len(m)-1][1])
	}
	return &QueryError{Code: code, Name: name}
}

type unreachableError struct {
	name string
	err  error
}

func (e *unreachableError) Error() string {
	return "cannot reach the " + e.name + " ClickHouse connection"
}
func (e *unreachableError) Detail() string { return e.Error() + ": " + e.err.Error() }
func (e *unreachableError) Unwrap() error  { return e.err }
