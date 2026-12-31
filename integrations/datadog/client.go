package datadog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/series"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	defaultSite = "datadoghq.com"

	// Response body size limit for io.LimitReader.
	// Metric queries across large kube_app_name fanouts can easily exceed
	// 5 MiB; use a generous cap to avoid truncating the JSON mid-stream.
	maxResponseBody = 64 << 20 // 64 MiB

	usualRows          = 20
	mostRows           = 50
	mostHosts          = 100
	dashboardPage      = 100
	mostDashboardPages = 100

	maxListedMessage  = 300
	maxMonitorMessage = 10_000
	maxMonitorQuery   = 4_000
)

func rows(asked, most int) int {
	if asked <= 0 {
		return usualRows
	}
	return min(asked, most)
}

var errAskPanicked = errors.New("the query failed unexpectedly")

// Client talks to the Datadog REST API (v1/v2).
type Client struct {
	apiKey     string
	appKey     string
	site       string
	httpClient *http.Client
}

// NewClient creates a Datadog API client. site may be empty (defaults to "datadoghq.com").
func NewClient(apiKey, appKey, site string) *Client {
	if site == "" {
		site = defaultSite
	}
	return &Client{
		apiKey: apiKey,
		appKey: appKey,
		site:   site,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// Public methods

// SearchMonitors returns the first monitors a search finds and how many it found; an empty query finds them all.
func (c *Client) SearchMonitors(ctx context.Context, query string, limit int) (*MonitorSearchResponse, error) {
	params := url.Values{"per_page": {strconv.Itoa(rows(limit, mostRows))}}
	if query = monitorQuery(query); query != "" {
		params.Set("query", query)
	}
	var found MonitorSearchResponse
	if err := c.get(ctx, "/api/v1/monitor/search", params, &found); err != nil {
		return nil, err
	}
	return &found, nil
}

func monitorQuery(query string) string {
	words := strings.Fields(query)
	if strings.ContainsAny(query, `"()\`) {
		return strings.Join(words, " ")
	}
	// Datadog matches whole words only, except where a star stands, so a plain word is given one on each side.
	for i, w := range words {
		operator := w == "AND" || w == "OR" || w == "NOT" || strings.HasPrefix(w, "-")
		id := strings.Trim(w, "0123456789") == ""
		if !operator && !id && !strings.ContainsAny(w, ":*?") {
			words[i] = "*" + w + "*"
		}
	}
	return strings.Join(words, " ")
}

// GetMonitor fetches a single monitor by its numeric ID.
func (c *Client) GetMonitor(ctx context.Context, monitorID string) (*Monitor, error) {
	var m Monitor
	if err := c.get(ctx, fmt.Sprintf("/api/v1/monitor/%s", monitorID), nil, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// SearchLogs searches Datadog logs using the Log Search API (v2).
func (c *Client) SearchLogs(ctx context.Context, query string, from, to string, limit int) (*LogSearchResponse, error) {
	from, to, err := logsWindow(from, to, time.Hour)
	if err != nil {
		return nil, err
	}

	body := map[string]interface{}{
		"filter": map[string]interface{}{
			"query": query,
			"from":  from,
			"to":    to,
		},
		"sort": "-timestamp",
		"page": map[string]interface{}{
			"limit": rows(limit, mostRows),
		},
	}

	var resp LogSearchResponse
	if err := c.post(ctx, "/api/v2/logs/events/search", body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ListHosts returns infrastructure hosts, optionally filtered.
func (c *Client) ListHosts(ctx context.Context, filter string, count int) (*HostListResponse, error) {
	params := url.Values{"count": {strconv.Itoa(rows(count, mostHosts))}}
	if filter != "" {
		params.Set("filter", filter)
	}
	var resp HostListResponse
	if err := c.get(ctx, "/api/v1/hosts", params, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GetDashboard fetches a dashboard by its ID.
func (c *Client) GetDashboard(ctx context.Context, dashboardID string) (*Dashboard, error) {
	var d Dashboard
	if err := c.get(ctx, fmt.Sprintf("/api/v1/dashboard/%s", dashboardID), nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// FindDashboards returns every dashboard whose title and description hold all words of the query; an empty one finds them all.
func (c *Client) FindDashboards(ctx context.Context, query string) ([]DashboardSummary, error) {
	words := strings.Fields(strings.ToLower(query))
	var found []DashboardSummary
	// Datadog has no search for dashboards, so the whole list is read.
	for page := range mostDashboardPages {
		params := url.Values{"count": {strconv.Itoa(dashboardPage)}, "start": {strconv.Itoa(page * dashboardPage)}}
		var resp DashboardListResponse
		if err := c.get(ctx, "/api/v1/dashboard", params, &resp); err != nil {
			return nil, err
		}
		for _, d := range resp.Dashboards {
			about := strings.ToLower(d.Title + " " + d.Description)
			if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(about, w) }) {
				found = append(found, d)
			}
		}
		if len(resp.Dashboards) < dashboardPage {
			break
		}
	}
	return found, nil
}

// Formatting helpers

func listHead(total, shown int, noun, narrow string) string {
	if total <= shown {
		return fmt.Sprintf("Found %d %s(s):\n\n", shown, noun)
	}
	return fmt.Sprintf("Found %d %ss, the first %d of them (%s):\n\n", total, noun, shown, narrow)
}

func monitorEmoji(status string) string {
	switch status {
	case "Alert":
		return ":rotating_light:"
	case "Warn":
		return ":warning:"
	case "No Data":
		return ":grey_question:"
	}
	return ":white_check_mark:"
}

// FormatMonitors returns a Slack-friendly summary of the monitors a search found.
func FormatMonitors(res *MonitorSearchResponse, site string) string {
	if len(res.Monitors) == 0 {
		return "No monitors found."
	}
	var sb strings.Builder
	sb.WriteString(listHead(res.Metadata.TotalCount, len(res.Monitors), "monitor", "narrow the query, or raise limit"))
	for _, m := range res.Monitors {
		fmt.Fprintf(&sb, "%s *%s* (ID: %d)\n", monitorEmoji(m.Status), m.Name, m.ID)
		fmt.Fprintf(&sb, "  Status: %s | Type: %s\n", m.Status, m.Type)
		if m.Message != "" {
			fmt.Fprintf(&sb, "  Message: %s\n", text.Truncate(m.Message, maxListedMessage))
		}
		if len(m.Tags) > 0 {
			fmt.Fprintf(&sb, "  Tags: %s\n", strings.Join(m.Tags, ", "))
		}
		fmt.Fprintf(&sb, "  URL: <https://app.%s/monitors/%d|View in Datadog>\n\n", site, m.ID)
	}
	return sb.String()
}

// FormatMonitorDetail returns a detailed Slack-friendly summary of a single monitor.
func FormatMonitorDetail(m *Monitor, site string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s *%s* (ID: %d)\n", monitorEmoji(m.OverallState), m.Name, m.ID)
	fmt.Fprintf(&sb, "• Type: %s\n", m.Type)
	fmt.Fprintf(&sb, "• Status: %s\n", m.OverallState)
	if m.Query != "" {
		fmt.Fprintf(&sb, "• Query: `%s`\n", text.Truncate(m.Query, maxMonitorQuery))
	}
	if m.Message != "" {
		fmt.Fprintf(&sb, "• Message:\n%s\n", text.Truncate(m.Message, maxMonitorMessage))
	}
	if len(m.Tags) > 0 {
		fmt.Fprintf(&sb, "• Tags: %s\n", strings.Join(m.Tags, ", "))
	}
	if m.Creator != nil {
		fmt.Fprintf(&sb, "• Creator: %s (%s)\n", m.Creator.Name, m.Creator.Email)
	}
	fmt.Fprintf(&sb, "• Created: %s\n", m.Created)
	fmt.Fprintf(&sb, "• Modified: %s\n", m.Modified)
	fmt.Fprintf(&sb, "• URL: <https://app.%s/monitors/%d|View in Datadog>\n", site, m.ID)
	return sb.String()
}

// maxLogAttrLeaves caps how many flattened attribute leaves render per log
// entry so a deeply nested event can't blow up the output.
const maxLogAttrLeaves = 100

// flattenLogAttrs walks a nested log attribute value into sorted
// "dotted.path:value" leaves appended to out, so nested fields are readable in
// results, not only matchable in queries.
func flattenLogAttrs(prefix string, v interface{}, out *[]string) {
	switch t := v.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			child := k
			if prefix != "" {
				child = prefix + "." + k
			}
			flattenLogAttrs(child, t[k], out)
		}
	case []interface{}:
		for i, item := range t {
			flattenLogAttrs(fmt.Sprintf("%s.%d", prefix, i), item, out)
		}
	case nil:
		return
	default:
		*out = append(*out, prefix+":"+text.Truncate(fmt.Sprintf("%v", t), 200))
	}
}

// FormatLogSearch returns a Slack-friendly summary of log search results.
func FormatLogSearch(resp *LogSearchResponse, site string) string {
	if len(resp.Data) == 0 {
		return "No log entries found matching the query."
	}
	var sb strings.Builder
	if resp.Meta.Page.After == "" {
		fmt.Fprintf(&sb, "Found %d log entries:\n\n", len(resp.Data))
	} else {
		fmt.Fprintf(&sb, "The newest %d log entries that match, and there are more (narrow the query or the time range, or count them with datadog_logs_aggregate):\n\n", len(resp.Data))
	}
	for _, entry := range resp.Data {
		attrs := entry.Attributes
		ts := attrs.Timestamp
		svc := attrs.Service
		host := attrs.Host
		status := attrs.Status
		msg := text.Truncate(attrs.Message, 300)

		statusEmoji := ""
		switch status {
		case "error", "critical", "emergency", "alert":
			statusEmoji = ":red_circle:"
		case "warn", "warning":
			statusEmoji = ":large_yellow_circle:"
		default:
			statusEmoji = ":large_blue_circle:"
		}

		fmt.Fprintf(&sb, "%s `%s` | service:%s | host:%s | %s\n", statusEmoji, ts, svc, host, status)
		if msg != "" {
			fmt.Fprintf(&sb, "  %s\n", msg)
		}
		if len(attrs.Tags) > 0 {
			fmt.Fprintf(&sb, "  %s\n", strings.Join(attrs.Tags, " "))
		}
		if len(attrs.Attributes) > 0 {
			parts := make([]string, 0, len(attrs.Attributes))
			flattenLogAttrs("", attrs.Attributes, &parts)
			if len(parts) > maxLogAttrLeaves {
				extra := len(parts) - maxLogAttrLeaves
				parts = append(parts[:maxLogAttrLeaves], fmt.Sprintf("(+%d more)", extra))
			}
			if len(parts) > 0 {
				fmt.Fprintf(&sb, "  attrs: %s\n", strings.Join(parts, " "))
			}
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// FormatHosts returns a Slack-friendly summary of infrastructure hosts.
func FormatHosts(resp *HostListResponse, site string) string {
	if len(resp.HostList) == 0 {
		return "No hosts found."
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Infrastructure hosts (%d total, showing %d):\n\n", resp.TotalReturned, len(resp.HostList))
	for _, h := range resp.HostList {
		upEmoji := ":green_circle:"
		if !h.IsUp {
			upEmoji = ":red_circle:"
		}
		fmt.Fprintf(&sb, "%s *%s*\n", upEmoji, h.Name)
		if len(h.Apps) > 0 {
			fmt.Fprintf(&sb, "  Apps: %s\n", strings.Join(h.Apps, ", "))
		}
		if len(h.TagsBySource) > 0 {
			for src, tags := range h.TagsBySource {
				if len(tags) > 10 {
					tags = tags[:10]
				}
				fmt.Fprintf(&sb, "  Tags (%s): %s\n", src, strings.Join(tags, ", "))
			}
		}
		if h.Meta != nil {
			if h.Meta.Platform != "" {
				fmt.Fprintf(&sb, "  Platform: %s\n", h.Meta.Platform)
			}
			if h.Meta.InstanceID != "" {
				fmt.Fprintf(&sb, "  Instance: %s (%s)\n", h.Meta.InstanceID, h.Meta.InstanceType)
			}
		}
		fmt.Fprintf(&sb, "  URL: <https://app.%s/infrastructure?host=%s|View in Datadog>\n\n", site, url.QueryEscape(h.Name))
	}
	return sb.String()
}

// FormatDashboard returns a Slack-friendly summary of a dashboard.
func FormatDashboard(d *Dashboard, site string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*Dashboard: %s*\n", d.Title)
	if d.Description != "" {
		fmt.Fprintf(&sb, "Description: %s\n", d.Description)
	}
	fmt.Fprintf(&sb, "Layout: %s\n", d.LayoutType)
	if d.AuthorHandle != "" {
		fmt.Fprintf(&sb, "Author: %s\n", d.AuthorHandle)
	}
	fmt.Fprintf(&sb, "URL: <https://app.%s/dashboard/%s|View in Datadog>\n", site, d.ID)

	if len(d.Widgets) > 0 {
		fmt.Fprintf(&sb, "\nWidgets (%d):\n", len(d.Widgets))
		limit := 20
		if len(d.Widgets) < limit {
			limit = len(d.Widgets)
		}
		for _, w := range d.Widgets[:limit] {
			title := "(untitled)"
			if w.Definition != nil {
				if t, ok := w.Definition["title"].(string); ok && t != "" {
					title = t
				}
				wType, _ := w.Definition["type"].(string)
				fmt.Fprintf(&sb, "  • %s (%s)\n", title, wType)
			} else {
				fmt.Fprintf(&sb, "  • %s\n", title)
			}
		}
		if len(d.Widgets) > limit {
			fmt.Fprintf(&sb, "  ... and %d more widgets\n", len(d.Widgets)-limit)
		}
	}
	return sb.String()
}

// FormatDashboardList returns a Slack-friendly summary of the first dashboards of a list.
func FormatDashboardList(dashboards []DashboardSummary, count int, site string) string {
	if len(dashboards) == 0 {
		return "No dashboards found."
	}
	shown := dashboards[:min(len(dashboards), rows(count, mostRows))]
	var sb strings.Builder
	sb.WriteString(listHead(len(dashboards), len(shown), "dashboard", "add a word to the query, or raise count"))
	for _, d := range shown {
		fmt.Fprintf(&sb, "• *%s* (ID: %s)\n", d.Title, d.ID)
		if d.Description != "" {
			fmt.Fprintf(&sb, "  %s\n", text.Truncate(d.Description, 150))
		}
		fmt.Fprintf(&sb, "  Layout: %s | Author: %s\n", d.LayoutType, d.AuthorHandle)
		fmt.Fprintf(&sb, "  URL: <https://app.%s/dashboard/%s|View in Datadog>\n\n", site, d.ID)
	}
	return sb.String()
}

// HTTP transport

func (c *Client) baseURL() string {
	return fmt.Sprintf("https://api.%s", c.site)
}

func (c *Client) appURL() string {
	return fmt.Sprintf("https://app.%s", c.site)
}

// Rate-limit / retry tuning for the Datadog transport.
const (
	// ddMaxRetries bounds retry attempts on 408, 429 and 5xx responses.
	ddMaxRetries = 4
	// ddBaseRetryWait is the initial backoff, doubled each attempt.
	ddBaseRetryWait = 1 * time.Second
	// ddMaxRetryWait caps a single backoff wait.
	ddMaxRetryWait = 30 * time.Second
)

// retryPolicy says which failed attempts doRequest repeats.
type retryPolicy int

const (
	// retryTransient repeats transport errors, 408, 429 and 5xx.
	retryTransient retryPolicy = iota
	// retryRefused repeats only 429, which Datadog answers before applying anything, so a write never lands twice.
	retryRefused
)

func (p retryPolicy) repeats(status int) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	return p == retryTransient && (status == http.StatusRequestTimeout || status >= 500)
}

// doRequest issues an HTTP request and returns its body and response, retrying
// what policy allows with backoff. Datadog enforces per-org rate
// limits — the smaller EU org 429s readily under the perf-baseline report's
// burst of aggregate calls — and signals the cooldown via X-RateLimit-Reset
// (seconds until reset); doRequest honours that header, then Retry-After, then
// an exponential backoff. bodyBytes is nil for GET and re-read on each attempt;
// logPath is logged on retry (secrets travel in headers, not the URL).
func (c *Client) doRequest(ctx context.Context, method, u, logPath string, bodyBytes []byte, policy retryPolicy) ([]byte, *http.Response, error) {
	var lastErr error
	for attempt := 0; ; attempt++ {
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, bodyReader)
		if err != nil {
			return nil, nil, fmt.Errorf("creating request: %w", err)
		}
		c.setHeaders(req)
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("datadog API request failed: %w", err)
			if policy != retryTransient || attempt >= ddMaxRetries || !ctxSleep(ctx, ddRetryWait(nil, attempt)) {
				return nil, nil, lastErr
			}
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, nil, fmt.Errorf("reading response body: %w", readErr)
		}

		if policy.repeats(resp.StatusCode) && attempt < ddMaxRetries {
			wait := ddRetryWait(resp, attempt)
			if !httpx.Fits(ctx, wait) {
				return body, resp, nil
			}
			logger.Warn("a request answered a status worth a retry, trying again", logs.SiteAttr(c.SiteLabel()), logs.MethodAttr(method), logs.PathAttr(logPath), logs.HTTPStatusAttr(resp.StatusCode), logs.DelayAttr(wait), logs.AttemptAttr(attempt+1), logs.LimitAttr(ddMaxRetries))
			if ctxSleep(ctx, wait) {
				continue
			}
			return nil, nil, ctx.Err()
		}
		return body, resp, nil
	}
}

// ddRetryWait is the backoff before the next attempt: Datadog's
// X-RateLimit-Reset (seconds until the limit resets) when present, else a
// Retry-After header, else exponential backoff. Clamped to ddMaxRetryWait.
func ddRetryWait(resp *http.Response, attempt int) time.Duration {
	wait := ddBaseRetryWait << attempt
	if resp != nil {
		for _, h := range []string{"X-RateLimit-Reset", "Retry-After"} {
			if v := strings.TrimSpace(resp.Header.Get(h)); v != "" {
				if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
					wait = time.Duration(secs) * time.Second
					break
				}
			}
		}
	}
	if wait <= 0 {
		wait = ddBaseRetryWait
	}
	if wait > ddMaxRetryWait {
		wait = ddMaxRetryWait
	}
	return wait
}

// ctxSleep waits for d or until ctx is cancelled, returning true if the full
// wait elapsed and false if ctx was cancelled first.
func ctxSleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

type apiError struct {
	status int
	body   string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("datadog API returned %d: %s", e.status, e.body)
}

func (c *Client) get(ctx context.Context, path string, params url.Values, target interface{}) error {
	u := c.baseURL() + path
	if params != nil {
		u += "?" + params.Encode()
	}

	body, resp, err := c.doRequest(ctx, http.MethodGet, u, path, nil, retryTransient)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &apiError{status: resp.StatusCode, body: string(body)}
	}
	return decodeJSON(resp, body, target)
}

func (c *Client) post(ctx context.Context, path string, payload interface{}, target interface{}) error {
	return c.postURL(ctx, c.baseURL()+path, path, payload, target)
}

func (c *Client) postURL(ctx context.Context, u, logPath string, payload interface{}, target interface{}) error {
	return c.send(ctx, u, logPath, payload, target, retryTransient)
}

func (c *Client) send(ctx context.Context, u, logPath string, payload interface{}, target interface{}, policy retryPolicy) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encoding request body: %w", err)
	}

	body, resp, err := c.doRequest(ctx, http.MethodPost, u, logPath, bodyBytes, policy)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &apiError{status: resp.StatusCode, body: string(body)}
	}
	return decodeJSON(resp, body, target)
}

func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("DD-API-KEY", c.apiKey)
	req.Header.Set("DD-APPLICATION-KEY", c.appKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "arbetern/1.0")
}

// decodeJSON unmarshals body into target, returning a diagnostic error when
// the response is empty or not valid JSON. The HTTP status, content-length
// header, and a short body preview are included to ease debugging of
// intermittent upstream issues (e.g. empty 2xx responses from Datadog).
func decodeJSON(resp *http.Response, body []byte, target interface{}) error {
	if len(body) == 0 {
		return fmt.Errorf("datadog returned empty body (status=%d, content-length=%s)", resp.StatusCode, resp.Header.Get("Content-Length"))
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("decoding response (status=%d, %d bytes): %w: %s", resp.StatusCode, len(body), err, text.Truncate(string(body), 200))
	}
	return nil
}

// Site returns the configured Datadog site (e.g. "datadoghq.com").
func (c *Client) Site() string {
	return c.site
}

// SiteLabel returns a short label for the site ("US" or "EU").
func (c *Client) SiteLabel() string {
	if c.site == "datadoghq.eu" {
		return "EU"
	}
	return "US"
}

// MultiClient — wraps up to two site-specific clients (US + EU)

// MultiClient holds Datadog clients for US and/or EU sites and routes
// requests based on an inferred or explicit site parameter.
type MultiClient struct {
	US *Client // datadoghq.com — may be nil
	EU *Client // datadoghq.eu — may be nil
}

// NewMultiClient creates a MultiClient with clients for sites that have credentials.
func NewMultiClient(apiKeyUS, appKeyUS, apiKeyEU, appKeyEU string) *MultiClient {
	mc := &MultiClient{}
	if apiKeyUS != "" && appKeyUS != "" {
		mc.US = NewClient(apiKeyUS, appKeyUS, "datadoghq.com")
	}
	if apiKeyEU != "" && appKeyEU != "" {
		mc.EU = NewClient(apiKeyEU, appKeyEU, "datadoghq.eu")
	}
	return mc
}

// Sites returns a human-readable summary of configured sites.
func (mc *MultiClient) Sites() string {
	var s []string
	if mc.US != nil {
		s = append(s, "US (datadoghq.com)")
	}
	if mc.EU != nil {
		s = append(s, "EU (datadoghq.eu)")
	}
	return strings.Join(s, ", ")
}

// ForSite returns the client for "us" or "eu" (case-insensitive), or nil for any other site, a nil mc or an unconfigured site.
func (mc *MultiClient) ForSite(site string) *Client {
	if mc == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "us":
		return mc.US
	case "eu":
		return mc.EU
	}
	return nil
}

// clients returns the Client(s) to query based on the requested site.
// site: "us", "eu", or "" (all configured).
func (mc *MultiClient) clients(site string) []*Client {
	switch strings.ToLower(site) {
	case "us":
		if mc.US != nil {
			return []*Client{mc.US}
		}
	case "eu":
		if mc.EU != nil {
			return []*Client{mc.EU}
		}
	default:
		var cs []*Client
		if mc.US != nil {
			cs = append(cs, mc.US)
		}
		if mc.EU != nil {
			cs = append(cs, mc.EU)
		}
		return cs
	}
	return nil
}

type siteAnswer[T any] struct {
	client *Client
	val    T
	err    error
}

func askSites[T any](cs []*Client, ask func(*Client) (T, error)) []siteAnswer[T] {
	out := make([]siteAnswer[T], len(cs))
	safego.Each("datadog: ask a site", len(cs), len(cs), func(i int) {
		out[i] = siteAnswer[T]{client: cs[i], err: errAskPanicked}
		out[i].val, out[i].err = ask(cs[i])
	})
	return out
}

func (mc *MultiClient) perSite(site, sep string, ask func(*Client) (string, error)) (string, error) {
	cs := mc.clients(site)
	if len(cs) == 0 {
		return "", fmt.Errorf("no Datadog client configured for site %q", site)
	}
	var parts []string
	var errs []error
	for _, a := range askSites(cs, ask) {
		if a.err != nil {
			errs = append(errs, fmt.Errorf("[%s] %w", a.client.SiteLabel(), a.err))
			parts = append(parts, fmt.Sprintf("*[%s]* Error: %v", a.client.SiteLabel(), a.err))
			continue
		}
		parts = append(parts, a.val)
	}
	if len(errs) == len(cs) {
		return "", errors.Join(errs...)
	}
	return strings.Join(parts, sep), nil
}

func (mc *MultiClient) labelled(site, sep string, ask func(*Client) (string, error)) (string, error) {
	multi := len(mc.clients(site)) > 1
	return mc.perSite(site, sep, func(c *Client) (string, error) {
		out, err := ask(c)
		if err == nil && multi {
			out = fmt.Sprintf("*[%s]*\n%s", c.SiteLabel(), out)
		}
		return out, err
	})
}

// SearchLogs queries logs on the target site(s) and returns formatted output.
func (mc *MultiClient) SearchLogs(ctx context.Context, site, query, from, to string, limit int) (string, error) {
	return mc.labelled(site, "\n", func(c *Client) (string, error) {
		resp, err := c.SearchLogs(ctx, query, from, to, limit)
		if err != nil {
			return "", err
		}
		return FormatLogSearch(resp, c.Site()), nil
	})
}

// ListMonitors queries monitors on the target site(s) and returns formatted output.
func (mc *MultiClient) ListMonitors(ctx context.Context, site, query string, limit int) (string, error) {
	return mc.labelled(site, "\n", func(c *Client) (string, error) {
		resp, err := c.SearchMonitors(ctx, query, limit)
		if err != nil {
			return "", err
		}
		return FormatMonitors(resp, c.Site()), nil
	})
}

// GetMonitor fetches a monitor by ID. When site is empty, tries both and returns the first success.
func (mc *MultiClient) GetMonitor(ctx context.Context, site, monitorID string) (string, error) {
	cs := mc.clients(site)
	if len(cs) == 0 {
		return "", fmt.Errorf("no Datadog client configured for site %q", site)
	}
	var errs []string
	for _, c := range cs {
		m, err := c.GetMonitor(ctx, monitorID)
		if err != nil {
			errs = append(errs, fmt.Sprintf("[%s] %v", c.SiteLabel(), err))
			continue
		}
		formatted := FormatMonitorDetail(m, c.Site())
		if len(cs) > 1 {
			formatted = fmt.Sprintf("*[%s]*\n%s", c.SiteLabel(), formatted)
		}
		return formatted, nil
	}
	return "", fmt.Errorf("monitor %s not found: %s", monitorID, strings.Join(errs, "; "))
}

// ListHosts queries hosts on the target site(s) and returns formatted output.
func (mc *MultiClient) ListHosts(ctx context.Context, site, filter string, count int) (string, error) {
	return mc.labelled(site, "\n", func(c *Client) (string, error) {
		resp, err := c.ListHosts(ctx, filter, count)
		if err != nil {
			return "", err
		}
		return FormatHosts(resp, c.Site()), nil
	})
}

// GetDashboard fetches a dashboard by ID. When site is empty, tries both and returns the first success.
func (mc *MultiClient) GetDashboard(ctx context.Context, site, dashboardID string) (string, error) {
	cs := mc.clients(site)
	if len(cs) == 0 {
		return "", fmt.Errorf("no Datadog client configured for site %q", site)
	}
	var errs []string
	for _, c := range cs {
		d, err := c.GetDashboard(ctx, dashboardID)
		if err != nil {
			errs = append(errs, fmt.Sprintf("[%s] %v", c.SiteLabel(), err))
			continue
		}
		formatted := FormatDashboard(d, c.Site())
		if len(cs) > 1 {
			formatted = fmt.Sprintf("*[%s]*\n%s", c.SiteLabel(), formatted)
		}
		return formatted, nil
	}
	return "", fmt.Errorf("dashboard %s not found: %s", dashboardID, strings.Join(errs, "; "))
}

// ListDashboards queries dashboards on the target site(s) and returns formatted output.
func (mc *MultiClient) ListDashboards(ctx context.Context, site, query string, count int) (string, error) {
	return mc.labelled(site, "\n", func(c *Client) (string, error) {
		resp, err := c.FindDashboards(ctx, query)
		if err != nil {
			return "", err
		}
		return FormatDashboardList(resp, count, c.Site()), nil
	})
}

// Metrics query (v1 /api/v1/query)

// QueryMetrics runs a Datadog timeseries metrics query. `query` must be a full
// Datadog metric query expression (e.g.
// "avg:kubernetes.cpu.usage.total{*} by {kube_service}"). `from`/`to` accept
// either ISO-8601 (e.g. "2026-04-19T10:00:00Z"), unix seconds, or a relative
// shorthand ("-1h", "-15m", "-7d"). Empty `from` defaults to -1h, empty `to`
// defaults to now.
func (c *Client) QueryMetrics(ctx context.Context, query, from, to string) (*MetricsQueryResponse, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("query is required")
	}
	fromUnix, err := parseTimeArg(from, time.Now().Add(-1*time.Hour))
	if err != nil {
		return nil, fmt.Errorf("invalid from: %w", err)
	}
	toUnix, err := parseTimeArg(to, time.Now())
	if err != nil {
		return nil, fmt.Errorf("invalid to: %w", err)
	}
	if fromUnix >= toUnix {
		return nil, fmt.Errorf("from (%d) must be earlier than to (%d)", fromUnix, toUnix)
	}
	params := url.Values{
		"from":  {fmt.Sprintf("%d", fromUnix)},
		"to":    {fmt.Sprintf("%d", toUnix)},
		"query": {query},
	}
	var resp MetricsQueryResponse
	// Datadog occasionally returns an empty 2xx body (typically a transient
	// upstream hiccup); retry once before surfacing the error.
	err = c.get(ctx, "/api/v1/query", params, &resp)
	if err != nil && strings.Contains(err.Error(), "empty body") {
		time.Sleep(250 * time.Millisecond)
		resp = MetricsQueryResponse{}
		err = c.get(ctx, "/api/v1/query", params, &resp)
	}
	if err != nil {
		return nil, err
	}
	if resp.Status != "" && resp.Status != "ok" {
		msg := resp.Error
		if msg == "" {
			msg = resp.Message
		}
		return &resp, fmt.Errorf("datadog query status=%s: %s", resp.Status, msg)
	}
	return &resp, nil
}

// QueryMetrics runs a metrics query across one or both sites and returns a
// formatted result. `site` is "us", "eu", or "" for all configured sites.
func (mc *MultiClient) QueryMetrics(ctx context.Context, site, query, from, to string) (string, error) {
	return mc.labelled(site, "\n\n", func(c *Client) (string, error) {
		resp, err := c.QueryMetrics(ctx, query, from, to)
		if err != nil {
			return "", err
		}
		return FormatMetricsQuery(resp, c.Site()), nil
	})
}

// MetricsChartSeries is one pre-aggregated series rendered as a line in a chart.
// Points is [[timestamp_ms, value], ...] with null-valued points dropped.
type MetricsChartSeries struct {
	Scope  string       `json:"scope"`
	Unit   string       `json:"unit,omitempty"`
	Avg    float64      `json:"avg"`
	Min    float64      `json:"min"`
	Max    float64      `json:"max"`
	Last   float64      `json:"last"`
	Count  int          `json:"count"`
	Points [][2]float64 `json:"points"`
}

// MetricsChartSite is the per-site payload the dashboard viewer renders as a chart.
type MetricsChartSite struct {
	Site      string               `json:"site"`
	Label     string               `json:"label"`
	Query     string               `json:"query"`
	FromDate  int64                `json:"from_date"`
	ToDate    int64                `json:"to_date"`
	Unit      string               `json:"unit,omitempty"`
	Message   string               `json:"message,omitempty"`
	Error     string               `json:"error,omitempty"`
	Series    []MetricsChartSeries `json:"series"`
	Truncated int                  `json:"truncated,omitempty"`
}

// MetricsChartPayload is the full structured result the dashboard viewer expects.
// The "kind": "datadog_metrics" marker lets the frontend detect and draw charts.
type MetricsChartPayload struct {
	Kind  string             `json:"kind"`
	Sites []MetricsChartSite `json:"sites"`
}

// QueryMetricsRaw runs a metrics query across one or both sites and returns a
// structured, chart-friendly result. Each site's series are sorted by avg desc
// and capped at topN (default 20). Points are filtered to drop Datadog's null
// buckets so the frontend can plot them directly.
func (mc *MultiClient) QueryMetricsRaw(ctx context.Context, site, query, from, to string, topN int) (*MetricsChartPayload, error) {
	cs := mc.clients(site)
	if len(cs) == 0 {
		return nil, fmt.Errorf("no Datadog client configured for site %q", site)
	}
	if topN <= 0 {
		topN = 20
	}
	if topN > 100 {
		topN = 100
	}
	payload := &MetricsChartPayload{Kind: "datadog_metrics"}
	var lastErr error
	answers := askSites(cs, func(c *Client) (*MetricsQueryResponse, error) { return c.QueryMetrics(ctx, query, from, to) })
	for _, a := range answers {
		siteEntry := MetricsChartSite{
			Site:  a.client.Site(),
			Label: a.client.SiteLabel(),
			Query: query,
		}
		resp := a.val
		if a.err != nil {
			siteEntry.Error = a.err.Error()
			lastErr = a.err
			payload.Sites = append(payload.Sites, siteEntry)
			continue
		}
		siteEntry.FromDate = resp.FromDate
		siteEntry.ToDate = resp.ToDate
		siteEntry.Message = resp.Message
		for _, s := range resp.Series {
			cs := MetricsChartSeries{Scope: s.Scope, Unit: seriesUnit(s)}
			if cs.Scope == "" {
				cs.Scope = "*"
			}
			var sum float64
			first := true
			pts := make([][2]float64, 0, len(s.PointList))
			for _, pt := range s.PointList {
				if len(pt) < 2 || pt[0] == nil || pt[1] == nil {
					continue
				}
				ts, v := *pt[0], *pt[1]
				if first {
					cs.Min, cs.Max = v, v
					first = false
				} else {
					if v < cs.Min {
						cs.Min = v
					}
					if v > cs.Max {
						cs.Max = v
					}
				}
				sum += v
				cs.Last = v
				cs.Count++
				pts = append(pts, [2]float64{ts, v})
			}
			if cs.Count > 0 {
				cs.Avg = sum / float64(cs.Count)
			}
			cs.Points = pts
			if siteEntry.Unit == "" && cs.Unit != "" {
				siteEntry.Unit = cs.Unit
			}
			siteEntry.Series = append(siteEntry.Series, cs)
		}
		// Sort by avg desc (insertion sort, same style as FormatMetricsQuery).
		for i := 1; i < len(siteEntry.Series); i++ {
			for j := i; j > 0 && siteEntry.Series[j].Avg > siteEntry.Series[j-1].Avg; j-- {
				siteEntry.Series[j], siteEntry.Series[j-1] = siteEntry.Series[j-1], siteEntry.Series[j]
			}
		}
		if len(siteEntry.Series) > topN {
			siteEntry.Truncated = len(siteEntry.Series) - topN
			siteEntry.Series = siteEntry.Series[:topN]
		}
		payload.Sites = append(payload.Sites, siteEntry)
	}
	if len(payload.Sites) == 0 {
		return nil, lastErr
	}
	return payload, nil
}

var timeLayouts = []string{
	time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05",
	"2006-01-02T15:04Z07:00", "2006-01-02T15:04Z0700", "2006-01-02T15:04",
	time.DateOnly,
}

func parseTime(v string, def time.Time) (time.Time, error) {
	v = strings.TrimSpace(v)
	switch v {
	case "":
		return def, nil
	case "now":
		return time.Now(), nil
	}
	if offset := strings.TrimPrefix(v, "now"); strings.HasPrefix(offset, "-") || strings.HasPrefix(offset, "+") {
		if d, err := parseRelativeDuration(offset); err == nil {
			return time.Now().Add(d), nil
		}
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 1e9 { // a shorter number is a date such as 20260312
		if n >= 1e11 {
			return time.UnixMilli(n), nil
		}
		return time.Unix(n, 0), nil
	}
	iso := strings.Replace(strings.TrimSuffix(v, " UTC"), " ", "T", 1)
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, iso); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized time %q (use an offset from now such as -1h or now-7d, ISO-8601, or unix seconds or milliseconds)", v)
}

func parseTimeArg(v string, def time.Time) (int64, error) {
	t, err := parseTime(v, def)
	return t.Unix(), err
}

func parseRelativeDuration(s string) (time.Duration, error) {
	for unit, length := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if count, ok := strings.CutSuffix(s, unit); ok {
			n, err := strconv.Atoi(count)
			return time.Duration(n) * length, err
		}
	}
	return time.ParseDuration(s)
}

// FormatMetricsQuery renders a metrics query response into a Slack-friendly
// summary: per-series aggregates (avg/min/max/last) sorted by avg desc.
func FormatMetricsQuery(resp *MetricsQueryResponse, site string) string {
	if resp == nil {
		return "No response."
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Query: `%s`\n", resp.Query)
	if resp.FromDate > 0 && resp.ToDate > 0 {
		fromT := time.Unix(resp.FromDate/1000, 0).UTC().Format(time.RFC3339)
		toT := time.Unix(resp.ToDate/1000, 0).UTC().Format(time.RFC3339)
		fmt.Fprintf(&sb, "Window: %s → %s\n", fromT, toT)
	}
	if resp.Message != "" {
		fmt.Fprintf(&sb, "Message: %s\n", resp.Message)
	}
	if len(resp.Series) == 0 {
		sb.WriteString("\nNo series returned. The query matched zero metric data in this window.")
		return sb.String()
	}

	type row struct {
		scope               string
		unit                string
		min, avg, max, last float64
		count               int
		points              []series.Point
	}
	rows := make([]row, 0, len(resp.Series))
	for _, s := range resp.Series {
		r := row{scope: s.Scope, unit: seriesUnit(s)}
		if r.scope == "" {
			r.scope = "*"
		}
		var sum float64
		first := true
		for _, pt := range s.PointList {
			if len(pt) < 2 || pt[1] == nil {
				continue
			}
			v := *pt[1]
			if pt[0] != nil {
				r.points = append(r.points, series.Point{At: time.UnixMilli(int64(*pt[0])), Value: v})
			}
			if first {
				r.min, r.max = v, v
				first = false
			} else {
				if v < r.min {
					r.min = v
				}
				if v > r.max {
					r.max = v
				}
			}
			sum += v
			r.last = v
			r.count++
		}
		if r.count > 0 {
			r.avg = sum / float64(r.count)
		}
		rows = append(rows, r)
	}
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].avg > rows[j-1].avg; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}

	fmt.Fprintf(&sb, "\nSeries (%d):\n", len(rows))
	limit := 50
	if len(rows) < limit {
		limit = len(rows)
	}
	for i, r := range rows[:limit] {
		unit := ""
		if r.unit != "" {
			unit = " " + r.unit
		}
		if r.count == 0 {
			fmt.Fprintf(&sb, "• %s — no data\n", r.scope)
			continue
		}
		fmt.Fprintf(&sb, "• %s — avg=%s%s, min=%s%s, max=%s%s, last=%s%s (n=%d)\n",
			r.scope,
			formatNumber(r.avg), unit,
			formatNumber(r.min), unit,
			formatNumber(r.max), unit,
			formatNumber(r.last), unit,
			r.count,
		)
		if i < series.MaxShapes {
			if shape := series.Shape(r.points); shape != "" {
				fmt.Fprintf(&sb, "  %s\n", shape)
			}
		}
	}
	if len(rows) > limit {
		fmt.Fprintf(&sb, "… and %d more series\n", len(rows)-limit)
	}
	fmt.Fprintf(&sb, "\nExplore: <https://app.%s/metric/explorer|Metrics Explorer>\n", site)
	return sb.String()
}

// seriesUnit extracts a printable unit name from the series' unit array.
func seriesUnit(s MetricSeries) string {
	if len(s.Unit) == 0 {
		return ""
	}
	if u, ok := s.Unit[0].(map[string]any); ok {
		if name, _ := u["short_name"].(string); name != "" {
			return name
		}
		if name, _ := u["name"].(string); name != "" {
			return name
		}
	}
	return ""
}

// formatNumber prints a float with a sensible number of significant digits.
func formatNumber(v float64) string {
	abs := v
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs == 0:
		return "0"
	case abs >= 1000:
		return fmt.Sprintf("%.1f", v)
	case abs >= 10:
		return fmt.Sprintf("%.2f", v)
	case abs >= 1:
		return fmt.Sprintf("%.3f", v)
	default:
		return fmt.Sprintf("%.4g", v)
	}
}
