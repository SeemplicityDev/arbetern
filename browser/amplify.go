package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/justmike1/arbetern/integrations/cognito"
	"github.com/justmike1/arbetern/internal/logs"
)

// A sign-in is handed out again only while it lasts this long; sessions ask for a new one before 15 minutes remain.
const reuse = 20 * time.Minute

// Amplify signs a browser in to an app that keeps its Cognito tokens the way the Amplify JavaScript library does.
type Amplify struct {
	origin   string
	pool     *cognito.Client
	username string
	password string
	now      func() time.Time

	mu      sync.Mutex
	state   State
	expires time.Time
}

// NewAmplify returns a Login that signs username in to the pool and stores the tokens in origin's local storage.
func NewAmplify(origin string, pool *cognito.Client, username, password string) (*Amplify, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("browser sign-in: the origin %q must be https://host, with no path", origin)
	}
	if username == "" || password == "" {
		return nil, fmt.Errorf("browser sign-in: the username and the password are required")
	}
	return &Amplify{origin: "https://" + u.Host, pool: pool, username: username, password: password, now: time.Now}, nil
}

// State signs in when the last sign-in is about to run out, and keeps the refresh token out of what it returns.
func (a *Amplify) State(ctx context.Context) (State, time.Time, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.expires.Sub(a.now()) > reuse {
		return a.state, a.expires, nil
	}
	t, err := a.pool.SignIn(ctx, a.username, a.password)
	if err != nil {
		return State{}, time.Time{}, err
	}
	prefix := "CognitoIdentityServiceProvider." + a.pool.ClientID()
	user := prefix + "." + t.Username
	items := []Item{
		{Name: prefix + ".LastAuthUser", Value: t.Username},
		{Name: user + ".idToken", Value: t.IDToken},
		{Name: user + ".accessToken", Value: t.AccessToken},
		{Name: user + ".clockDrift", Value: "0"},
	}
	// Without the cached user, the app asks Cognito for it from the browser, which then needs Cognito among its hosts.
	if data, err := a.pool.UserData(ctx, t.AccessToken); err == nil {
		items = append(items, Item{Name: user + ".userData", Value: string(data)})
	} else {
		logger.Warn("the sign-in carries no user data, so the app will ask Cognito for it", logs.ErrAttr(err))
	}
	a.state = State{Cookies: []json.RawMessage{}, Origins: []Origin{{Origin: a.origin, LocalStorage: items}}}
	a.expires = t.Expires
	return a.state, a.expires, nil
}
