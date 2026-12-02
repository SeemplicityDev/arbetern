package clickhouse

// Read-only SQL over the ClickHouse HTTP interface
// (https://clickhouse.com/docs/en/interfaces/http), on any number of servers.
// Separate from the Cloud billing API in client.go: it POSTs SELECT / SHOW /
// DESCRIBE / EXISTS to each connection's endpoint. The tool is deliberately
// generic — any mapping of a name to a database or table lives in a prompt or a
// skill, not here.
//
// Read-only is enforced two ways: a SELECT-only database user (recommended in
// the docs) and sqlguard.ValidateClickHouse, which rejects any non-read-only
// statement before it is sent.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/justmike1/arbetern/internal/dsn"
	"github.com/justmike1/arbetern/internal/sqlguard"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	// defaultQueryRowLimit / maxQueryRowLimit bound the rows a query returns.
	// ClickHouse enforces the cap server-side via max_result_rows.
	defaultQueryRowLimit = 1000
	maxQueryRowLimit     = 10000

	// queryFormat returns metadata plus rows with every value as a string.
	queryFormat = "JSONCompactStrings"
)

var defaultHTTPPorts = map[string]string{"http": "8123", "https": "8443"}

// SQLColumn describes one column of a query result set.
type SQLColumn struct {
	Name string `json:"name"`
	Type string `json:"type"` // ClickHouse type, e.g. "UInt64", "String", "Nullable(DateTime)".
}

// SQLQueryResult is the flattened, LLM-friendly result of a read-only query.
type SQLQueryResult struct {
	Columns    []SQLColumn `json:"columns"`
	Rows       [][]string  `json:"rows"` // each cell is the string form of the value; SQL NULL is rendered as "NULL".
	RowCount   int         `json:"row_count"`
	Truncated  bool        `json:"truncated"`
	Connection string      `json:"connection"`
}

// chQueryResponse is the JSONCompactStrings envelope ClickHouse returns.
type chQueryResponse struct {
	Meta []SQLColumn `json:"meta"`
	Data [][]*string `json:"data"` // *string so a JSON null (SQL NULL) is distinguishable from "".
	Rows int         `json:"rows"`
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

// Query runs read-only SQL on a connection, or on the only one when connection is empty, capped at rowLimit rows.
func (c *Client) Query(ctx context.Context, connection, sqlText string, rowLimit int) (*SQLQueryResult, error) {
	sqlText = strings.TrimSpace(sqlText)
	if sqlText == "" {
		return nil, fmt.Errorf("statement is required")
	}
	if len(c.connections) == 0 {
		return nil, fmt.Errorf("ClickHouse SQL is not configured (set clickhouse-query-dsns)")
	}
	i, err := dsn.Index(c.names, connection)
	if err != nil {
		return nil, err
	}
	conn := c.connections[i]
	if err := sqlguard.ValidateClickHouse(sqlText); err != nil {
		return nil, err
	}
	if rowLimit <= 0 || rowLimit > maxQueryRowLimit {
		rowLimit = defaultQueryRowLimit
	}

	var resp chQueryResponse
	if err := c.runQuery(ctx, conn, sqlText, rowLimit, &resp); err != nil {
		return nil, err
	}

	out := &SQLQueryResult{
		Connection: conn.name,
		Columns:    resp.Meta,
	}
	// max_result_rows stops at a block boundary, so the server can send more rows than the cap.
	for _, row := range resp.Data[:min(len(resp.Data), rowLimit)] {
		cells := make([]string, len(row))
		for i, v := range row {
			if v == nil {
				cells[i] = "NULL"
			} else {
				cells[i] = *v
			}
		}
		out.Rows = append(out.Rows, cells)
	}
	out.RowCount = len(out.Rows)
	out.Truncated = len(resp.Data) >= rowLimit
	return out, nil
}

// runQuery POSTs sqlText to the connection's HTTP interface, sets the arbetern
// User-Agent, caps the result server-side, and decodes the response into out.
func (c *Client) runQuery(ctx context.Context, conn *connection, sqlText string, rowLimit int, out *chQueryResponse) error {
	q := url.Values{}
	q.Set("default_format", queryFormat)
	q.Set("max_result_rows", fmt.Sprintf("%d", rowLimit))
	q.Set("result_overflow_mode", "break")
	if conn.database != "" {
		q.Set("database", conn.database)
	}
	u := conn.endpoint + "/?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(sqlText))
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	req.SetBasicAuth(conn.user, conn.password)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("clickhouse query request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return queryError(resp.StatusCode, body)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decoding response: %w", err)
		}
	}
	conn.ready.Store(true)
	return nil
}

// queryError converts a non-2xx response into an error. The query interface
// returns a plain-text "Code: N. DB::Exception: …" body.
func queryError(status int, body []byte) error {
	msg := text.Truncate(strings.TrimSpace(string(body)), 400)
	if msg == "" {
		return fmt.Errorf("clickhouse query error: HTTP %d", status)
	}
	return fmt.Errorf("clickhouse query error (HTTP %d): %s", status, msg)
}
