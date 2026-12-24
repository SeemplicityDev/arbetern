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

	"golang.org/x/sync/singleflight"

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
	client  *http.Client
	minting singleflight.Group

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

func (o OAuth) expanded() OAuth {
	return OAuth{TokenURL: o.TokenURL, ClientID: expandEnv(o.ClientID), ClientSecret: expandEnv(o.ClientSecret), Scope: expandEnv(o.Scope)}
}

func (o OAuth) key() [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.Join([]string{o.TokenURL, o.ClientID, o.ClientSecret, o.Scope}, "\x00")))
}

func (tc *tokenCache) get(ctx context.Context, o OAuth) (string, error) {
	o = o.expanded()
	key := o.key()
	if value, ok := tc.cached(key); ok {
		return value, nil
	}
	// The request outlives a caller that gives up, so the callers waiting on it still get its token.
	minted := tc.minting.DoChan(string(key[:]), func() (any, error) {
		if value, ok := tc.cached(key); ok {
			return value, nil
		}
		return tc.mint(key, o)
	})
	select {
	case r := <-minted:
		value, _ := r.Val.(string)
		return value, r.Err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (tc *tokenCache) cached(key [sha256.Size]byte) (string, bool) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	t, ok := tc.tokens[key]
	return t.value, ok && time.Now().Before(t.expires)
}

func (tc *tokenCache) drop(o OAuth, token string) {
	key := o.expanded().key()
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if tc.tokens[key].value == token {
		delete(tc.tokens, key)
	}
}

func (tc *tokenCache) mint(key [sha256.Size]byte, o OAuth) (string, error) {
	value, ttl, err := tc.request(o)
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

func (tc *tokenCache) request(o OAuth) (string, time.Duration, error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	if o.Scope != "" {
		form.Set("scope", o.Scope)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, o.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(o.ClientID, o.ClientSecret)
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
