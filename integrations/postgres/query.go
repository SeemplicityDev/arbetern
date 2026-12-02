package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/justmike1/arbetern/internal/dsn"
)

const (
	maxCellBytes     = 4 << 10
	maxResultBytes   = 1 << 20
	rollbackTimeout  = 5 * time.Second
	maxAppNameBytes  = 63
	wrapAlias        = "arbetern_q"
	attributionChars = 64
)

var (
	textResults = []int16{pgx.TextFormatCode}
	unsafeChars = regexp.MustCompile(`[^A-Za-z0-9_.:-]`)
)

// Call names who runs a statement, so the database's activity views and logs attribute it.
type Call struct {
	Session string
	Tool    string
}

func (c Call) tag(s string) string {
	s = unsafeChars.ReplaceAllString(s, "_")
	if len(s) > attributionChars {
		s = s[:attributionChars]
	}
	if s == "" {
		return "-"
	}
	return s
}

func (c Call) applicationName() string {
	name := "arbetern:" + c.tag(c.Session) + ":" + c.tag(c.Tool)
	if len(name) > maxAppNameBytes {
		name = name[:maxAppNameBytes]
	}
	return name
}

func (c Call) stamp(sql string) string {
	return "/* arbetern session=" + c.tag(c.Session) + " tool=" + c.tag(c.Tool) + " */ " + sql
}

// Column is one result column with its type's OID.
type Column struct {
	Name string
	Type uint32
}

// Result is what a statement returned; a nil value is SQL NULL.
type Result struct {
	Connection string
	Columns    []Column
	Rows       [][]*string
	Truncated  bool
	Bytes      int
}

// Run executes a guarded stmt wrapped to stop after limit+1 rows, cutting a longer result to limit and marking it truncated.
func (c *Client) Run(ctx context.Context, connection string, call Call, stmt string, limit int) (*Result, error) {
	sql := fmt.Sprintf("SELECT * FROM (%s\n) AS %s LIMIT %d", stmt, wrapAlias, limit+1)
	return c.read(ctx, connection, call, func(conn *pgconn.PgConn) (*Result, error) {
		return collect(conn.ExecParams(ctx, call.stamp(sql), nil, nil, nil, textResults), limit)
	})
}

// Query runs one of arbetern's own catalog statements with positional arguments.
func (c *Client) Query(ctx context.Context, connection string, call Call, sql string, limit int, args ...any) (*Result, error) {
	return c.read(ctx, connection, call, func(conn *pgconn.PgConn) (*Result, error) {
		params := make([][]byte, len(args))
		for i, a := range args {
			params[i] = []byte(fmt.Sprint(a))
		}
		return collect(conn.ExecParams(ctx, call.stamp(sql), params, nil, nil, textResults), limit)
	})
}

// read runs fn in a read-only transaction that is always rolled back, named for call.
func (c *Client) read(ctx context.Context, connection string, call Call, fn func(*pgconn.PgConn) (*Result, error)) (*Result, error) {
	i, err := dsn.Index(c.Connections(), connection)
	if err != nil {
		return nil, err
	}
	db := c.dbs[i]
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, &unreachableError{name: db.name, err: err}
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		_ = tx.Rollback(rctx)
	}()
	conn := tx.Conn().PgConn()
	// User SQL goes only through ExecParams: the extended protocol refuses a second statement, so nothing in it can
	// end the read-only transaction. pgx's Exec would switch to the simple protocol without arguments.
	if _, err := conn.ExecParams(ctx, "SELECT set_config('application_name', $1, true)", [][]byte{[]byte(call.applicationName())}, nil, nil, nil).Close(); err != nil {
		return nil, statementError(err)
	}
	res, err := fn(conn)
	if err != nil {
		return nil, statementError(err)
	}
	db.ready.Store(true)
	res.Connection = db.name
	return res, nil
}

