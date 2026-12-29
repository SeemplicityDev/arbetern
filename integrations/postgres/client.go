// Package postgres runs read-only SQL against PostgreSQL databases.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/justmike1/arbetern/internal/dsn"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
)

const (
	defaultPort     = 5432
	connectTimeout  = 10 * time.Second
	maxConns        = 4
	maxConnIdleTime = 5 * time.Minute
	applicationName = "arbetern"
)

// Set on every session over the connection URL's own; the databases may be writers, hence ten seconds.
var sessionParams = map[string]string{
	"default_transaction_read_only":       "on",
	"statement_timeout":                   "10s",
	"lock_timeout":                        "5s",
	"idle_in_transaction_session_timeout": "30s",
}

// Client queries the configured databases, each through its own pool; it is safe for concurrent use.
type Client struct {
	dbs   []*database
	names []string
}

type database struct {
	name  string
	pool  *pgxpool.Pool
	ready atomic.Bool
}

// NewClient opens a lazy pool for each postgres:// URL in the comma-separated dsns and probes each in the background.
func NewClient(dsns string) (*Client, error) {
	urls, err := dsn.Split(dsns, "postgres://", "postgresql://")
	if err != nil {
		return nil, err
	}
	if len(urls) == 0 {
		return nil, errors.New("no connection URL is set")
	}
	configs := make([]*pgxpool.Config, len(urls))
	targets := make([]dsn.Target, len(urls))
	for i, u := range urls {
		cfg, err := poolConfig(u)
		if err != nil {
			return nil, fmt.Errorf("connection %d %w", i+1, err)
		}
		configs[i] = cfg
		targets[i] = dsn.Target{Host: hostLabel(cfg), Database: cfg.ConnConfig.Database}
	}
	names, err := dsn.Names(targets)
	if err != nil {
		return nil, err
	}
	c := &Client{names: names}
	for i, cfg := range configs {
		pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
		if err != nil {
			c.close()
			return nil, fmt.Errorf("connection %d: %w", i+1, err)
		}
		c.dbs = append(c.dbs, &database{name: names[i], pool: pool})
	}
	for _, db := range c.dbs {
		safego.Go("postgres: probe "+db.name, db.probe)
	}
	return c, nil
}

func poolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The parse error can quote the URL, password included.
		return nil, errors.New("is not a valid postgres:// URL; percent-encode special characters in the user name and password")
	}
	cc := cfg.ConnConfig
	if cc.Database == "" {
		return nil, errors.New("names no database")
	}
	if cc.ConnectTimeout == 0 {
		cc.ConnectTimeout = connectTimeout
	}
	if cc.RuntimeParams["application_name"] == "" {
		cc.RuntimeParams["application_name"] = applicationName
	}
	for k, v := range sessionParams {
		cc.RuntimeParams[k] = v
	}
	cfg.MaxConns = maxConns
	cfg.MaxConnIdleTime = maxConnIdleTime
	return cfg, nil
}

func hostLabel(cfg *pgxpool.Config) string {
	host := strings.ToLower(cfg.ConnConfig.Host)
	if port := cfg.ConnConfig.Port; port != 0 && port != defaultPort {
		host += ":" + strconv.Itoa(int(port))
	}
	return host
}

func (c *Client) close() {
	for _, db := range c.dbs {
		db.pool.Close()
	}
}

func (db *database) probe() {
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		err := db.pool.Ping(ctx)
		cancel()
		if err == nil {
			db.ready.Store(true)
			logger.Info("database connected", logs.ConnectionAttr(db.name))
			return
		}
		logger.Warn("a database is not reachable yet", logs.ConnectionAttr(db.name), logs.ErrAttr(err))
		time.Sleep(httpx.Backoff(attempt, 0))
	}
}

// Ready reports whether any database has answered.
func (c *Client) Ready() bool {
	if c == nil {
		return false
	}
	for _, db := range c.dbs {
		if db.ready.Load() {
			return true
		}
	}
	return false
}

// Connections returns the database names a query can pick, in configuration order.
func (c *Client) Connections() []string {
	if c == nil {
		return nil
	}
	return c.names
}

// NotConnected returns the databases that have not answered yet.
func (c *Client) NotConnected() []string {
	if c == nil {
		return nil
	}
	var out []string
	for _, db := range c.dbs {
		if !db.ready.Load() {
			out = append(out, db.name)
		}
	}
	return out
}
