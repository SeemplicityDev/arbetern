// Package databricks wraps the Databricks SQL Statement Execution API
// (/api/2.0/sql/statements) so a session can run read-only SQL against a SQL
// warehouse and get the rows inline.
//
// Requests are signed by Auth, the service principal's OAuth machine-to-machine
// sign-in, which the model provider shares. A warehouse ID selects the compute.
package databricks

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/sqlguard"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	// defaultWaitTimeout is how long the initial execute call blocks waiting
	// for results before falling back to async polling. The API accepts 0s or
	// 5s–50s; 30s lets most interactive queries return in a single round-trip.
	defaultWaitTimeout = "30s"

	// pollInterval is the delay between GET polls once a statement has gone
	// async (state PENDING/RUNNING after the initial wait_timeout elapses).
	pollInterval = 2 * time.Second

	// maxPollDuration caps how long we keep polling a long-running statement
	// (e.g. an AI_FORECAST) before giving up and cancelling it.
	maxPollDuration = 4 * time.Minute

	cancelTimeout   = 10 * time.Second
	maxReadAttempts = 5

	// defaultRowLimit / maxRowLimit bound how many rows we return to the LLM.
	// INLINE disposition also caps the whole result set at 25 MiB server-side.
	defaultRowLimit = 1000
	maxRowLimit     = 10000

	// maxResponseBody limits a response read: result chunks can be large.
	maxResponseBody = 64 << 20

	// httpTimeout bounds a single HTTP round-trip. It must exceed
	// defaultWaitTimeout so the synchronous execute call isn't cut off.
	httpTimeout = 90 * time.Second

	// userAgent identifies arbetern to Databricks (sent on every request) so
	// queries are attributable in the workspace's audit logs.
	userAgent = "arbetern/databricks-connector"
)

// Client talks to the Databricks SQL Statement Execution API. It holds a
// default workspace + warehouse; a single query may target another allow-listed
// workspace via QueryOptions. It is safe for concurrent use.
type Client struct {
	auth         *Auth
	host         string   // normalized default workspace base URL, e.g. "https://dbc-1234.cloud.databricks.com".
	warehouseID  string   // default SQL warehouse, used when a query names none.
	allowedHosts []string // normalized workspace hosts a per-query override may target.
	httpClient   *http.Client

	data      []*dataWorkspace
	dataNames []string

	mu         sync.Mutex
	warehouses map[string]string // discovered warehouse ID, keyed by workspace host.
	connected  bool              // true once the DEFAULT host has yielded a token.
}

// NewClient builds a Databricks client that signs in through auth. host may be
// supplied with or without a scheme/trailing slash. allowedHosts are the extra
// workspaces a per-query override may target; empty pins every query to host.
// If the initial token fetch fails the client is still returned in a
// disconnected state and a background goroutine retries every 5 seconds, so
// startup never blocks.
func NewClient(auth *Auth, host, warehouseID string, allowedHosts []string) *Client {
	c := &Client{
		auth:         auth,
		host:         NormalizeHost(host),
		warehouseID:  strings.TrimSpace(warehouseID),
		allowedHosts: normalizeHosts(allowedHosts),
		httpClient:   &http.Client{Timeout: httpTimeout},
		warehouses:   make(map[string]string),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.token(ctx, c.host); err != nil {
		logger.Warn("the first sign-in failed, trying again every 5 seconds", logs.ErrAttr(err))
		safego.Go("databricks: connect retry", c.retryConnect)
	} else {
		logger.Info("signed in", logs.URLAttr(c.host), logs.WarehouseAttr(c.warehouseID))
	}
	if len(c.allowedHosts) > 0 {
		logger.Info("a query may name another workspace from the allowed ones", allowedHostsAttr(c.allowedHosts))
	}
	return c
}

// Ready reports whether the DEFAULT workspace has yielded an OAuth token, so
// an unreachable override workspace never un-advertises the tool. Mirrors the
// OAuthClient interface the command layer uses to gate tools.
func (c *Client) Ready() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// Host returns the normalized default workspace URL.
func (c *Client) Host() string { return c.host }

// WarehouseID returns the default SQL warehouse ID.
func (c *Client) WarehouseID() string { return c.warehouseID }

// AllowedHosts returns the override targets, excluding the default host.
func (c *Client) AllowedHosts() []string {
	out := make([]string, len(c.allowedHosts))
	copy(out, c.allowedHosts)
	return out
}

// retryConnect attempts to acquire an OAuth token every 5 seconds until it succeeds.
func (c *Client) retryConnect() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := c.token(ctx, c.host)
		cancel()
		if err != nil {
			logger.Warn("sign-in failed again", logs.ErrAttr(err))
			continue
		}
		logger.Info("signed in after a retry", logs.URLAttr(c.host))
		return
	}
}

