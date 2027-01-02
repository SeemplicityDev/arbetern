// Package gateway is the only door a session pod has into arbetern: its prompts and events, the model, git and the tools.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/sessions"
)

const (
	requestTimeout     = 45 * time.Second
	transferTimeout    = 30 * time.Minute
	pollGrace          = 15 * time.Second
	toolGrace          = 16 * time.Minute
	defaultConfirmWait = 10 * time.Minute
	maxTokenLength     = 256
	maxBodyBytes       = 2 << 20
	defaultGitURL      = "https://github.com"
)

var browserHeaders = []string{"Origin", "Sec-Fetch-Site", "Cookie"}

var logger = logs.For("gateway")

// Options configures the gateway.
type Options struct {
	Controller *sessions.Controller
	Toolbox    sessions.Toolbox
	Access     sessions.Authorizer
	Audit      sessions.Auditor
	Usage      func(billing.Event)
	// Turns and Calls feed the performance series each finished turn and each messages round-trip to the model API; nil records none.
	Turns func(metrics.Turn)
	Calls func(metrics.Call)
	// Provider serves the model routes; nil turns them off.
	Provider llm.Provider
	// Subscriptions answer a person's model calls before Provider does, each person's from their own plan; nil has every call go to Provider.
	Subscriptions Subscriptions
	GitURL        string
	GitToken      func(context.Context) (string, error)
	// GitAuthor is the commit identity sessions are told to use; nil leaves it to the pod.
	GitAuthor    func(context.Context) (name, email string, err error)
	Models       []string
	ConfirmWait  time.Duration
	Instructions string
	// Browser lets code sessions drive a browser through the gateway; nil, or no hosts, turns it off.
	Browser *Browser
	// Downloads lets code sessions fetch from the listed hosts through the gateway; nil, or no hosts, turns it off.
	Downloads *Downloads
	// ContainersNote is added to the instructions of a session whose pod has a container engine.
	ContainersNote string
	// AttachmentsNote is added to the instructions of a session that may hand files over; empty tells no session about them.
	AttachmentsNote string
	// ConsoleURL is the console's address, for the links a session is given to the files it handed over; empty gives none.
	ConsoleURL string

	tunnelCheck time.Duration
	burstQuiet  time.Duration
}

type gateway struct {
	o       Options
	c       *sessions.Controller
	models  map[string]*httputil.ReverseProxy
	git     *httputil.ReverseProxy
	gitUp   *url.URL
	gitRefs *http.Client
	limits  *limiter
	bodies  *reservoir
	tunnels *tunnels
	fetch   *httputil.ReverseProxy
	bursts  *burstLog
	noHour  hourRefusals
}

type caller struct {
	s     *sessions.Session
	model string
	// asked is the body of a model call as the pod sent it.
	asked []byte
	// fixed is the share of a model call that is not the conversation.
	fixed float64
	// plain is a model call that asks for the hour's cache, as it goes upstream without asking; nil for any other call.
	plain []byte
}

func (c *caller) fixedTokens(read int64) int64 { return int64(float64(read) * c.fixed) }

func (c *caller) effort() string {
	if c.s.Harness == nil {
		return ""
	}
	return c.s.Harness.Effort
}

func (c *caller) hourCache() bool { return c.s.Harness != nil && c.s.Harness.HourCache }

type callerKey struct{}

func callerFrom(req *http.Request) *caller {
	c, _ := req.Context().Value(callerKey{}).(*caller)
	return c
}

