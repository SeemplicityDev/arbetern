package salesforce

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/justmike1/arbetern/internal/safego"
)

const (
	defaultAPIVersion = "v62.0"
	defaultLoginURL   = "https://login.salesforce.com"

	// Response body size limit for io.LimitReader.
	maxResponseBody = 10 << 20 // 10 MB

	// Safety cap on total records accumulated during pagination.
	maxQueryRecords = 10_000
)

// Client provides access to the Salesforce REST API using OAuth 2.0 client credentials.
type Client struct {
	loginURL   string // e.g. "https://login.salesforce.com" or "https://test.salesforce.com"
	apiVersion string // e.g. "v62.0"
	httpClient *http.Client

	// OAuth 2.0 client credentials.
	consumerKey    string
	consumerSecret string

	held     atomic.Pointer[grant] // nil until the first sign-in
	renewing singleflight.Group
}

// A token is only good at the instance that issued it, so both are replaced together.
type grant struct {
	accessToken string
	instanceURL string // e.g. "https://yourorg.my.salesforce.com"
	expires     time.Time
}

// NewClient creates a Salesforce API client using the OAuth 2.0 client credentials flow.
// If the initial token fetch fails the client is still returned in a disconnected
// state and a background goroutine retries every 5 seconds until it succeeds.
func NewClient(consumerKey, consumerSecret, loginURL string) *Client {
	if loginURL == "" {
		loginURL = defaultLoginURL
	}
	c := &Client{
		loginURL:       strings.TrimRight(loginURL, "/"),
		apiVersion:     defaultAPIVersion,
		consumerKey:    consumerKey,
		consumerSecret: consumerSecret,
		httpClient:     &http.Client{Timeout: 30 * time.Second},
	}

	if g, err := c.signIn(); err != nil {
		log.Printf("[salesforce] initial OAuth failed, will retry every 5s: %v", err)
		safego.Go("salesforce: connect retry", c.retryConnect)
	} else {
		log.Printf("[salesforce] OAuth token acquired, instance URL: %s (expires %s)",
			g.instanceURL, g.expires.Format(time.RFC3339))
	}

	return c
}

// retryConnect attempts to acquire an OAuth token every 5 seconds until it succeeds.
func (c *Client) retryConnect() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		g, err := c.signIn()
		if err != nil {
			log.Printf("[salesforce] OAuth retry failed: %v", err)
			continue
		}
		log.Printf("[salesforce] OAuth token acquired after retry, instance URL: %s (expires %s)",
			g.instanceURL, g.expires.Format(time.RFC3339))
		return
	}
}

func (c *Client) signIn() (*grant, error) {
	tokenURL := c.loginURL + "/services/oauth2/token"

	payload := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {c.consumerKey},
		"client_secret": {c.consumerSecret},
	}

	resp, err := c.httpClient.PostForm(tokenURL, payload)
	if err != nil {
		return nil, fmt.Errorf("token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return nil, fmt.Errorf("read token response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token endpoint returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		InstanceURL string `json:"instance_url"`
		IssuedAt    string `json:"issued_at"` // Unix timestamp in milliseconds
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return nil, fmt.Errorf("unmarshal token response: %w", err)
	}
	if tokenResp.AccessToken == "" {
		return nil, fmt.Errorf("empty access token in response: %s", string(body))
	}
	if tokenResp.InstanceURL == "" {
		return nil, fmt.Errorf("token response has no instance_url")
	}

	g := &grant{
		accessToken: tokenResp.AccessToken,
		instanceURL: strings.TrimRight(tokenResp.InstanceURL, "/"),
		// Salesforce client_credentials tokens typically last 2 hours.
		// Refresh 5 minutes before expiry to avoid edge-case failures.
		expires: time.Now().Add(115 * time.Minute),
	}
	c.held.Store(g)
	return g, nil
}

// Ready reports whether the client has successfully obtained at least one OAuth token.
func (c *Client) Ready() bool {
	return c.held.Load() != nil
}

func (c *Client) current() (*grant, error) {
	g := c.held.Load()
	if g == nil {
		return nil, fmt.Errorf("salesforce client not connected (OAuth pending)")
	}
	if time.Now().Before(g.expires) {
		return g, nil
	}
	return c.renew(g)
}

func (c *Client) renew(old *grant) (*grant, error) {
	v, err, _ := c.renewing.Do("token", func() (any, error) {
		if g := c.held.Load(); g != old {
			return g, nil
		}
		log.Printf("[salesforce] OAuth token expired or rejected, refreshing...")
		return c.signIn()
	})
	if err != nil {
		return nil, err
	}
	return v.(*grant), nil
}

// apiRequest makes an authenticated GET request to the Salesforce REST API; a rejected token is replaced once.
func (c *Client) apiRequest(path string) (*http.Response, error) {
	g, err := c.current()
	if err != nil {
		return nil, fmt.Errorf("get OAuth token: %w", err)
	}
	resp, err := c.send(g, path)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	_ = resp.Body.Close()
	if g, err = c.renew(g); err != nil {
		return nil, fmt.Errorf("get OAuth token: %w", err)
	}
	return c.send(g, path)
}