// resolveTarget picks the workspace and warehouse a query runs against. Only
// the host is gated; the warehouse is resolved in three steps, because a
// warehouse ID names compute inside ONE workspace and is meaningless in any
// other: an explicit override wins, the configured default applies only to the
// default workspace, and anything else is discovered from the target workspace.
func (c *Client) resolveTarget(ctx context.Context, hostOverride, warehouseOverride string) (string, string, error) {
	override := NormalizeHost(hostOverride)
	host := cmp.Or(override, c.host)
	if host == "" {
		return "", "", fmt.Errorf("databricks host is not configured")
	}
	if name := c.dataName(host); name != "" {
		return "", "", fmt.Errorf("%s holds data that is read as schema and aggregates only: use databricks_schema and databricks_aggregate with connection %q", hostLabel(host), name)
	}
	if override != "" {
		if err := c.allowHost(override); err != nil {
			return "", "", err
		}
		host = c.canonicalHost(override)
	}

	if w := strings.TrimSpace(warehouseOverride); w != "" {
		return host, w, nil
	}
	if host == c.host && c.warehouseID != "" {
		return host, c.warehouseID, nil
	}
	warehouse, err := c.discoverWarehouse(ctx, host)
	if err != nil {
		return "", "", err
	}
	return host, warehouse, nil
}

// clusterSizes are the sizes a SQL warehouse comes in, smallest first.
var clusterSizes = []string{"2X-Small", "X-Small", "Small", "Medium", "Large", "X-Large", "2X-Large", "3X-Large", "4X-Large", "5X-Large"}

// sizeRank orders a warehouse among clusterSizes, an unknown size last.
func (w warehouseInfo) sizeRank() int {
	if i := slices.Index(clusterSizes, w.ClusterSize); i >= 0 {
		return i
	}
	return len(clusterSizes)
}

func (w warehouseInfo) running() bool { return w.State == "RUNNING" }

// discoverWarehouse picks a SQL warehouse in host that this principal can use,
// so a query against a secondary workspace does not need its warehouse ID
// hardcoded. Prefers a serverless one, which starts in seconds, then the
// smallest, then a running one, then the first by name for a stable choice
// across ticks. Cached per workspace for the process lifetime — the set of
// warehouses changes far more slowly than queries run.
func (c *Client) discoverWarehouse(ctx context.Context, host string) (string, error) {
	c.mu.Lock()
	cached := c.warehouses[host]
	c.mu.Unlock()
	if cached != "" {
		return cached, nil
	}

	var resp warehousesResponse
	if err := c.getJSON(ctx, host, "/api/2.0/sql/warehouses", &resp); err != nil {
		return "", fmt.Errorf("listing the SQL warehouses of %s failed: %w", hostLabel(host), err)
	}
	usable := make([]warehouseInfo, 0, len(resp.Warehouses))
	for _, w := range resp.Warehouses {
		if w.ID != "" && w.State != "DELETED" && w.State != "DELETING" {
			usable = append(usable, w)
		}
	}
	if len(usable) == 0 {
		return "", fmt.Errorf("this service principal can see no usable SQL warehouse on %s: grant it CAN USE on one", hostLabel(host))
	}

	pick := slices.MinFunc(usable, func(a, b warehouseInfo) int {
		return cmp.Or(firstTrue(a.Serverless, b.Serverless), cmp.Compare(a.sizeRank(), b.sizeRank()),
			firstTrue(a.running(), b.running()), strings.Compare(a.Name, b.Name))
	})

	c.mu.Lock()
	if c.warehouses == nil {
		c.warehouses = make(map[string]string)
	}
	c.warehouses[host] = pick.ID
	c.mu.Unlock()
	logger.Info("using a warehouse", logs.NameAttr(pick.Name), logs.WarehouseAttr(pick.ID), logs.StateAttr(pick.State), logs.URLAttr(hostLabel(host)))
	return pick.ID, nil
}

