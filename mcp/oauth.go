package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	tokenTimeout      = 30 * time.Second
	tokenRefreshAhead = time.Minute
	maxTokenResponse  = 1 << 20
)

// OAuth is an OAuth 2.0 client-credentials grant whose access token authorizes every request to a connector.
type OAuth struct {
	TokenURL     string `json:"token_url"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

func cleanOAuth(in *OAuth, previous *OAuth) *OAuth {
	if in == nil || strings.TrimSpace(in.TokenURL) == "" {
		return nil
	}
	o := &OAuth{
		TokenURL:     strings.TrimSpace(in.TokenURL),
		ClientID:     strings.TrimSpace(in.ClientID),
		ClientSecret: strings.TrimSpace(in.ClientSecret),
		Scope:        strings.TrimSpace(in.Scope),
	}
	if o.ClientSecret == MaskedValue {
		o.ClientSecret = ""
		if previous != nil {
			o.ClientSecret = previous.ClientSecret
		}
	}
	return o
}

func validateOAuth(o *OAuth, headers map[string]string) error {
	u, err := url.Parse(o.TokenURL)
	switch {
	case err != nil || u.Scheme != "https" || u.Host == "":
		return errors.New("oauth.token_url must be an absolute https URL")
	case o.ClientID == "":
		return errors.New("oauth.client_id is required")
	case o.ClientSecret == "":
		return errors.New("oauth.client_secret is required; a stored one is dropped when the connector or token URL moves to another server")
	}
	if err := httpx.ValidateURL(o.TokenURL); err != nil {
		return err
	}
	for _, f := range [][2]string{{"client_id", o.ClientID}, {"client_secret", o.ClientSecret}, {"scope", o.Scope}} {
		for _, ref := range EnvRefs(f[1]) {
			if !EnvAllowed(ref) {
				return fmt.Errorf("oauth.%s references ${%s}, which connectors may not read; "+
					"only MCP_* variables and those listed in MCP_ALLOWED_ENV are available", f[0], ref)
			}
		}
	}
	for k := range headers {
		if strings.EqualFold(k, "Authorization") {
			return errors.New("set either an Authorization header or oauth, not both")
		}
	}
	return nil
}

type tokenCache struct {
	client *http.Client
	mu     sync.Mutex
	tokens map[[sha256.Size]byte]cachedToken
}

type cachedToken struct {
	value   string
	expires time.Time
}

func newTokenCache() *tokenCache {
	return &tokenCache{client: httpx.SafeClient(tokenTimeout, 0), tokens: map[[sha256.Size]byte]cachedToken{}}
}

func (tc *tokenCache) get(ctx context.Context, o OAuth) (string, error) {
	id, secret, scope := expandEnv(o.ClientID), expandEnv(o.ClientSecret), expandEnv(o.Scope)
	key := sha256.Sum256([]byte(strings.Join([]string{o.TokenURL, id, secret, scope}, "\x00")))
	tc.mu.Lock()
	cached, ok := tc.tokens[key]
	tc.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.value, nil
	}
	value, ttl, err := tc.request(ctx, o.TokenURL, id, secret, scope)
	if err != nil {
		return "", err
	}
	now := time.Now()
	tc.mu.Lock()
	defer tc.mu.Unlock()
	for k, t := range tc.tokens {
		if now.After(t.expires) {
			delete(tc.tokens, k)
		}
	}
	tc.tokens[key] = cachedToken{value: value, expires: now.Add(max(ttl-tokenRefreshAhead, ttl/2))}
	return value, nil
}

func (tc *tokenCache) request(ctx context.Context, tokenURL, id, secret, scope string) (string, time.Duration, error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	if scope != "" {
		form.Set("scope", scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(id, secret)
	resp, err := tc.client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse))
	if err != nil {
		return "", 0, fmt.Errorf("reading the token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("token endpoint returned HTTP %d: %s", resp.StatusCode, text.Truncate(strings.TrimSpace(string(body)), 300))
	}
	var t struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &t); err != nil || t.AccessToken == "" {
		return "", 0, errors.New("token endpoint returned no access_token")
	}
	if t.TokenType != "" && !strings.EqualFold(t.TokenType, "bearer") {
		return "", 0, fmt.Errorf("token endpoint returned a %q token, not a bearer token", t.TokenType)
	}
	ttl := time.Duration(t.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	return t.AccessToken, ttl, nil
}