func (c *Client) send(g *grant, path string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, g.instanceURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+g.accessToken)
	req.Header.Set("Accept", "application/json")
	return c.httpClient.Do(req)
}

// ── SOQL Query API ─────────────────────────────────────────────────────────

// QueryResult is the response envelope from the Salesforce Query API.
type QueryResult struct {
	TotalSize      int              `json:"totalSize"`
	Done           bool             `json:"done"`
	NextRecordsURL string           `json:"nextRecordsUrl"`
	Records        []map[string]any `json:"records"`
}

// Query executes a SOQL query and returns all results (follows nextRecordsUrl automatically).
// Accumulation is capped at 10 000 records to prevent unbounded memory growth.
func (c *Client) Query(soql string) (*QueryResult, error) {
	path := fmt.Sprintf("/services/data/%s/query?q=%s", c.apiVersion, url.QueryEscape(soql))

	var allRecords []map[string]any
	totalSize := 0

	for {
		resp, err := c.apiRequest(path)
		if err != nil {
			return nil, fmt.Errorf("query request failed: %w", err)
		}

		respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
		_ = resp.Body.Close()

		if err != nil {
			return nil, fmt.Errorf("read query response: %w", err)
		}

		if resp.StatusCode != http.StatusOK {
			// Parse Salesforce error format.
			var sfErrors []SFError
			if json.Unmarshal(respBody, &sfErrors) == nil && len(sfErrors) > 0 {
				return nil, fmt.Errorf("SOQL query failed: %s — %s", sfErrors[0].ErrorCode, sfErrors[0].Message)
			}
			return nil, fmt.Errorf("query returned HTTP %d: %s", resp.StatusCode, string(respBody))
		}

		var result QueryResult
		if err := json.Unmarshal(respBody, &result); err != nil {
			return nil, fmt.Errorf("unmarshal query response: %w", err)
		}

		allRecords = append(allRecords, result.Records...)
		totalSize = result.TotalSize

		if result.Done || result.NextRecordsURL == "" || len(allRecords) >= maxQueryRecords {
			break
		}
		path = result.NextRecordsURL
	}

	if len(allRecords) > maxQueryRecords {
		allRecords = allRecords[:maxQueryRecords]
	}

	return &QueryResult{
		TotalSize: totalSize,
		Done:      true,
		Records:   allRecords,
	}, nil
}

// SFError represents a Salesforce REST API error.
type SFError struct {
	Message   string   `json:"message"`
	ErrorCode string   `json:"errorCode"`
	Fields    []string `json:"fields"`
}

// ── Describe API ───────────────────────────────────────────────────────────

// FieldInfo describes a single field on a Salesforce object.
type FieldInfo struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Type  string `json:"type"`
}

// DescribeResult holds the basic describe response for an SObject.
type DescribeResult struct {
	Name   string      `json:"name"`
	Label  string      `json:"label"`
	Fields []FieldInfo `json:"fields"`
}

// Describe returns metadata (fields, labels, types) for a Salesforce object.
func (c *Client) Describe(objectName string) (*DescribeResult, error) {
	path := fmt.Sprintf("/services/data/%s/sobjects/%s/describe", c.apiVersion, url.PathEscape(objectName))

	resp, err := c.apiRequest(path)
	if err != nil {
		return nil, fmt.Errorf("describe request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return nil, fmt.Errorf("read describe response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("describe returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	var result DescribeResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal describe response: %w", err)
	}

	return &result, nil
}

// ── Identity / Validation ──────────────────────────────────────────────────

// UserInfo holds the identity of the authenticated Salesforce user.
type UserInfo struct {
	UserID      string `json:"user_id"`
	OrgID       string `json:"organization_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	UserType    string `json:"user_type"`
	IsActive    bool   `json:"active"`
	OrgName     string `json:"-"`
	InstanceURL string `json:"-"`
}

// GetIdentity calls the Salesforce identity endpoint to verify connectivity
// and return information about the authenticated user.
func (c *Client) GetIdentity() (*UserInfo, error) {
	resp, err := c.apiRequest("/services/oauth2/userinfo")
	if err != nil {
		return nil, fmt.Errorf("identity request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return nil, fmt.Errorf("read identity response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("identity endpoint returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	var raw struct {
		Sub      string `json:"sub"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		OrgID    string `json:"organization_id"`
		UserID   string `json:"user_id"`
		Username string `json:"preferred_username"`
		UserType string `json:"user_type"`
		Active   bool   `json:"active"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("unmarshal identity: %w", err)
	}

	return &UserInfo{
		UserID:      raw.UserID,
		OrgID:       raw.OrgID,
		Username:    raw.Username,
		DisplayName: raw.Name,
		Email:       raw.Email,
		UserType:    raw.UserType,
		IsActive:    raw.Active,
		InstanceURL: c.InstanceURL(),
	}, nil
}

// InstanceURL returns the resolved Salesforce instance URL.
func (c *Client) InstanceURL() string {
	if g := c.held.Load(); g != nil {
		return g.instanceURL
	}
	return ""
}
