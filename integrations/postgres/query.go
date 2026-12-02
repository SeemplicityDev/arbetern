package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/justmike1/arbetern/internal/dsn"
	"github.com/justmike1/arbetern/internal/sqlguard"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	defaultRowLimit = 1000
	maxRowLimit     = 10000
	maxCellBytes    = 4 << 10
	maxResultBytes  = 1 << 20
	rollbackTimeout = 5 * time.Second
	cursorName      = "arbetern_rows"
)

var (
	textResults = []int16{pgx.TextFormatCode}
	// Statements a cursor can wrap, so the server stops at the row limit instead of sending every row.
	cursorLeads = map[string]bool{"SELECT": true, "WITH": true, "VALUES": true, "TABLE": true}
	cellEscapes = strings.NewReplacer("\r", `\r`, "\n", `\n`, "\t", `\t`)
)

// Result holds the rows a query returned, each value in PostgreSQL's text form and SQL NULL as "NULL".
type Result struct {
	Connection string
	Columns    []string
	Rows       [][]string
	Truncated  bool
}

// Query runs one read-only statement on a connection in a read-only transaction that is always rolled back.
func (c *Client) Query(ctx context.Context, connection, sql string, rowLimit int) (*Result, error) {
	i, err := dsn.Index(c.Connections(), connection)
	if err != nil {
		return nil, err
	}
	db := c.dbs[i]
	sql = strings.TrimSpace(sql)
	if err := sqlguard.ValidatePostgres(sql); err != nil {
		return nil, err
	}
	if rowLimit <= 0 || rowLimit > maxRowLimit {
		rowLimit = defaultRowLimit
	}

	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, &unreachableError{name: db.name, err: err}
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		_ = tx.Rollback(rctx)
	}()

	res, err := run(ctx, tx.Conn().PgConn(), sql, rowLimit)
	if err != nil {
		return nil, statementError(err)
	}
	db.ready.Store(true)
	res.Connection = db.name
	return res, nil
}

// User SQL goes only through ExecParams: its extended protocol refuses a second statement, so nothing
// in sql can end the read-only transaction. pgx's Exec switches to the simple protocol without arguments.
func run(ctx context.Context, conn *pgconn.PgConn, sql string, rowLimit int) (*Result, error) {
	if toks := sqlguard.Statements(sql); len(toks) > 0 && len(toks[0]) > 0 && cursorLeads[toks[0][0]] {
		if _, err := conn.ExecParams(ctx, "DECLARE "+cursorName+" NO SCROLL CURSOR FOR "+sql, nil, nil, nil, nil).Close(); err != nil {
			return nil, err
		}
		sql = fmt.Sprintf("FETCH FORWARD %d FROM %s", rowLimit+1, cursorName)
	}
	return collect(conn.ExecParams(ctx, sql, nil, nil, nil, textResults), rowLimit)
}

func collect(rr *pgconn.ResultReader, rowLimit int) (*Result, error) {
	fields := rr.FieldDescriptions()
	res := &Result{Columns: make([]string, len(fields))}
	for i, f := range fields {
		res.Columns[i] = f.Name
	}
	size := 0
	for rr.NextRow() {
		if len(res.Rows) == rowLimit || size >= maxResultBytes {
			res.Truncated = true
			break
		}
		values := rr.Values()
		row := make([]string, len(values))
		for i, v := range values {
			row[i] = cell(v)
			size += len(row[i])
		}
		res.Rows = append(res.Rows, row)
	}
	if _, err := rr.Close(); err != nil {
		return nil, err
	}
	return res, nil
}

func cell(v []byte) string {
	if v == nil {
		return "NULL"
	}
	return cellEscapes.Replace(text.Truncate(string(v), maxCellBytes))
}

func statementError(err error) error {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return err
	}
	msg := pe.Message
	if pe.Hint != "" {
		msg += " (hint: " + pe.Hint + ")"
	}
	return fmt.Errorf("%s (SQLSTATE %s)", msg, pe.Code)
}

type unreachableError struct {
	name string
	err  error
}

func (e *unreachableError) Error() string  { return "cannot reach the " + e.name + " database" }
func (e *unreachableError) Detail() string { return e.Error() + ": " + e.err.Error() }
func (e *unreachableError) Unwrap() error  { return e.err }
