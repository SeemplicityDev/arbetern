package freshworks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	maxRetries = 3
	// maxRateLimitPause bounds one wait for a product's per-minute API budget to reset.
	maxRateLimitPause = 65 * time.Second
	// requestReserve is the time a request needs after a wait, so a wait never runs into the caller's deadline.
	requestReserve = 5 * time.Second
)

// uploadClient has no deadline of its own: a note with files takes as long as the caller's context gives it.
var uploadClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type api struct {
	product    string
	baseURL    string
	authValue  string
	httpClient *http.Client
	window     httpx.Window
}

func (a *api) get(ctx context.Context, path string, query url.Values, out any) error {
	return a.do(ctx, http.MethodGet, path, query, nil, out)
}

func (a *api) send(ctx context.Context, method, path string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encoding request: %w", err)
	}
	return a.do(ctx, method, path, nil, body, out)
}

// do resends a rate-limited request once the budget resets and a failed read with backoff, never a write that may have landed.
func (a *api) do(ctx context.Context, method, path string, query url.Values, body []byte, out any) error {
	fullURL := a.baseURL + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	var (
		err  error
		wait time.Duration
	)
	for attempt := 0; attempt <= maxRetries; attempt++ {
		wait = max(wait, a.window.Left())
		if wait > 0 && !httpx.Fits(ctx, wait+requestReserve) {
			if err == nil {
				err = &APIError{Product: a.product, Status: http.StatusTooManyRequests, RetryAfter: max(wait.Round(time.Second), time.Second)}
			}
			break
		}
		if err != nil {
			logger.Warn("a request failed, trying again", logs.MethodAttr(method), logs.PathAttr(path), logs.DelayAttr(wait), logs.AttemptAttr(attempt), logs.LimitAttr(maxRetries), logs.DetailAttr(errorDetail(err)))
		}
		if serr := httpx.SleepCtx(ctx, wait); serr != nil {
			return serr
		}
		var retry bool
		if retry, err = a.attempt(ctx, method, fullURL, body, out); err == nil || !retry || attempt == maxRetries {
			break
		}
		wait = httpx.Backoff(attempt+1, retryAfter(err))
	}
	if apiErr, ok := errors.AsType[*APIError](err); ok {
		logger.Warn("a request failed", logs.MethodAttr(method), logs.PathAttr(path), logs.DetailAttr(apiErr.Detail()))
	}
	return err
}

func (a *api) attempt(ctx context.Context, method, fullURL string, body []byte, out any) (retry bool, err error) {
	var payload io.Reader
	if body != nil {
		payload = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, payload)
	if err != nil {
		return false, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return a.exchange(ctx, a.httpClient, req, out)
}

// sendForm posts a multipart form once: its files are read as they go out, so it cannot be sent a second time.
func (a *api) sendForm(ctx context.Context, path string, fields [][2]string, fileField string, files []httpx.File, out any) error {
	if wait := a.window.Left(); wait > 0 {
		if !httpx.Fits(ctx, wait+requestReserve) {
			return &APIError{Product: a.product, Status: http.StatusTooManyRequests, RetryAfter: max(wait.Round(time.Second), time.Second), write: true}
		}
		if err := httpx.SleepCtx(ctx, wait); err != nil {
			return err
		}
	}
	body, contentType, length, err := httpx.Form(fields, fileField, files)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+path, io.NopCloser(body))
	if err != nil {
		return err
	}
	req.ContentLength = length
	req.Header.Set("Content-Type", contentType)
	_, err = a.exchange(ctx, uploadClient, req, out)
	if apiErr, ok := errors.AsType[*APIError](err); ok {
		logger.Warn("a request failed", logs.MethodAttr(http.MethodPost), logs.PathAttr(path), logs.DetailAttr(apiErr.Detail()))
	}
	return err
}

