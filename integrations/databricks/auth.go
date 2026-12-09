package databricks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/justmike1/arbetern/internal/text"
)

const (
	// oauthScope is what the Databricks SDK requests for service-principal M2M tokens.
	oauthScope          = "all-apis"
	authTimeout         = 30 * time.Second
	tokenRefreshAhead   = time.Minute
	maxAuthResponseBody = 1 << 20
)

// Auth signs in as one service principal (OAuth machine-to-machine) and keeps a bearer token per workspace.
type Auth struct {
	clientID     string
	clientSecret string
	httpClient   *http.Client
	minting      singleflight.Group

	mu     sync.Mutex
	tokens map[string]hostToken
}

// A token is minted at one workspace's {host}/oidc/v1/token and rejected by every other workspace.
type hostToken struct {
	accessToken string
	expiry      time.Time
}

// NewAuth returns the sign-in of the service principal with this OAuth client ID and secret.
func NewAuth(clientID, clientSecret string) *Auth {
	return &Auth{
		clientID:     strings.TrimSpace(clientID),
		clientSecret: strings.TrimSpace(clientSecret),
		httpClient: &http.Client{
			Timeout:       authTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		tokens: map[string]hostToken{},
	}
}

// Token returns a bearer token for the workspace at host (as NormalizeHost spells it); the service principal must be a member of that workspace.
func (a *Auth) Token(ctx context.Context, host string) (string, error) {
	if host == "" {
		return "", fmt.Errorf("databricks host is not configured")
	}
	if tok, ok := a.cached(host); ok {
		return tok, nil
	}
	// One sign-in per workspace runs at a time and outlives a caller that gives up, so the callers waiting on it still get its token.
	minted := a.minting.DoChan(host, func() (any, error) {
		if tok, ok := a.cached(host); ok {
			return tok, nil
		}
		return a.mint(host)
	})
	select {
	case r := <-minted:
		tok, _ := r.Val.(string)
		return tok, r.Err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a *Auth) cached(host string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.tokens[host]
	return t.accessToken, ok && time.Until(t.expiry) > tokenRefreshAhead
}

func (a *Auth) mint(host string) (string, error) {
	if a.clientID == "" || a.clientSecret == "" {
		return "", fmt.Errorf("databricks client ID and client secret are required")
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {oauthScope}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, host+"/oidc/v1/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.SetBasicAuth(a.clientID, a.clientSecret)

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("databricks token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAuthResponseBody))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("databricks token endpoint returned %s: %s", resp.Status, text.Truncate(string(body), 300))
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil {
		return "", fmt.Errorf("parse databricks token response: %w", err)
	}
	if tr.AccessToken == "" {
		return "", fmt.Errorf("databricks token endpoint returned no access_token")
	}
	ttl := time.Duration(tr.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	a.mu.Lock()
	a.tokens[host] = hostToken{accessToken: tr.AccessToken, expiry: time.Now().Add(ttl)}
	a.mu.Unlock()
	return tr.AccessToken, nil
}

// NormalizeHost spells a workspace as an https origin without a trailing slash; bare hostnames are accepted.
func NormalizeHost(raw string) string {
	h := strings.TrimRight(strings.TrimSpace(raw), "/")
	if h == "" {
		return ""
	}
	if !strings.HasPrefix(h, "http://") && !strings.HasPrefix(h, "https://") {
		h = "https://" + h
	}
	return h
}