func firstTrue(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func (c *Client) forgetWarehouse(host, warehouseID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.warehouses[host] == warehouseID {
		delete(c.warehouses, host)
	}
}

// canonicalHost maps a permitted host onto its configured spelling so
// token-cache keys don't fragment on case.
func (c *Client) canonicalHost(host string) string {
	if strings.EqualFold(host, c.host) {
		return c.host
	}
	for _, h := range c.allowedHosts {
		if strings.EqualFold(h, host) {
			return h
		}
	}
	return host
}

// allowHost reports whether an override may target host. The default is always
// permitted; anything else must be allow-listed. This is a security boundary,
// not validation: the client secret is Basic-auth'd to {host}/oidc/v1/token, so
// an unchecked host would be a credential-exfiltration path.
func (c *Client) allowHost(host string) error {
	// Hostnames are case-insensitive; a differently-cased URL is still valid.
	if strings.EqualFold(host, c.host) {
		return nil
	}
	if len(c.allowedHosts) == 0 {
		return fmt.Errorf("workspace override to %q is not permitted: no additional hosts are allow-listed (set databricks-allowed-hosts / DATABRICKS_ALLOWED_HOSTS to the workspaces this service principal may query)", host)
	}
	permitted := false
	for _, h := range c.allowedHosts {
		if strings.EqualFold(h, host) {
			permitted = true
			break
		}
	}
	if !permitted {
		return fmt.Errorf("workspace override to %q is not permitted; allow-listed workspaces are: %s", host, strings.Join(c.allowedHosts, ", "))
	}
	return validateWorkspaceHost(host)
}

// SQL statement execution

// Query executes read-only SQL against a SQL warehouse and returns the rows.
// sqlText may be a `;`-separated script (e.g. DECLARE/SET then SELECT); the
// warehouse returns the final statement's result. params bind `:name` markers.
// opts selects the workspace/warehouse (empty = defaults) and caps the rows.
// The call blocks up to defaultWaitTimeout, then polls until terminal or
// maxPollDuration. It rejects anything not clearly read-only.
func (c *Client) Query(ctx context.Context, sqlText string, params []QueryParam, opts QueryOptions) (*QueryResult, error) {
	sqlText = strings.TrimSpace(sqlText)
	if sqlText == "" {
		return nil, fmt.Errorf("statement is required")
	}
	host, warehouseID, err := c.resolveTarget(ctx, opts.Host, opts.WarehouseID)
	if err != nil {
		return nil, err
	}
	if err := readOnlySQL.Validate(sqlText); err != nil {
		return nil, err
	}
	rowLimit := opts.RowLimit
	if rowLimit <= 0 || rowLimit > maxRowLimit {
		rowLimit = defaultRowLimit
	}
	return c.execute(ctx, host, warehouseID, sqlText, params, rowLimit)
}

// execute runs a statement that has been checked and returns at most rowLimit rows.
func (c *Client) execute(ctx context.Context, host, warehouseID, sqlText string, params []QueryParam, rowLimit int) (*QueryResult, error) {
	reqBody := map[string]any{
		"warehouse_id":    warehouseID,
		"statement":       sqlText,
		"wait_timeout":    defaultWaitTimeout,
		"on_wait_timeout": "CONTINUE",
		"disposition":     "INLINE",
		"format":          "JSON_ARRAY",
		"row_limit":       rowLimit,
	}
	if len(params) > 0 {
		ps := make([]map[string]any, 0, len(params))
		for _, p := range params {
			name := strings.TrimPrefix(strings.TrimSpace(p.Name), ":")
			if name == "" {
				continue
			}
			m := map[string]any{"name": name, "value": p.Value}
			if t := strings.TrimSpace(p.Type); t != "" {
				m["type"] = t
			}
			ps = append(ps, m)
		}
		if len(ps) > 0 {
			reqBody["parameters"] = ps
		}
	}

	var resp statementResponse
	// POST path must not have a trailing slash (a trailing slash returns 404).
	if err := c.doJSON(ctx, host, http.MethodPost, "/api/2.0/sql/statements", reqBody, &resp); err != nil {
		c.forgetWarehouse(host, warehouseID)
		return nil, err
	}
	if err := c.await(ctx, host, &resp); err != nil {
		// Best-effort cancel so the warehouse isn't left running our query.
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), cancelTimeout)
		defer ccancel()
		_ = c.cancel(cctx, host, resp.StatementID)
		return nil, err
	}

	switch resp.Status.State {
	case "SUCCEEDED":
		// fall through to result assembly
	case "FAILED", "CANCELED", "CLOSED":
		failure := &statementFailure{state: resp.Status.State}
		if resp.Status.Error != nil {
			failure.code, failure.msg = resp.Status.Error.ErrorCode, strings.TrimSpace(resp.Status.Error.Message)
		}
		return nil, failure
	default:
		return nil, fmt.Errorf("unexpected statement state %q", resp.Status.State)
	}

	out := &QueryResult{Host: host, WarehouseID: warehouseID, StatementID: resp.StatementID}
	if resp.Manifest != nil {
		out.Truncated = resp.Manifest.Truncated
		for _, col := range resp.Manifest.Schema.Columns {
			t := col.TypeText
			if t == "" {
				t = col.TypeName
			}
			out.Columns = append(out.Columns, Column{Name: col.Name, Type: t})
		}
	}

	// Walk result chunks, capping at rowLimit.
	chunk := resp.Result
