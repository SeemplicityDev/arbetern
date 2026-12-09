package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/billing"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/metrics"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxModelRequest   = 32 << 20
	maxBufferedBodies = 256 << 20
	bodyReadTimeout   = 2 * time.Minute
	maxSSELine        = 1 << 20
	maxUsageBody      = 8 << 20
	upstreamTimeout   = 10 * time.Minute
	usageWriteTimeout = 15 * time.Second
	messagesPath      = "/v1/messages"
)

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,99}$`)

func upstreamTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = upstreamTimeout
	t.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return t
}

// Requests are checked against an allow-list: the model API keeps growing ways to name another model, a price tier or a server to connect to.
var (
	modelBodyFields = map[string]bool{
		"model": true, "messages": true, "system": true, "max_tokens": true, "stream": true, "tools": true, "tool_choice": true,
		"thinking": true, "temperature": true, "top_p": true, "top_k": true, "stop_sequences": true, "metadata": true, "output_config": true,
	}
	modelRequestHeaders  = []string{"Accept", "Content-Type", "User-Agent", "Anthropic-Version", "Anthropic-Beta"}
	modelResponseHeaders = map[string]bool{
		"Content-Type": true, "Content-Length": true, "Cache-Control": true, "Retry-After": true, "Request-Id": true, "Date": true,
	}
	// refusedBetas are the feature flags that reach beyond the conversation: other servers, other models, stored files, code that runs upstream.
	refusedBetas = []string{"mcp-", "server-side-fallback", "code-execution", "files-api", "web-fetch", "web-search", "computer-use", "skills", "advisor", "fast-mode"}
)

func allowedBetas(values []string) string {
	var keep []string
	for _, v := range values {
		for flag := range strings.SplitSeq(v, ",") {
			flag = strings.TrimSpace(flag)
			if flag == "" || !modelRe.MatchString(flag) || slices.ContainsFunc(refusedBetas, func(p string) bool { return strings.HasPrefix(strings.ToLower(flag), p) }) {
				continue
			}
			keep = append(keep, flag)
		}
	}
	return strings.Join(keep, ",")
}

func modelError(w http.ResponseWriter, status int, kind, msg string) {
	httpx.WriteJSON(w, status, map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": msg}})
}

func (g *gateway) newModelProxy(p llm.Provider) *httputil.ReverseProxy {
	up := p.URL()
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			query := ""
			if pr.In.URL.Query().Get("beta") == "true" {
				query = "beta=true"
			}
			pr.Out.URL = &url.URL{Scheme: up.Scheme, Host: up.Host, Path: up.Path + strings.TrimPrefix(pr.In.URL.Path, sessions.PathModel), RawQuery: query}
			pr.Out.Host = up.Host
			// Leaving Accept-Encoding out lets the transport negotiate compression itself and hand the answer tap a plain body.
			out := http.Header{}
			for _, name := range modelRequestHeaders {
				if vals := pr.In.Header.Values(name); len(vals) > 0 && name != "Anthropic-Beta" {
					out[name] = slices.Clone(vals)
				}
			}
			if betas := allowedBetas(pr.In.Header.Values("Anthropic-Beta")); betas != "" && p.AcceptsBetas() {
				out.Set("Anthropic-Beta", betas)
			}
			if pr.In.Method == http.MethodPost {
				// The body was checked as plain JSON, so upstream must read it the same way.
				out.Set("Content-Type", "application/json")
			}
			pr.Out.Header = out
		},
		FlushInterval: -1,
		Transport:     signed{p: p, next: upstreamTransport()},
		ModifyResponse: func(resp *http.Response) error {
			for name := range resp.Header {
				if !modelResponseHeaders[name] {
					delete(resp.Header, name)
				}
			}
			if resp.StatusCode == http.StatusSwitchingProtocols {
				return errors.New("the model API tried to switch protocols")
			}
			c, sent := callerFrom(resp.Request), sentAt(resp.Request)
			if c == nil || sent.IsZero() || resp.Request.URL.Path != up.Path+messagesPath {
				return nil
			}
			status, billed := resp.StatusCode, resp.StatusCode == http.StatusOK
			resp.Body = &answerTap{
				ReadCloser: resp.Body, sse: strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream"),
				billed: billed, sent: sent,
				done: func(u apiUsage, took time.Duration, cut bool) {
					g.recordCall(c.model, status, took, cut)
					if billed && u != (apiUsage{}) {
						g.recordUsage(c, u, took)
					}
				},
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				log.Printf("[gateway] model proxy: %v", err)
			}
			if c, sent := callerFrom(req), sentAt(req); c != nil && !sent.IsZero() && req.URL.Path == up.Path+messagesPath {
				g.recordCall(c.model, 0, time.Since(sent), true)
			}
			modelError(w, http.StatusBadGateway, "api_error", "the model API could not be reached")
		},
	}
}

// signed adds the provider's credentials once a request has passed the gateway's checks; a failed sign-in fails the call.
type signed struct {
	p    llm.Provider
	next http.RoundTripper
}

func (s signed) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	if err := s.p.Authorize(req.Context(), out.Header); err != nil {
		return nil, fmt.Errorf("signing in to %s: %w", s.p.Name(), err)
	}
	return s.next.RoundTrip(out)
}

type sentKey struct{}

func sentAt(req *http.Request) time.Time {
	t, _ := req.Context().Value(sentKey{}).(time.Time)
	return t
}

func (g *gateway) recordCall(model string, status int, took time.Duration, cut bool) {
	if g.o.Calls == nil {
		return
	}
	g.o.Calls(metrics.Call{
		Model: model, Backend: g.o.Provider.Name(), LatencyMS: took.Milliseconds(), Attempts: 1, RateLimited: status == http.StatusTooManyRequests,
		// An answer cut short failed whoever cut it: a stalled upstream looks the same as a pod that gave up on it.
		Failed: cut || status == 0 || status >= 500,
	})
}

func (g *gateway) modelAllowed(s *sessions.Session, model string) bool {
	return (s.Harness != nil && s.Harness.Model != "" && model == s.Harness.Model) || slices.Contains(g.o.Models, model)
}

func (g *gateway) handleModel(w http.ResponseWriter, req *http.Request) {
	c := callerFrom(req)
	if !c.s.Serving(time.Now()) {
		modelError(w, http.StatusForbidden, "permission_error", "this session is not running")
		return
	}
	if req.Method != http.MethodPost {
		req.Body, req.ContentLength = http.NoBody, 0
	}
	if g.models == nil {
		modelError(w, http.StatusServiceUnavailable, "api_error", "model access is not configured")
		return
	}
	if m := req.PathValue("model"); m != "" && !modelRe.MatchString(m) {
		modelError(w, http.StatusBadRequest, "invalid_request_error", "invalid model name")
		return
	}
	if req.Method == http.MethodPost {
		release, ok := g.admit(w, req, c)
		if !ok {
			return
		}
		defer release()
	}
	g.models.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), sentKey{}, time.Now())))
}

// admit buffers the whole request so it is checked before a byte goes upstream; release returns its memory to the reservoir.
func (g *gateway) admit(w http.ResponseWriter, req *http.Request, c *caller) (release func(), ok bool) {
	if g.o.MaxSessionTokens > 0 && c.s.Usage.Total() >= g.o.MaxSessionTokens {
		modelError(w, http.StatusTooManyRequests, "rate_limit_error", "this session's token budget is spent; start a new session to continue")
		return nil, false
	}
	size := req.ContentLength
	if size < 0 || size > maxModelRequest {
		size = maxModelRequest
	}
	give, ok := g.bodies.take(size)
	if !ok {
		w.Header().Set("Retry-After", "5")
		modelError(w, http.StatusServiceUnavailable, "overloaded_error", "the gateway is busy; try again shortly")
		return nil, false
	}
	admitted := false
	defer func() {
		if !admitted {
			give()
		}
	}()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyReadTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxModelRequest))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		modelError(w, http.StatusRequestEntityTooLarge, "request_too_large", "the request is too large")
		return nil, false
	case err != nil:
		modelError(w, http.StatusBadRequest, "invalid_request_error", "could not read the request body")
		return nil, false
	}
	model, fields, refused, ok := requestModel(body)
	switch {
	case !ok:
		modelError(w, http.StatusBadRequest, "invalid_request_error", "the request must be a JSON object that names its model exactly once")
		return nil, false
	case refused != "":
		log.Printf("[gateway] %s sent a model request with %s, which sessions may not use", c.s.ID, refused)
		modelError(w, http.StatusBadRequest, "invalid_request_error", "this gateway does not forward "+refused)
		return nil, false
	case !g.modelAllowed(c.s, model):
		log.Printf("[gateway] %s asked for a model outside its harness", c.s.ID)
		modelError(w, http.StatusForbidden, "permission_error", "this session may not use that model")
		return nil, false
	}
	c.model = model
	body = adapt(g.o.Provider, body, fields)
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.TransferEncoding = nil
	admitted = true
	return give, true
}

// bodyField is a top-level field of a request and where its value sits in the body.
type bodyField struct {
	name       string
	start, end int
}

// The top-level names are walked by hand: a struct decoder would accept a second "model", or one in another case, that upstream reads differently.
func requestModel(body []byte) (model string, fields []bodyField, refused string, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", nil, "", false
	}
	seen := 0
	for dec.More() {
		t, err := dec.Token()
		name, isName := t.(string)
		if err != nil || !isName {
			return "", nil, "", false
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return "", nil, "", false
		}
		end := int(dec.InputOffset())
		switch {
		case strings.EqualFold(name, "model"):
			if seen++; json.Unmarshal(v, &model) != nil {
				return "", nil, "", false
			}
			name = "model"
		case !modelBodyFields[name]:
			if refused == "" {
				refused = "the field " + strconv.Quote(clean(name, maxEventField))
			}
		case name == "tools" && refused == "":
			refused = refusedTool(v)
		}
		fields = append(fields, bodyField{name: name, start: end - len(v), end: end})
	}
	if _, err := dec.Token(); err != nil {
		return "", nil, "", false
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", nil, "", false
	}
	return model, fields, refused, seen == 1 && model != ""
}

// adapt swaps only the values the provider changes, so the rest of the body goes upstream exactly as the pod sent it.
// Splicing from the last field back keeps the offsets of the earlier ones valid.
func adapt(p llm.Provider, body []byte, fields []bodyField) []byte {
	out := body
	for _, f := range slices.Backward(fields) {
		value, ok := p.Field(f.name, body[f.start:f.end])
		if !ok {
			continue
		}
		spliced := make([]byte, 0, len(out)-(f.end-f.start)+len(value))
		spliced = append(spliced, out[:f.start]...)
		spliced = append(spliced, value...)
		out = append(spliced, out[f.end:]...)
	}
	return out
}

// refusedTool names the first tool that is not a plain client-side tool: one the API would run itself, or one that picks its own model.
func refusedTool(raw json.RawMessage) string {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return "tools in a form that is not a list of objects"
	}
	for _, tool := range tools {
		for key := range tool {
			if strings.EqualFold(key, "model") {
				return "a tool that names its own model"
			}
		}
		var kind string
		for key, v := range tool {
			if strings.EqualFold(key, "type") && (json.Unmarshal(v, &kind) != nil || kind != "custom") {
				return "tools of type " + strconv.Quote(clean(kind, maxEventField))
			}
		}
	}
	return ""
}

type apiUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

func (u *apiUsage) merge(o apiUsage) {
	u.InputTokens = max(u.InputTokens, o.InputTokens)
	u.CacheCreationInputTokens = max(u.CacheCreationInputTokens, o.CacheCreationInputTokens)
	u.CacheReadInputTokens = max(u.CacheReadInputTokens, o.CacheReadInputTokens)
	u.OutputTokens = max(u.OutputTokens, o.OutputTokens)
}

func (u apiUsage) total() int {
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens + u.OutputTokens
}

type answerTap struct {
	io.ReadCloser
	sse     bool
	billed  bool
	sent    time.Time
	buf     []byte
	usage   apiUsage
	stopped bool
	eof     bool
	once    sync.Once
	done    func(u apiUsage, took time.Duration, cut bool)
}

// Read reports the usage before it hands on the end of the answer, so the session's total is stored by the time the pod can ask again.
func (t *answerTap) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.feed(p[:n])
	if err != nil {
		t.eof = err == io.EOF
		t.finish()
	}
	return n, err
}

func (t *answerTap) Close() error {
	t.finish()
	return t.ReadCloser.Close()
}

func (t *answerTap) feed(p []byte) {
	if !t.sse {
		if t.billed && len(t.buf)+len(p) <= maxUsageBody {
			t.buf = append(t.buf, p...)
		}
		return
	}
	t.buf = append(t.buf, p...)
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			if len(t.buf) > maxSSELine {
				t.buf = t.buf[:0]
			}
			return
		}
		line := bytes.TrimSpace(t.buf[:i])
		t.buf = t.buf[i+1:]
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			t.event(bytes.TrimSpace(data))
		}
	}
}

func (t *answerTap) event(data []byte) {
	var ev struct {
		Type    string `json:"type"`
		Message struct {
			Usage apiUsage `json:"usage"`
		} `json:"message"`
		Usage apiUsage `json:"usage"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	switch ev.Type {
	case "message_start":
		t.usage.merge(ev.Message.Usage)
	case "message_delta":
		t.usage.merge(ev.Usage)
	case "message_stop":
		t.stopped = true
	}
}