// New returns the API session pods call; every route authenticates with the session's token.
func New(o Options) http.Handler {
	if o.Controller == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "temporarily unavailable")
		})
	}
	if o.ConfirmWait <= 0 {
		o.ConfirmWait = defaultConfirmWait
	}
	if o.Browser != nil && o.Browser.Hosts.Empty() {
		o.Browser = nil
	}
	if o.tunnelCheck <= 0 {
		o.tunnelCheck = defaultTunnelCheck
	}
	if o.Downloads != nil && o.Downloads.Hosts.Empty() {
		o.Downloads = nil
	}
	if o.burstQuiet <= 0 {
		o.burstQuiet = defaultBurstQuiet
	}
	o.ConsoleURL = strings.TrimRight(strings.TrimSpace(o.ConsoleURL), "/")
	g := &gateway{
		o: o, c: o.Controller, limits: newLimiter(), bodies: newReservoir(maxBufferedBodies),
		tunnels: &tunnels{open: map[string]*turnTunnels{}}, bursts: newBurstLog(),
	}
	if o.Downloads != nil {
		g.fetch = g.newDownloadProxy(o.Downloads)
	}
	if o.Provider != nil {
		g.models = map[string]*httputil.ReverseProxy{}
		for _, api := range modelAPIs {
			if proxy := g.newModelProxy(o.Provider, api); proxy != nil {
				g.models[api.name] = proxy
			}
		}
	}
	if o.GitToken != nil {
		if u := upstream(o.GitURL, defaultGitURL); u != nil {
			auth := gitAuth{token: o.GitToken, next: upstreamTransport()}
			g.git, g.gitUp = newGitProxy(u, auth), u
			g.gitRefs = &http.Client{Transport: auth, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+sessions.PathCheckIn, g.handleCheckIn)
	mux.HandleFunc("POST "+sessions.PathPoll, g.handlePoll)
	mux.HandleFunc("POST "+sessions.PathEvents, g.handleEvents)
	mux.HandleFunc("POST "+sessions.PathEnded, g.handleEnded)
	mux.HandleFunc("POST "+sessions.PathMCP, g.handleMCP)
	mux.HandleFunc("GET "+sessions.PathMCP, mcpOnlyPost)
	mux.HandleFunc("DELETE "+sessions.PathMCP, mcpOnlyPost)
	mux.HandleFunc("POST "+sessions.PathModel+"/v1/messages", g.handleModel(messagesAPI))
	mux.HandleFunc("POST "+sessions.PathModel+"/v1/messages/count_tokens", g.handleModel(messagesAPI))
	mux.HandleFunc("GET "+sessions.PathModel+"/v1/models", g.handleModel(messagesAPI))
	mux.HandleFunc("GET "+sessions.PathModel+"/v1/models/{model}", g.handleModel(messagesAPI))
	mux.HandleFunc("POST "+sessions.PathChat+"/v1/chat/completions", g.handleModel(chatAPI))
	mux.HandleFunc("GET "+sessions.PathGit+"/{owner}/{repo}/info/refs", g.handleGit)
	mux.HandleFunc("POST "+sessions.PathGit+"/{owner}/{repo}/git-upload-pack", g.handleGit)
	mux.HandleFunc("POST "+sessions.PathGit+"/{owner}/{repo}/git-receive-pack", g.handleGit)
	mux.HandleFunc("POST "+sessions.PathBrowserLogin, g.handleBrowserLogin)
	mux.HandleFunc("GET "+sessions.PathDownload+"/", g.handleDownload)
	mux.HandleFunc("PUT "+sessions.PathAttachments+"/{name}", g.handleAttach)
	mux.HandleFunc("PUT "+sessions.PathUnpushed+"/{owner}/{repo}", g.handleUnpushed)
	api := g.authenticate(mux)
	if o.Browser == nil {
		return api
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodConnect {
			g.handleConnect(w, req)
			return
		}
		api.ServeHTTP(w, req)
	})
}

func upstream(raw, fallback string) *url.URL {
	if strings.TrimSpace(raw) == "" {
		raw = fallback
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		logger.Warn("an upstream URL is not an http(s) URL, so its proxy is off")
		return nil
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host, Path: strings.TrimSuffix(u.Path, "/")}
}

func mcpOnlyPost(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", http.MethodPost)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func writeError(w http.ResponseWriter, status int, msg string) {
	httpx.WriteJSON(w, status, map[string]string{"error": msg})
}

func oneHeader(h http.Header, name string) (string, bool) {
	vals := h.Values(name)
	if len(vals) != 1 {
		return "", false
	}
	v := strings.TrimSpace(vals[0])
	return v, v != ""
}