collect:
	for chunk != nil {
		for _, row := range chunk.DataArray {
			if len(out.Rows) >= rowLimit {
				out.Truncated = true
				break collect
			}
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
		if chunk.NextChunkIndex == nil {
			break
		}
		var next resultData
		path := fmt.Sprintf("/api/2.0/sql/statements/%s/result/chunks/%d", url.PathEscape(resp.StatementID), *chunk.NextChunkIndex)
		if err := c.getJSON(ctx, host, path, &next); err != nil {
			return nil, err
		}
		chunk = &next
	}

	out.RowCount = len(out.Rows)
	return out, nil
}

func (c *Client) await(ctx context.Context, host string, resp *statementResponse) error {
	deadline := time.Now().Add(maxPollDuration)
	for isPending(resp.Status.State) {
		if time.Now().After(deadline) {
			return fmt.Errorf("statement %s did not complete within %s", resp.StatementID, maxPollDuration)
		}
		if err := httpx.SleepCtx(ctx, pollInterval); err != nil {
			return err
		}
		var polled statementResponse
		if err := c.getJSON(ctx, host, "/api/2.0/sql/statements/"+url.PathEscape(resp.StatementID), &polled); err != nil {
			return err
		}
		*resp = polled
	}
	return nil
}

// cancel asks Databricks to stop executing a statement (best effort).
func (c *Client) cancel(ctx context.Context, host, statementID string) error {
	if statementID == "" {
		return nil
	}
	return c.doJSON(ctx, host, http.MethodPost, "/api/2.0/sql/statements/"+url.PathEscape(statementID)+"/cancel", nil, nil)
}

// isPending reports whether a statement state is still in progress.
func isPending(state string) bool {
	return state == "PENDING" || state == "RUNNING"
}

// HTTP + auth helpers

type statusError struct {
	code       int
	retryAfter time.Duration
	msg        string
}

func (e *statusError) Error() string { return e.msg }

// Detail is what the log keeps of a workspace that refused the call.
func (e *statusError) Detail() string { return e.msg }

type statementFailure struct{ state, code, msg string }

func (e *statementFailure) Error() string {
	return "statement " + e.state + ": " + cmp.Or(e.msg, e.state)
}

func passing(err error) (hint time.Duration, ok bool) {
	var refused *statusError
	if errors.As(err, &refused) {
		return refused.retryAfter, httpx.RetryableStatus(refused.code)
	}
	var unsent *url.Error
	return 0, errors.As(err, &unsent)
}

func (c *Client) getJSON(ctx context.Context, host, path string, out any) error {
	for attempt := 1; ; attempt++ {
		err := c.doJSON(ctx, host, http.MethodGet, path, nil, out)
		hint, again := passing(err)
		if !again || ctx.Err() != nil || attempt == maxReadAttempts {
			return err
		}
		if err := httpx.SleepCtx(ctx, httpx.Backoff(attempt, hint)); err != nil {
			return err
		}
	}
}

// doJSON performs an authenticated JSON request against one workspace. A nil
// body sends no payload; a nil out discards the response. host must already
// have cleared resolveTarget, and every call of one Query must reuse it —
// statement IDs are workspace-scoped.
func (c *Client) doJSON(ctx context.Context, host, method, path string, body any, out any) error {
	tok, err := c.token(ctx, host)
	if err != nil {
		return err
	}

	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, host+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("databricks request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("read databricks response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &statusError{code: resp.StatusCode, retryAfter: httpx.RetryAfter(resp.Header),
			msg: fmt.Sprintf("databricks HTTP %d for %s %s: %s", resp.StatusCode, method, path, text.Truncate(string(data), 500))}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("parse databricks response: %w", err)
	}
	return nil
}