func (a *api) exchange(ctx context.Context, client *http.Client, req *http.Request, out any) (retry bool, err error) {
	method := req.Method
	req.Header.Set("Authorization", a.authValue)
	req.Header.Set("Accept", "application/json")

	read := method == http.MethodGet
	resp, err := client.Do(req)
	if err != nil {
		return read && ctx.Err() == nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return read && ctx.Err() == nil, fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := newAPIError(a.product, method, resp, respBody)
		if e.Status != http.StatusTooManyRequests {
			return read && httpx.RetryableStatus(e.Status), e
		}
		if e.RetryAfter > maxRateLimitPause {
			return false, e
		}
		a.window.Close(e.RetryAfter)
		return true, e
	}
	if out == nil {
		return false, nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return false, fmt.Errorf("decoding response: %w", err)
	}
	return false, nil
}

// APIError is a non-2xx answer of a Freshworks API; Error is model-facing and Detail is for logs.
type APIError struct {
	Product    string
	Status     int
	Message    string
	RetryAfter time.Duration
	write      bool
}

func newAPIError(product, method string, resp *http.Response, body []byte) *APIError {
	e := &APIError{Product: product, Status: resp.StatusCode, RetryAfter: httpx.RetryAfter(resp.Header), write: method != http.MethodGet}
	var p struct {
		Description string `json:"description"`
		Message     string `json:"message"`
		Errors      []struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(body, &p)
	var parts []string
	if m := text.FirstNonBlank(p.Description, p.Message); m != "" {
		parts = append(parts, m)
	}
	for _, fe := range p.Errors {
		if m := strings.TrimSpace(fe.Message); m != "" {
			parts = append(parts, strings.TrimPrefix(strings.TrimSpace(fe.Field)+": "+m, ": "))
		}
	}
	e.Message = strings.Join(parts, "; ")
	if e.Message == "" {
		e.Message = strings.TrimSpace(string(body))
	}
	e.Message = text.Truncate(e.Message, 500)
	return e
}

// Error returns the model-facing form.
func (e *APIError) Error() string {
	said := ""
	if e.Message != "" {
		said = " (" + e.Message + ")"
	}
	switch {
	case e.Status == http.StatusTooManyRequests:
		msg := e.Product + "'s API rate limit for this account is spent"
		if e.RetryAfter > 0 {
			msg += "; it resets in " + e.RetryAfter.Round(time.Second).String()
		}
		return msg + ". Nothing was done: call again after that."
	case e.Status == http.StatusUnauthorized:
		return e.Product + " rejected the API key" + said + ": it is missing, expired or revoked. Retrying will not help."
	case e.Status == http.StatusForbidden:
		return e.Product + " refused this to the API key's user" + said + ": their role does not allow it. Retrying will not help."
	case e.Status == http.StatusNotFound:
		return e.Product + " has nothing at that id, or the API key's user cannot see it. Check the id instead of retrying."
	case e.Status >= 500 && e.write:
		return fmt.Sprintf("%s answered HTTP %d, a server error. It may still have taken effect: check before trying again.", e.Product, e.Status)
	case e.Status >= 500:
		return fmt.Sprintf("%s answered HTTP %d, a server error that retrying did not clear. Try again shortly.", e.Product, e.Status)
	}
	return strings.TrimSuffix(fmt.Sprintf("%s answered HTTP %d: %s", e.Product, e.Status, e.Message), ": ")
}

// Detail returns the full diagnostic form, for logs.
func (e *APIError) Detail() string {
	d := strings.TrimSuffix(fmt.Sprintf("%s API error: HTTP %d: %s", e.Product, e.Status, e.Message), ": ")
	if e.RetryAfter > 0 {
		d += " (retry after " + e.RetryAfter.String() + ")"
	}
	return d
}

func errorDetail(err error) string {
	if e, ok := errors.AsType[*APIError](err); ok {
		return e.Detail()
	}
	return err.Error()
}

func retryAfter(err error) time.Duration {
	if e, ok := errors.AsType[*APIError](err); ok {
		return e.RetryAfter
	}
	return 0
}