func bearer(h http.Header) (string, bool) {
	v, ok := oneHeader(h, "Authorization")
	scheme, token, cut := strings.Cut(v, " ")
	token = strings.TrimSpace(token)
	return token, ok && cut && strings.EqualFold(scheme, "Bearer") && token != ""
}

func sessionToken(h http.Header) (string, bool) {
	a, hasA := bearer(h)
	b, hasB := oneHeader(h, "X-Api-Key")
	switch {
	case hasA && hasB && a != b:
		return "", false
	case hasA:
		return a, len(a) <= maxTokenLength
	case hasB:
		return b, len(b) <= maxTokenLength
	}
	return "", false
}

func proxied(path string) bool {
	return slices.ContainsFunc([]string{sessions.PathModel, sessions.PathChat, sessions.PathGit, sessions.PathDownload}, func(prefix string) bool {
		return strings.HasPrefix(path, prefix+"/")
	})
}

// deadline replaces the listener's short timeouts with the one the route needs; only short calls outlive a client that left.
func (g *gateway) deadline(w http.ResponseWriter, req *http.Request) (context.Context, context.CancelFunc) {
	var d time.Duration
	switch path := req.URL.Path; {
	case path == sessions.PathPoll:
		d = g.c.Config().PollWait + pollGrace
	case path == sessions.PathMCP:
		d = g.o.ConfirmWait + toolGrace
	case proxied(path), strings.HasPrefix(path, sessions.PathAttachments+"/"):
		d = transferTimeout
	default:
		return context.WithTimeout(context.WithoutCancel(req.Context()), requestTimeout)
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(d))
	_ = rc.SetWriteDeadline(time.Now().Add(d))
	return context.WithTimeout(req.Context(), d)
}

func (g *gateway) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		for _, h := range browserHeaders {
			if _, browser := req.Header[h]; browser {
				writeError(w, http.StatusForbidden, "forbidden")
				return
			}
		}
		token, ok := sessionToken(req.Header)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if len(req.Header.Values("Upgrade")) > 0 {
			writeError(w, http.StatusBadRequest, "protocol upgrades are not supported")
			return
		}
		// Taken before the bucket is read, so a flood costs a map lookup a request; keyed by the whole token, so one
		// session cannot use up another's.
		leave, ok := g.limits.enter(sessions.HashToken(token), classOf(req.URL.Path))
		if !ok {
			w.Header().Set("Retry-After", "2")
			writeError(w, http.StatusTooManyRequests, "too many requests of this kind are open for this session")
			return
		}
		defer leave()
		ctx, cancel := g.deadline(w, req)
		defer cancel()
		c, status := g.resolve(ctx, token)
		if c == nil {
			msg := "unauthorized"
			if status != http.StatusUnauthorized {
				msg = "temporarily unavailable"
			}
			writeError(w, status, msg)
			return
		}
		next.ServeHTTP(w, req.WithContext(context.WithValue(ctx, callerKey{}, c)))
	})
}

func (g *gateway) resolve(ctx context.Context, token string) (*caller, int) {
	s, err := g.c.Authenticate(ctx, token)
	switch {
	case errors.Is(err, sessions.ErrToken):
		return nil, http.StatusUnauthorized
	case err != nil:
		logger.Error("authenticating a session failed", logs.ErrAttr(errors.New(redactToken(err.Error(), token))))
		return nil, http.StatusServiceUnavailable
	}
	return &caller{s: s}, http.StatusOK
}

func redactToken(msg, token string) string {
	id, _ := sessions.TokenID(token)
	for _, s := range []string{token, id} {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "<redacted>")
		}
	}
	return msg
}

func readBody(w http.ResponseWriter, req *http.Request, limit int64) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, limit))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, false
	case err != nil:
		writeError(w, http.StatusBadRequest, "could not read the request body")
		return nil, false
	}
	return body, true
}

func decode(w http.ResponseWriter, req *http.Request, v any) bool {
	body, ok := readBody(w, req, maxBodyBytes)
	if !ok {
		return false
	}
	if len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, v) != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}
