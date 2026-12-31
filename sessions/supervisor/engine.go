package supervisor

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	engineUser      = "opencode"
	streamConnected = "supervisor.stream.connected"
	maxEventLine    = 32 << 20
	maxOutputLine   = 64 << 10
	// The engine logs an answer whole that comes after it gave up on the call, and what a tool answers stays out of the log.
	lateAnswer = "Received a response for an unknown message ID"
)

type process interface {
	Done() <-chan struct{}
	Err() error
	Stop(grace time.Duration)
	Group() int
}

type launchFunc func(cfg Config, env []string) (base, password string, proc process, err error)

type osProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
	once sync.Once
}

func (p *osProcess) Done() <-chan struct{} { return p.done }

func (p *osProcess) Group() int { return p.cmd.Process.Pid }

func (p *osProcess) Err() error {
	select {
	case <-p.done:
		return p.err
	default:
		return nil
	}
}

func (p *osProcess) Stop(grace time.Duration) {
	p.once.Do(func() {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(grace):
		}
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		<-p.done
	})
}

func launchEngine(cfg Config, env []string) (string, string, process, error) {
	port := cfg.Port
	if port == 0 {
		var err error
		if port, err = freePort(); err != nil {
			return "", "", nil, fmt.Errorf("pick a port: %w", err)
		}
	}
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return "", "", nil, err
	}
	password := hex.EncodeToString(secret)
	// Below warn, opencode adds only start-up chatter: it logs nothing about turns at any level.
	args := append(slices.Clone(cfg.Engine[1:]), "serve", "--hostname", "127.0.0.1", "--port", strconv.Itoa(port), "--print-logs", "--log-level", "warn")
	cmd := exec.Command(cfg.Engine[0], args...)
	cmd.Env = append(slices.Clone(env), "OPENCODE_SERVER_PASSWORD="+password)
	cmd.Dir = cfg.Workspace
	// Its own process group, so the shells the engine starts are stopped with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = &lineWriter{log: cfg.Logger, fallback: slog.LevelInfo}
	cmd.Stderr = &lineWriter{log: cfg.Logger, fallback: slog.LevelWarn}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return "", "", nil, fmt.Errorf("start the engine: %w", err)
	}
	p := &osProcess{cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return "http://127.0.0.1:" + strconv.Itoa(port), password, p, nil
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}

var engineLevelRe = regexp.MustCompile(`\blevel=(DEBUG|INFO|WARN|ERROR)\b`)

// The engine names a level in each line of its own log; anything else it prints is logged at the level of its stream.
func engineLevel(line string, fallback slog.Level) slog.Level {
	level := fallback
	if m := engineLevelRe.FindStringSubmatch(line); m != nil {
		_ = level.UnmarshalText([]byte(m[1]))
	}
	return level
}

type lineWriter struct {
	log      *slog.Logger
	fallback slog.Level
	mu       sync.Mutex
	buf      []byte
	// cut is set once the line in progress was logged for its length, so that the rest of it is not taken for a line.
	cut bool
}

func (w *lineWriter) line(raw []byte) {
	line := strings.TrimSpace(string(raw))
	if w.cut || line == "" {
		return
	}
	if before, _, late := strings.Cut(line, lateAnswer); late {
		line = before + lateAnswer
	}
	w.log.LogAttrs(context.Background(), engineLevel(line, w.fallback), "engine output", lineAttr(clip(line, 2000)))
}

func (w *lineWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, b...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.line(w.buf[:i])
		w.buf, w.cut = w.buf[i+1:], false
	}
	if len(w.buf) > maxOutputLine {
		w.line(w.buf)
		w.buf, w.cut = w.buf[:0], true
	}
	return len(b), nil
}