// token signs in to one workspace. Readiness tracks the DEFAULT workspace only:
// an override workspace that authenticates must not mark an unreachable default
// as healthy.
func (c *Client) token(ctx context.Context, host string) (string, error) {
	tok, err := c.auth.Token(ctx, host)
	if err == nil && host == c.host {
		c.mu.Lock()
		c.connected = true
		c.mu.Unlock()
	}
	return tok, err
}

// normalizeHosts drops blanks, duplicates and unusable entries. A rejected
// entry is logged, not fatal, so one bad allow-list value can't break boot.
func normalizeHosts(raw []string) []string {
	var out []string
	seen := make(map[string]bool, len(raw))
	for _, r := range raw {
		h := NormalizeHost(r)
		if h == "" || seen[h] {
			continue
		}
		if err := validateWorkspaceHost(h); err != nil {
			logger.Warn("an allowed host is ignored: it cannot be used", logs.URLAttr(r), logs.ErrAttr(err))
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	return out
}

// databricksDomains are the parent domains Databricks serves workspaces on.
var databricksDomains = []string{
	".cloud.databricks.com",    // AWS
	".gcp.databricks.com",      // GCP
	".azuredatabricks.net",     // Azure
	".databricks.com",          // vanity / account-level deployment names
	".databricks.azure.us",     // Azure Government
	".databricks.illinois.gov", // sovereign deployments
}

// validateWorkspaceHost checks that host is a bare https origin on a
// Databricks-owned domain — no path, query or userinfo to redirect the token
// exchange elsewhere.
func validateWorkspaceHost(host string) error {
	u, err := url.Parse(host)
	if err != nil {
		return fmt.Errorf("not a valid URL: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("must use https")
	}
	// The account-console URL (https://<vanity>/?o=<workspace-id>) routes the
	// browser to a workspace but is not a REST/OAuth host; it is the obvious
	// thing to copy, so name the fix instead of just rejecting it.
	if u.Query().Has("o") {
		return fmt.Errorf("looks like an account-console URL; use the workspace's own URL instead (SQL warehouse → Connection details → Server hostname), not https://<host>/?o=<workspace-id>")
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("must be a bare workspace origin (https://<workspace-host>) with no path, query or credentials")
	}
	name := strings.ToLower(u.Hostname())
	if name == "" {
		return fmt.Errorf("missing hostname")
	}
	for _, d := range databricksDomains {
		if strings.HasSuffix(name, d) {
			return nil
		}
	}
	return fmt.Errorf("not a Databricks workspace domain")
}

// readOnlySQL is the Databricks read-only vocabulary. DECLARE / SET / USE /
// BEGIN / END cover the session setup that can precede a reporting SELECT in a
// multi-statement script. REPLACE (`DECLARE OR REPLACE VARIABLE`) and COMMIT
// are intentionally absent from Mutating so they don't reject legitimate
// reporting queries.
var readOnlySQL = sqlguard.Rules{
	Lead: map[string]bool{
		"SELECT": true, "WITH": true, "SHOW": true, "DESCRIBE": true, "DESC": true,
		"EXPLAIN": true, "VALUES": true, "TABLE": true, "DECLARE": true, "SET": true,
		"USE": true, "BEGIN": true, "END": true,
	},
	Mutating: map[string]bool{
		"INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "UPSERT": true,
		"CREATE": true, "DROP": true, "ALTER": true, "TRUNCATE": true, "UNDROP": true,
		"RENAME": true, "GRANT": true, "REVOKE": true, "COPY": true, "LOAD": true,
		"OVERWRITE": true, "RESTORE": true, "OPTIMIZE": true, "VACUUM": true,
		"REPAIR": true, "MSCK": true, "REFRESH": true, "CACHE": true, "UNCACHE": true,
	},
	AllowedDesc:   "SELECT / WITH / SHOW / DESCRIBE / EXPLAIN / VALUES, plus DECLARE / SET / USE for session setup",
	ForbiddenDesc: "INSERT / UPDATE / DELETE / MERGE / CREATE / DROP / ALTER",
}
