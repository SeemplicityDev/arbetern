package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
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
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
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
)

var betaRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,99}$`)

func upstreamTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = upstreamTimeout
	t.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return t
}

// edit returns the new value of a top-level field; old is nil when the request has none.
type edit func(old json.RawMessage) json.RawMessage

// Requests are checked against an allow-list: the model APIs keep growing ways to name another model, a price tier or a server to connect to.
type modelAPI struct {
	name        string
	prefix      string
	meteredPath string
	fields      map[string]bool
	headers     []string
	toolType    string
	edits       func(model, effort string, streaming bool) map[string]edit
	// hour asks the provider to keep a call's instructions and tools for an hour; nil for an API without such a life.
	hour func(model string, body []byte) (kept []byte, ok bool)
	// usage reads one event of a stream or a whole plain answer; end marks the event that closes a stream.
	usage func(data []byte) (u apiUsage, end bool)
}

var (
	messagesAPI = modelAPI{
		name: llm.APIMessages, prefix: sessions.PathModel, meteredPath: "/v1/messages",
		fields: map[string]bool{
			"model": true, "messages": true, "system": true, "max_tokens": true, "stream": true, "tools": true, "tool_choice": true,
			"thinking": true, "temperature": true, "top_p": true, "top_k": true, "stop_sequences": true, "metadata": true, "output_config": true,
		},
		headers:  []string{"Accept", "Content-Type", "User-Agent", "Anthropic-Version", "Anthropic-Beta"},
		toolType: "custom",
		edits: func(model, effort string, _ bool) map[string]edit {
			switch {
			case effort == "":
				return nil
			case llm.IsClaude(model):
				return map[string]edit{"output_config": withKey("effort", effort)}
			}
			// Another family's model takes this API through the provider's translation, which reads the effort from a thinking budget.
			thinking := jsonValue(map[string]any{"type": "enabled", "budget_tokens": thinkingBudget(effort)})
			return map[string]edit{"thinking": func(json.RawMessage) json.RawMessage { return thinking }}
		},
		// Only Claude models have a cache life of an hour.
		hour: func(model string, body []byte) ([]byte, bool) {
			if !llm.IsClaude(model) {
				return nil, false
			}
			return hourBody(body)
		},
		usage: messagesUsage,
	}
	chatAPI = modelAPI{
		name: llm.APIChat, prefix: sessions.PathChat, meteredPath: "/v1/chat/completions",
		fields: map[string]bool{
			"model": true, "messages": true, "max_tokens": true, "max_completion_tokens": true, "stream": true, "stream_options": true,
			"tools": true, "tool_choice": true, "parallel_tool_calls": true, "temperature": true, "top_p": true, "stop": true,
			"reasoning_effort": true, "response_format": true,
		},
		headers:  []string{"Accept", "Content-Type", "User-Agent"},
		toolType: "function",
		edits: func(_, effort string, streaming bool) map[string]edit {
			edits := map[string]edit{}
			if effort != "" {
				edits["reasoning_effort"] = func(json.RawMessage) json.RawMessage { return jsonValue(effort) }
			}
			// A stream reports what it cost only when asked to.
			if streaming {
				edits["stream_options"] = withKey("include_usage", true)
			}
			return edits
		},
		usage: chatUsage,
	}
	modelAPIs = []modelAPI{messagesAPI, chatAPI}

	modelResponseHeaders = map[string]bool{
		"Content-Type": true, "Content-Length": true, "Cache-Control": true, "Retry-After": true, "Request-Id": true, "Date": true,
	}
	// refusedBetas are the feature flags that reach beyond the conversation: other servers, other models, stored files, code that runs upstream.
	refusedBetas = []string{"mcp-", "server-side-fallback", "code-execution", "files-api", "web-fetch", "web-search", "computer-use", "skills", "advisor", "fast-mode"}
)

func thinkingBudget(effort string) int {
	switch effort {
	case "low":
		return 1024
	case "medium":
		return 2048
	}
	return 4096
}

func jsonValue(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func withKey(key string, value any) edit {
	return func(old json.RawMessage) json.RawMessage {
		obj := map[string]json.RawMessage{}
		if json.Unmarshal(old, &obj) != nil || obj == nil {
			obj = map[string]json.RawMessage{}
		}
		obj[key] = jsonValue(value)
		return jsonValue(obj)
	}
}

func allowedBetas(values []string) string {
	var keep []string
	for _, v := range values {
		for flag := range strings.SplitSeq(v, ",") {
			flag = strings.TrimSpace(flag)
			if flag == "" || !betaRe.MatchString(flag) || slices.ContainsFunc(refusedBetas, func(p string) bool { return strings.HasPrefix(strings.ToLower(flag), p) }) {
				continue
			}
			keep = append(keep, flag)
		}
	}
	return strings.Join(keep, ",")
}

func modelErrorBody(kind, msg string) map[string]any {
	return map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": msg}}
}

func modelError(w http.ResponseWriter, status int, kind, msg string) {
	httpx.WriteJSON(w, status, modelErrorBody(kind, msg))
}

func (g *gateway) newModelProxy(p llm.Provider, api modelAPI) *httputil.ReverseProxy {
	up := p.URL(api.name)
	if up == nil {
		return nil
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			query := ""
			if api.name == llm.APIMessages && pr.In.URL.Query().Get("beta") == "true" {
				query = "beta=true"
			}
			pr.Out.URL = &url.URL{Scheme: up.Scheme, Host: up.Host, Path: up.Path + strings.TrimPrefix(pr.In.URL.Path, api.prefix), RawQuery: query}
			pr.Out.Host = up.Host
			// Leaving Accept-Encoding out lets the transport negotiate compression itself and hand the answer tap a plain body.
			out := http.Header{}
			for _, name := range api.headers {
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
		Transport:     withoutHour{next: signed{p: p, next: upstreamTransport()}, g: g},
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
			if c == nil || sent.IsZero() || resp.Request.URL.Path != up.Path+api.meteredPath {
				return nil
			}
			status, billed := resp.StatusCode, resp.StatusCode == http.StatusOK
			resp.Body = &answerTap{
				ReadCloser: resp.Body, sse: strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream"),
				billed: billed, sent: sent, read: api.usage,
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
				logger.Warn("model request failed", logs.ErrAttr(err))
			}
			if c, sent := callerFrom(req), sentAt(req); c != nil && !sent.IsZero() && req.URL.Path == up.Path+api.meteredPath {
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

// modelAllowed holds a session to the model of its harness, through the API that model is served by.
func (g *gateway) modelAllowed(s *sessions.Session, api modelAPI, model string) bool {
	if slices.Contains(g.o.Models, model) {
		return true
	}
	return s.Harness != nil && s.Harness.Model != "" && model == s.Harness.Model && cmp.Or(s.Harness.API, llm.APIMessages) == api.name
}

func (g *gateway) handleModel(api modelAPI) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		c := callerFrom(req)
		if !c.s.Serving(time.Now()) {
			modelError(w, http.StatusForbidden, "permission_error", "this session is not running")
			return
		}
		if req.Method != http.MethodPost {
			req.Body, req.ContentLength = http.NoBody, 0
		}
		proxy := g.models[api.name]
		if proxy == nil {
			modelError(w, http.StatusServiceUnavailable, "api_error", "model access is not configured")
			return
		}
		if m := req.PathValue("model"); m != "" && !llm.ValidModelID(m) {
			modelError(w, http.StatusBadRequest, "invalid_request_error", "invalid model name")
			return
		}
		if req.Method == http.MethodPost {
			release, ok := g.admit(w, req, c, api)
			if !ok {
				return
			}
			defer release()
			if g.fromSubscription(w, req, c, api) {
				return
			}
			c.asked = nil
		}
		proxy.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), sentKey{}, time.Now())))
	}
}

// admit buffers the whole request so it is checked before a byte goes upstream; release returns its memory to the reservoir.
func (g *gateway) admit(w http.ResponseWriter, req *http.Request, c *caller, api modelAPI) (release func(), ok bool) {
	if !g.c.MayCallModel(c.s) {
		why := "this session's token budget is spent"
		if g.c.NoRoom(c.s) {
			why = "the instructions and tool definitions of this session leave no room for its work"
		}
		// Not a 429: the engine tries those again, and no later attempt would be served.
		modelError(w, http.StatusPaymentRequired, "billing_error", why)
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
	model, fields, refused, ok := requestModel(api, body)
	switch {
	case !ok:
		modelError(w, http.StatusBadRequest, "invalid_request_error", "the request must be a JSON object that names its model exactly once")
		return nil, false
	case refused != "":
		logger.Warn("model request refused: it carries what sessions may not use", logs.SessionAttr(c.s.ID), logs.ReasonAttr(refused))
		modelError(w, http.StatusBadRequest, "invalid_request_error", "this gateway does not forward "+refused)
		return nil, false
	case !g.modelAllowed(c.s, api, model):
		logger.Warn("model request refused: the model is outside the session's harness", logs.SessionAttr(c.s.ID))
		modelError(w, http.StatusForbidden, "permission_error", "this session may not use that model")
		return nil, false
	}
	c.model, c.asked, c.fixed = model, body, fixedShare(body, fields)
	body = adapt(g.o.Provider, body, fields, api.edits(model, c.effort(), streams(body, fields)))
	// Only a call the model answers writes to the cache.
	if api.hour != nil && c.hourCache() && req.URL.Path == api.prefix+api.meteredPath && !g.noHour.has(model) {
		if kept, ok := api.hour(model, body); ok {
			c.plain, body = body, kept
		}
	}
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
func requestModel(api modelAPI, body []byte) (model string, fields []bodyField, refused string, ok bool) {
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
		case !api.fields[name]:
			if refused == "" {
				refused = "the field " + strconv.Quote(text.OneLine(name, maxEventField))
			}
		case name == "tools" && refused == "":
			refused = refusedTool(v, api.toolType)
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

func fixedShare(body []byte, fields []bodyField) float64 {
	n := 0
	for _, f := range fields {
		switch f.name {
		case "system", "tools":
			n += f.end - f.start
		case "messages":
			n += leadingInstructions(body[f.start:f.end])
		}
	}
	return float64(n) / float64(len(body))
}

// leadingInstructions is the size of the messages a conversation opens with where the API has no field of its own for the instructions.
func leadingInstructions(messages []byte) (n int) {
	dec := json.NewDecoder(bytes.NewReader(messages))
	if t, err := dec.Token(); err != nil || t != json.Delim('[') {
		return 0
	}
	for dec.More() {
		var m struct {
			Role string `json:"role"`
		}
		from := dec.InputOffset()
		if dec.Decode(&m) != nil || (m.Role != "system" && m.Role != "developer") {
			break
		}
		n += int(dec.InputOffset() - from)
	}
	return n
}

func streams(body []byte, fields []bodyField) bool {
	for _, f := range fields {
		if f.name == "stream" {
			return string(bytes.TrimSpace(body[f.start:f.end])) == "true"
		}
	}
	return false
}

// adapt swaps only the values the gateway or the provider changes and adds the fields the gateway sets, so the rest of the body goes upstream exactly as the pod sent it.
// Splicing from the last field back keeps the offsets of the earlier ones valid.
func adapt(p llm.Provider, body []byte, fields []bodyField, edits map[string]edit) []byte {
	out := body
	set := map[string]bool{}
	for _, f := range slices.Backward(fields) {
		value, changed := json.RawMessage(body[f.start:f.end]), false
		if e := edits[f.name]; e != nil {
			value, changed, set[f.name] = e(value), true, true
		}
		if v, ok := p.Field(f.name, value); ok {
			value, changed = v, true
		}
		if changed {
			out = slices.Concat(out[:f.start], value, out[f.end:])
		}
	}
	var added []byte
	for _, name := range slices.Sorted(maps.Keys(edits)) {
		if set[name] {
			continue
		}
		value := edits[name](nil)
		if v, ok := p.Field(name, value); ok {
			value = v
		}
		added = append(append(append(added, ','), jsonValue(name)...), ':')
		added = append(added, value...)
	}
	if end := bytes.LastIndexByte(out, '}'); len(added) > 0 && end >= 0 {
		out = slices.Concat(out[:end], added, out[end:])
	}
	return out
}

// refusedTool names the first tool that is not a plain client-side tool: one the API would run itself, or one that picks its own model.
func refusedTool(raw json.RawMessage, allowed string) string {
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
			if strings.EqualFold(key, "type") && (json.Unmarshal(v, &kind) != nil || kind != allowed) {
				return "tools of type " + strconv.Quote(text.OneLine(kind, maxEventField))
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
	// CacheCreation says how many of the tokens written to the cache the provider keeps for an hour.
	CacheCreation cacheSplit `json:"cache_creation"`
}

type cacheSplit struct{ Hour int }

// A split in a form that is not the API's counts none for an hour: it must not cost an answer the rest of its usage.
func (s *cacheSplit) UnmarshalJSON(raw []byte) error {
	var split struct {
		Hour float64 `json:"ephemeral_1h_input_tokens"`
	}
	if json.Unmarshal(raw, &split) == nil && split.Hour > 0 && split.Hour < math.MaxInt32 {
		s.Hour = int(split.Hour)
	}
	return nil
}

func (u *apiUsage) merge(o apiUsage) {
	u.InputTokens = max(u.InputTokens, o.InputTokens)
	u.CacheCreationInputTokens = max(u.CacheCreationInputTokens, o.CacheCreationInputTokens)
	u.CacheCreation.Hour = max(u.CacheCreation.Hour, o.CacheCreation.Hour)
	u.CacheReadInputTokens = max(u.CacheReadInputTokens, o.CacheReadInputTokens)
	u.OutputTokens = max(u.OutputTokens, o.OutputTokens)
}

func (u apiUsage) total() int {
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens + u.OutputTokens
}

func messagesUsage(data []byte) (apiUsage, bool) {
	var ev struct {
		Type    string `json:"type"`
		Message struct {
			Usage apiUsage `json:"usage"`
		} `json:"message"`
		Usage apiUsage `json:"usage"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return apiUsage{}, false
	}
	if ev.Type == "message_start" {
		return ev.Message.Usage, false
	}
	return ev.Usage, ev.Type == "message_stop"
}

