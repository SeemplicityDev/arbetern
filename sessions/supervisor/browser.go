package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const (
	browserServer  = "playwright"
	browserCommand = "playwright-mcp"
	signInRenew    = 15 * time.Minute
	signInTimeout  = 30 * time.Second
)

var signedOut = json.RawMessage(`{"cookies":[],"origins":[]}`)

// browser is a session's browser: the local MCP server that drives it and the sign-in file it opens with.
type browser struct {
	command []string
	note    string
	state   string
	login   bool

	mu      sync.Mutex
	expires time.Time
	tried   time.Time
	trying  bool
	refused string
}

// setUpBrowser writes the browser's settings; the gateway is its proxy, with the session token as the password.
func setUpBrowser(cfg Config, b *sessions.Browser) (*browser, error) {
	bin, err := exec.LookPath(browserCommand)
	if err != nil {
		return nil, fmt.Errorf("this session's image has no %s", browserCommand)
	}
	dir := filepath.Join(cfg.Home, ".config", "arbetern", "browser")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	state := filepath.Join(dir, "state.json")
	if err := replaceFile(state, signedOut); err != nil {
		return nil, err
	}
	settings, err := json.MarshalIndent(map[string]any{
		"browser": map[string]any{
			"browserName": "chromium",
			"isolated":    true,
			"launchOptions": map[string]any{
				"headless":        true,
				"chromiumSandbox": false,
				"proxy":           map[string]any{"server": cfg.Gateway, "username": "session", "password": cfg.Token},
			},
			"contextOptions": map[string]any{"storageState": state},
		},
		"outputDir": filepath.Join(cfg.Workspace, "browser"),
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	conf := filepath.Join(dir, "mcp.json")
	if err := os.Remove(conf); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.WriteFile(conf, settings, 0o400); err != nil {
		return nil, err
	}
	return &browser{command: []string{bin, "--config", conf}, note: b.Note, state: state, login: b.Login}, nil
}

func replaceFile(path string, body []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(body)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// signIn fetches a fresh sign-in for the turn; a refusal, such as a read-only task, leaves the browser as it was.
func (s *supervisor) signIn(ctx context.Context, turn string) {
	b := s.browser
	var out sessions.BrowserLogin
	err := s.gw.post(ctx, sessions.PathBrowserLogin, signInTimeout, struct{}{}, &out)
	if err == nil {
		err = replaceFile(b.state, out.State)
	}
	var refused *statusError
	b.mu.Lock()
	b.tried, b.trying = time.Now(), false
	switch {
	case err == nil:
		b.expires, b.refused = out.ExpiresAt, ""
	case errors.As(err, &refused) && refused.code == http.StatusForbidden:
		b.refused = turn
	}
	closed := b.refused == turn
	b.mu.Unlock()
	switch {
	case err == nil, errors.Is(err, errGone):
	case closed:
		s.log.Info("the browser is closed for this request", logs.TurnAttr(turn))
	default:
		s.note(turn, "the browser could not be signed in: "+err.Error())
	}
}

// renewSignIn starts a sign-in in the background when the one the browser holds is about to run out.
func (s *supervisor) renewSignIn() {
	b := s.browser
	if b == nil || !b.login || !s.running() {
		return
	}
	turn := s.turn.key
	b.mu.Lock()
	due := !b.trying && b.refused != turn && time.Since(b.tried) > s.cfg.tune.signInRetry && time.Until(b.expires) < signInRenew
	if due {
		b.trying = true
	}
	b.mu.Unlock()
	if due {
		go s.signIn(context.Background(), turn)
	}
}