func collect(rr *pgconn.ResultReader, limit int) (*Result, error) {
	fields := rr.FieldDescriptions()
	res := &Result{Columns: make([]Column, len(fields))}
	for i, f := range fields {
		res.Columns[i] = Column{Name: f.Name, Type: f.DataTypeOID}
	}
	for rr.NextRow() {
		if len(res.Rows) == limit || res.Bytes >= maxResultBytes {
			res.Truncated = true
			break
		}
		values := rr.Values()
		row := make([]*string, len(values))
		for i, v := range values {
			if v == nil {
				continue
			}
			s := string(v)
			if len(s) > maxCellBytes {
				s = s[:maxCellBytes] + "…"
			}
			row[i] = &s
			res.Bytes += len(s)
		}
		res.Rows = append(res.Rows, row)
	}
	if _, err := rr.Close(); err != nil {
		return nil, err
	}
	return res, nil
}

// Plan is what EXPLAIN expects of a statement, without running it.
type Plan struct {
	Rows     int64
	SeqScans []string
}

// Explain plans stmt and reports the rows it expects and the schema.table names it would scan sequentially.
func (c *Client) Explain(ctx context.Context, connection string, call Call, stmt string) (*Plan, error) {
	res, err := c.read(ctx, connection, call, func(conn *pgconn.PgConn) (*Result, error) {
		return collect(conn.ExecParams(ctx, call.stamp("EXPLAIN (FORMAT JSON, VERBOSE) "+stmt), nil, nil, nil, textResults), 1)
	})
	if err != nil {
		return nil, err
	}
	if len(res.Rows) != 1 || len(res.Rows[0]) != 1 || res.Rows[0][0] == nil {
		return nil, errors.New("EXPLAIN returned no plan")
	}
	var doc []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(*res.Rows[0][0]), &doc); err != nil || len(doc) == 0 {
		return nil, errors.New("EXPLAIN returned a plan that does not decode")
	}
	p := &Plan{Rows: int64(doc[0].Plan.Rows)}
	doc[0].Plan.seqScans(&p.SeqScans)
	return p, nil
}

type planNode struct {
	Type     string     `json:"Node Type"`
	Rows     float64    `json:"Plan Rows"`
	Relation string     `json:"Relation Name"`
	Schema   string     `json:"Schema"`
	Plans    []planNode `json:"Plans"`
}

func (n planNode) seqScans(out *[]string) {
	if n.Type == "Seq Scan" && n.Relation != "" {
		*out = append(*out, n.Schema+"."+n.Relation)
	}
	for _, p := range n.Plans {
		p.seqScans(out)
	}
}

// EstimatedRows returns the planner's row estimate for schema.table (pg_class.reltuples), -1 when unknown.
func (c *Client) EstimatedRows(ctx context.Context, connection string, call Call, qualified string) (int64, error) {
	schema, table, _ := strings.Cut(qualified, ".")
	res, err := c.Query(ctx, connection, call,
		"SELECT c.reltuples::bigint FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2",
		1, schema, table)
	if err != nil {
		return 0, err
	}
	if len(res.Rows) == 0 || res.Rows[0][0] == nil {
		return -1, nil
	}
	return strconv.ParseInt(*res.Rows[0][0], 10, 64)
}

// QueryError keeps only the SQLSTATE and condition name of a failed statement, as a message can quote the data it read.
type QueryError struct {
	Code string
	Name string
}

func (e *QueryError) Error() string {
	return fmt.Sprintf("the query failed: %s (SQLSTATE %s)", e.Name, e.Code)
}

func statementError(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return &QueryError{Code: pe.Code, Name: conditionName(pe.Code)}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("the query ran out of time")
	}
	return err
}

type unreachableError struct {
	name string
	err  error
}

func (e *unreachableError) Error() string  { return "cannot reach the " + e.name + " database" }
func (e *unreachableError) Detail() string { return e.Error() + ": " + e.err.Error() }
func (e *unreachableError) Unwrap() error  { return e.err }