// A session with a shell keeps its caches in the workspace: the largest volume it has, and the one its checkouts are on,
// so a package manager links files out of its cache instead of copying them.
func engineEnv(cfg Config, token string, shell bool) ([]string, error) {
	caches := cfg.Home
	if shell {
		caches = cfg.Workspace
	}
	dirs := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(cfg.Home, ".config"),
		"XDG_DATA_HOME":   dataHome(cfg),
		"XDG_STATE_HOME":  filepath.Join(cfg.Home, ".local", "state"),
		"XDG_CACHE_HOME":  filepath.Join(caches, ".cache"),
		"TMPDIR":          tempDir(cfg),
	}
	env := baseEnv(cfg.Home)
	for _, name := range slices.Sorted(maps.Keys(dirs)) {
		if err := os.MkdirAll(dirs[name], 0o700); err != nil {
			return nil, err
		}
		env = append(env, name+"="+dirs[name])
	}
	env = append(env,
		"NO_COLOR=1",
		"TERM=dumb",
		"OPENCODE_DISABLE_MODELS_FETCH=1",
		"OPENCODE_DISABLE_AUTOUPDATE=1",
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_DISABLE_CLAUDE_CODE=1",
		"ANTHROPIC_API_KEY="+token,
		tokenEnv+"="+token,
		gatewayEnv+"="+cfg.Gateway,
		insideEnv+"=1",
	)
	return append(env, gitEnv(cfg, token)...), nil
}

func dataHome(cfg Config) string { return filepath.Join(cfg.Home, ".local", "share") }

// toolOutputDir is where the engine saves a tool result too large for the conversation, and tells the model to read it from.
func toolOutputDir(cfg Config) string { return filepath.Join(dataHome(cfg), "opencode", "tool-output") }

func tempDir(cfg Config) string { return filepath.Join(cfg.Home, "tmp") }

func scratchDirs(cfg Config) []string { return []string{tempDir(cfg), "/tmp"} }

func baseEnv(home string) []string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	return []string{"PATH=" + path, "HOME=" + home}
}

type engineEvent struct {
	Type string    `json:"type"`
	Data eventData `json:"data"`
}

type eventData struct {
	SessionID string          `json:"sessionID"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Message   string          `json:"assistantMessageID"`
	Delta     string          `json:"delta"`
	Text      string          `json:"text"`
	Finish    string          `json:"finish"`
	Attempt   int             `json:"attempt"`
	Action    string          `json:"action"`
	Resources []string        `json:"resources"`
	Error     json.RawMessage `json:"error"`
	Input     json.RawMessage `json:"input"`
	Metadata  json.RawMessage `json:"metadata"`
	InboxID   string          `json:"inboxID"`
	Item      json.RawMessage `json:"item"`
}

func (d eventData) args() map[string]string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(d.Input, &fields) != nil || len(fields) == 0 {
		return nil
	}
	names := slices.Sorted(maps.Keys(fields))
	names = names[:min(len(names), sessions.MaxArgs)]
	args := make(map[string]string, len(names))
	for _, name := range names {
		value := string(fields[name])
		var s string
		if json.Unmarshal(fields[name], &s) == nil {
			value = s
		}
		args[text.Truncate(name, sessions.MaxArgName)] = text.Truncate(value, sessions.MaxArgValue)
	}
	return args
}

func (d eventData) exit() *int {
	var m struct {
		Exit *int `json:"exit"`
	}
	if json.Unmarshal(d.Metadata, &m) != nil {
		return nil
	}
	return m.Exit
}

func (d eventData) errorText() string {
	var o struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if json.Unmarshal(d.Error, &o) == nil && (o.Message != "" || o.Type != "") {
		if o.Message == "" {
			return o.Type
		}
		return o.Message
	}
	var s string
	_ = json.Unmarshal(d.Error, &s)
	return s
}

type engineMessage struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Finish  string `json:"finish"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Error json.RawMessage `json:"error"`
}