func chatUsage(data []byte) (apiUsage, bool) {
	if string(data) == "[DONE]" {
		return apiUsage{}, true
	}
	var ev struct {
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			Details          struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return apiUsage{}, false
	}
	cached := min(ev.Usage.Details.CachedTokens, ev.Usage.PromptTokens)
	return apiUsage{InputTokens: ev.Usage.PromptTokens - cached, CacheReadInputTokens: cached, OutputTokens: ev.Usage.CompletionTokens}, false
}

type answerTap struct {
	io.ReadCloser
	sse     bool
	billed  bool
	sent    time.Time
	read    func(data []byte) (apiUsage, bool)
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
	u, end := t.read(data)
	t.usage.merge(u)
	t.stopped = t.stopped || end
}

func (t *answerTap) finish() {
	t.once.Do(func() {
		took := time.Since(t.sent)
		if !t.sse && t.billed {
			t.usage, _ = t.read(t.buf)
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
	hour := min(u.CacheCreation.Hour, u.CacheCreationInputTokens)
	cost, priced := billing.Cost(g.o.Provider.PriceName(model), billing.Tokens{
		Input: u.InputTokens, CacheRead: u.CacheReadInputTokens, CacheWrite: u.CacheCreationInputTokens, CacheWriteHour: hour, Output: u.OutputTokens,
	})
	spent := sessions.Usage{
		Requests: 1, Input: int64(u.InputTokens), Output: int64(u.OutputTokens),
		CacheRead: int64(u.CacheReadInputTokens), CacheWrite: int64(u.CacheCreationInputTokens), CacheWriteHour: int64(hour),
		ModelMS: took.Milliseconds(), CostUSD: cost,
	}
	if !priced {
		spent.Unpriced = 1
	}
	err := g.c.AddUsage(ctx, s.ID, spent, c.fixedTokens(int64(u.total()-u.OutputTokens)))
	if err != nil {
		logger.Error("usage not recorded", logs.SessionAttr(s.ID), logs.ErrAttr(err))
	}
	if g.o.Usage == nil {
		return
	}
	e := billing.Event{
		At:                 time.Now().UTC(),
		Label:              firstRef(s.Ref, sessions.RefLabel),
		Source:             s.Source,
		WorkflowID:         firstRef(s.Ref, sessions.RefWorkflow, sessions.RefProject),
		WorkflowName:       firstRef(s.Ref, sessions.RefWorkflowName, sessions.RefProjectName),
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
