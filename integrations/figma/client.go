// Package figma is a read-only client for the Figma REST API.
package figma

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	apiBase         = "https://api.figma.com"
	maxResponseBody = 16 << 20
	httpTimeout     = 60 * time.Second
	userAgent       = "arbetern/figma-connector"
	maxRetries      = 3
	// Figma answers an exhausted seat budget with a Retry-After of hours or days; only short waits are worth sitting out.
	maxRateLimitWait = 30 * time.Second
)

// Client calls the Figma REST API with one personal or plan access token. It is safe for concurrent use.
type Client struct {
	token      string
	httpClient *http.Client
}

// NewClient builds a client for a personal or plan access token.
func NewClient(token string) (*Client, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("figma access token is empty")
	}
	return &Client{
		token: token,
		httpClient: &http.Client{
			Timeout: httpTimeout,
			// A redirect would carry the token to wherever it points.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Ready reports whether a token is set; no endpoint accepts every kind of token, so it is not verified up front.
func (c *Client) Ready() bool { return c != nil }

// File returns a file's pages and the top-level nodes on each.
func (c *Client) File(ctx context.Context, key string) (*File, error) {
	var f File
	if err := c.get(ctx, filePath(key, ""), url.Values{"depth": {"2"}}, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Nodes returns the subtrees under ids, depth levels deep.
func (c *Client) Nodes(ctx context.Context, key string, ids []string, depth int) (*Nodes, error) {
	q := url.Values{"ids": {strings.Join(ids, ",")}, "depth": {strconv.Itoa(depth)}}
	var n Nodes
	if err := c.get(ctx, filePath(key, "/nodes"), q, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

// RenderImages renders nodes and returns an image URL per node id, empty for a node that rendered nothing.
func (c *Client) RenderImages(ctx context.Context, key string, ids []string, format string, scale float64) (map[string]string, error) {
	q := url.Values{
		"ids":    {strings.Join(ids, ",")},
		"format": {format},
		"scale":  {strconv.FormatFloat(scale, 'f', -1, 64)},
	}
	var r struct {
		Images map[string]*string `json:"images"`
	}
	if err := c.get(ctx, "/v1/images/"+url.PathEscape(key), q, &r); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		if u := r.Images[id]; u != nil {
			out[id] = *u
		}
	}
	return out, nil
}

// Comments returns a file's comments and replies, with messages in Markdown.
func (c *Client) Comments(ctx context.Context, key string) ([]Comment, error) {
	var r struct {
		Comments []Comment `json:"comments"`
	}
	if err := c.get(ctx, filePath(key, "/comments"), url.Values{"as_md": {"true"}}, &r); err != nil {
		return nil, err
	}
	return r.Comments, nil
}

// Library returns the components and styles a file publishes to its team library.
func (c *Client) Library(ctx context.Context, key string) ([]PublishedComponent, []PublishedStyle, error) {
	var comps struct {
		Meta struct {
			Components []PublishedComponent `json:"components"`
		} `json:"meta"`
	}
	if err := c.get(ctx, filePath(key, "/components"), nil, &comps); err != nil {
		return nil, nil, err
	}
	var styles struct {
		Meta struct {
			Styles []PublishedStyle `json:"styles"`
		} `json:"meta"`
	}
	if err := c.get(ctx, filePath(key, "/styles"), nil, &styles); err != nil {
		return nil, nil, err
	}
	return comps.Meta.Components, styles.Meta.Styles, nil
}

// TeamProjects returns a team's name and projects.
func (c *Client) TeamProjects(ctx context.Context, teamID string) (*TeamProjects, error) {
	var t TeamProjects
	if err := c.get(ctx, "/v1/teams/"+url.PathEscape(teamID)+"/projects", nil, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// ProjectFiles returns a project's name and files.
func (c *Client) ProjectFiles(ctx context.Context, projectID string) (*ProjectFiles, error) {
	var p ProjectFiles
	if err := c.get(ctx, "/v1/projects/"+url.PathEscape(projectID)+"/files", nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func filePath(key, suffix string) string {
	return "/v1/files/" + url.PathEscape(key) + suffix
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	if c == nil {
		return errors.New("figma client is not configured")
	}
	fullURL := apiBase + path
	if len(q) > 0 {
		fullURL += "?" + q.Encode()
	}
	var (
		lastErr error
		wait    time.Duration
	)
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if err := httpx.SleepCtx(ctx, wait); err != nil {
			return err
		}
		wait = httpx.Backoff(attempt+1, 0)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return fmt.Errorf("building figma request: %w", err)
		}
		req.Header.Set("X-Figma-Token", c.token)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lastErr = fmt.Errorf("figma request failed: %w", err)
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
		_ = resp.Body.Close()
		if err != nil {
			lastErr = fmt.Errorf("reading figma response: %w", err)
			continue
		}
		if len(body) > maxResponseBody {
			return fmt.Errorf("the figma response exceeded %d MB; ask for fewer nodes or a smaller depth", maxResponseBody>>20)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := json.Unmarshal(body, out); err != nil {
				return fmt.Errorf("decoding figma response from %s: %w", path, err)
			}
			return nil
		}
		apiErr := newAPIError(resp, body)
		if attempt == maxRetries || !httpx.RetryableStatus(resp.StatusCode) || apiErr.RetryAfter > maxRateLimitWait {
			return apiErr
		}
		lastErr = apiErr
		wait = httpx.Backoff(attempt+1, apiErr.RetryAfter)
		log.Printf("[figma] retrying in %s (attempt %d/%d) on GET %s: %s",
			wait.Round(time.Millisecond), attempt+1, maxRetries, path, apiErr.Detail())
	}
	return lastErr
}

// APIError is a non-2xx response; Error is model-facing and Detail is for logs.
type APIError struct {
	Status        int
	Message       string
	RetryAfter    time.Duration
	RateLimitType string
	PlanTier      string
}

func newAPIError(resp *http.Response, body []byte) *APIError {
	e := &APIError{
		Status:        resp.StatusCode,
		RetryAfter:    httpx.RetryAfter(resp.Header),
		RateLimitType: resp.Header.Get("X-Figma-Rate-Limit-Type"),
		PlanTier:      resp.Header.Get("X-Figma-Plan-Tier"),
	}
	var p struct {
		Err     string `json:"err"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &p) == nil {
		e.Message = text.FirstNonBlank(p.Err, p.Message)
	}
	if e.Message == "" {
		e.Message = strings.TrimSpace(string(body))
	}
	e.Message = text.Truncate(e.Message, 300)
	return e
}

// Detail returns the full diagnostic form, for logs.
func (e *APIError) Detail() string {
	d := fmt.Sprintf("figma API error: HTTP %d: %s", e.Status, e.Message)
	if e.Status == http.StatusTooManyRequests {
		d += fmt.Sprintf(" (limit type %q, plan tier %q, retry after %s)", e.RateLimitType, e.PlanTier, e.RetryAfter)
	}
	return d
}

// Error returns the sanitized, model-facing form.
func (e *APIError) Error() string {
	switch e.Status {
	case http.StatusBadRequest:
		return "Figma refused the request (" + e.Message + "). Check the node ids and options rather than retrying as is."
	case http.StatusUnauthorized, http.StatusForbidden:
		return "Figma refused the request (" + e.Message + "): the access token is expired, revoked or lacks the scope this needs, or its owner cannot open this file. Retrying will not help."
	case http.StatusNotFound:
		return "Figma has nothing at that key or id, or the token's owner cannot open it. Check the link instead of retrying."
	case http.StatusTooManyRequests:
		msg := "Figma's rate limit for this token is exhausted"
		if e.RetryAfter > 0 {
			msg += "; it resets in " + e.RetryAfter.String()
		}
		if e.RateLimitType == "low" {
			msg += ". The token belongs to a View or Collab seat, which Figma allows only a few file reads; a Dev or Full seat's token, or a plan access token, gets far more"
		}
		return msg + ". Tell the person instead of retrying now."
	}
	return fmt.Sprintf("Figma API error (HTTP %d): %s", e.Status, e.Message)
}