func (m engineMessage) text() string {
	var parts []string
	for _, c := range m.Content {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

type engineAPI struct {
	base     string
	password string
	http     *http.Client
}

func newEngineAPI(base, password string) *engineAPI {
	return &engineAPI{base: base, password: password, http: &http.Client{Transport: directTransport()}}
}

func (a *engineAPI) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return a.send(ctx, method, path, in, out)
}

func (a *engineAPI) send(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(engineUser, a.password)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("engine %s %s: HTTP %d: %s", method, path, resp.StatusCode, clip(string(raw), 300))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (a *engineAPI) waitReady(ctx context.Context, proc process, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		err := a.call(ctx, http.MethodGet, "/api/info", nil, nil)
		if err == nil {
			return nil
		}
		select {
		case <-proc.Done():
			return fmt.Errorf("the engine exited before it was ready: %v", proc.Err())
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the engine was not ready after %s: %w", limit, err)
		}
	}
}

func (a *engineAPI) createSession(ctx context.Context, provider, model string) (string, error) {
	in := map[string]any{"metadata": map[string]any{"origin": "arbetern"}}
	if model != "" {
		in["model"] = map[string]string{"id": model, "providerID": provider}
	}
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := a.call(ctx, http.MethodPost, "/api/session", in, &out); err != nil {
		return "", err
	}
	if out.Data.ID == "" {
		return "", errors.New("the engine returned no session id")
	}
	return out.Data.ID, nil
}

func (a *engineAPI) prompt(ctx context.Context, session, id, text string) error {
	return a.call(ctx, http.MethodPost, "/api/session/"+url.PathEscape(session)+"/prompt", map[string]string{"id": id, "text": text}, nil)
}

// ask puts a question to a session's model beside its conversation, which keeps neither the question nor the answer.
func (a *engineAPI) ask(ctx context.Context, session, question string) (string, error) {
	var out struct {
		Data struct {
			Text string `json:"text"`
		} `json:"data"`
	}
	err := a.send(ctx, http.MethodPost, "/api/session/"+url.PathEscape(session)+"/generate", map[string]string{"prompt": question}, &out)
	return out.Data.Text, err
}

func (a *engineAPI) interrupt(ctx context.Context, session string) error {
	return a.call(ctx, http.MethodPost, "/api/session/"+url.PathEscape(session)+"/interrupt", nil, nil)
}

func (a *engineAPI) remove(ctx context.Context, session string) error {
	return a.call(ctx, http.MethodDelete, "/api/session/"+url.PathEscape(session), nil, nil)
}

func (a *engineAPI) active(ctx context.Context, session string) (bool, error) {
	var out struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := a.call(ctx, http.MethodGet, "/api/session/active", nil, &out); err != nil {
		return false, err
	}
	_, ok := out.Data[session]
	return ok, nil
}

func (a *engineAPI) recent(ctx context.Context, session string) ([]engineMessage, error) {
	var out struct {
		Data []engineMessage `json:"data"`
	}
	err := a.call(ctx, http.MethodGet, "/api/session/"+url.PathEscape(session)+"/message?order=desc&limit=100", nil, &out)
	return out.Data, err
}

func (a *engineAPI) pendingPermissions(ctx context.Context, session string) ([]eventData, error) {
	var out struct {
		Data []eventData `json:"data"`
	}
	err := a.call(ctx, http.MethodGet, "/api/session/"+url.PathEscape(session)+"/permission", nil, &out)
	return out.Data, err
}

func (a *engineAPI) reject(ctx context.Context, session, request, message string) error {
	path := "/api/session/" + url.PathEscape(session) + "/permission/" + url.PathEscape(request) + "/reply"
	return a.call(ctx, http.MethodPost, path, map[string]string{"decision": "reject", "message": message}, nil)
}

func (a *engineAPI) stream(ctx context.Context, out chan<- engineEvent, log *slog.Logger) {
	for ctx.Err() == nil {
		err := a.readStream(ctx, out)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Warn("the engine's event stream broke, reading it again", logs.ErrAttr(err))
		}
		sleep(ctx, 300*time.Millisecond)
	}
}

func (a *engineAPI) readStream(ctx context.Context, out chan<- engineEvent) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/api/event", nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(engineUser, a.password)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	send := func(e engineEvent) bool {
		select {
		case out <- e:
			return true
		case <-ctx.Done():
			return false
		}
	}
	if !send(engineEvent{Type: streamConnected}) {
		return nil
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), maxEventLine)
	var data []byte
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case len(line) == 0:
			if len(data) == 0 {
				continue
			}
			var e engineEvent
			if json.Unmarshal(data, &e) == nil && e.Type != "" && !send(e) {
				return nil
			}
			data = data[:0]
		case bytes.HasPrefix(line, []byte("data:")):
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(line[5:], []byte(" "))...)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