func (t *answerTap) finish() {
	t.once.Do(func() {
		took := time.Since(t.sent)
		if !t.sse && t.billed {
			var msg struct {
				Usage apiUsage `json:"usage"`
			}
			if json.Unmarshal(t.buf, &msg) == nil {
				t.usage = msg.Usage
			}
		}
		t.buf = nil
		cut := !t.eof
		if t.sse {
			cut = !t.stopped
		}
		t.done(t.usage, took, cut)
	})
}

func firstRef(ref map[string]string, names ...string) string {
	for _, n := range names {
		if v := ref[n]; v != "" {
			return v
		}
	}
	return ""
}

// recordUsage books the call under the model the session asked for, whatever name the provider served it under.
func (g *gateway) recordUsage(c *caller, u apiUsage, took time.Duration) {
	s, model := c.s, c.model
	ctx, cancel := context.WithTimeout(context.Background(), usageWriteTimeout)
	defer cancel()
	cost, priced := billing.Cost(model, u.InputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens, u.OutputTokens)
	spent := sessions.Usage{
		Requests: 1, Input: int64(u.InputTokens), Output: int64(u.OutputTokens),
		CacheRead: int64(u.CacheReadInputTokens), CacheWrite: int64(u.CacheCreationInputTokens), ModelMS: took.Milliseconds(),
		CostUSD: cost,
	}
	if !priced {
		spent.Unpriced = 1
	}
	err := g.c.AddUsage(ctx, s.ID, spent)
	if err != nil {
		log.Printf("[gateway] usage of %s: %v", s.ID, err)
	}
	if g.o.Usage == nil {
		return
	}
	e := billing.Event{
		At:                 time.Now().UTC(),
		Label:              firstRef(s.Ref, "label"),
		Source:             s.Source,
		WorkflowID:         firstRef(s.Ref, "workflow", "project"),
		WorkflowName:       firstRef(s.Ref, "workflow_name", "project_name"),
		Model:              model,
		Requests:           1,
		PromptTokens:       u.InputTokens,
		CacheWriteTokens:   u.CacheCreationInputTokens,
		CachedPromptTokens: u.CacheReadInputTokens,
		CompletionTokens:   u.OutputTokens,
		TotalTokens:        u.total(),
		CostUSD:            cost,
		Unpriced:           !priced,
	}
	if e.Label == "" {
		e.Label = string(s.Kind)
	}
	if speaker := s.Speaker(); speaker.Kind == access.Person {
		e.UserID = speaker.ID
	}
	g.o.Usage(e)
}
