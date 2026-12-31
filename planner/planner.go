// Package planner is the client of the local model that routes requests, prepares their prompts and skills, and keeps per-person profiles.
package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/text"
)

// The ways a planner call fails; callers carry on without the planner on any of them.
var (
	ErrDisabled = errors.New("planner: disabled")
	ErrBusy     = errors.New("planner: no free slot")
	ErrSlow     = errors.New("planner: deadline passed")
	ErrDown     = errors.New("planner: unreachable")
	ErrInvalid  = errors.New("planner: invalid input or output")
)

const (
	defaultSlots          = 2
	defaultRouteTimeout   = 15 * time.Second
	defaultPlanTimeout    = 30 * time.Second
	defaultProfileTimeout = 120 * time.Second
	warmTimeout           = 60 * time.Second
	dialTimeout           = 3 * time.Second
	breakerThreshold      = 3
	breakerCooldown       = 15 * time.Second
	responseMax           = 1 << 20
	errorDetailMax        = 200
	quietPoll             = time.Second
	slotsTimeout          = 2 * time.Second
)

// Config locates the planner and bounds its calls; ProfileTimeout bounds one attempt, not the wait for a quiet planner.
type Config struct {
	URL            string
	Model          string
	Slots          int
	RouteTimeout   time.Duration
	PlanTimeout    time.Duration
	ProfileTimeout time.Duration
	Rules          []Rule
	Observe        Observer
}

// Stats is what one call read and wrote, how long it took including every wait, and how often a background call gave way.
type Stats struct {
	PromptTokens int
	CachedTokens int
	OutputTokens int
	Took         time.Duration
	Yields       int
}

// Block is one named piece of data a call hands the model.
type Block struct {
	Name string
	Text string
}

// Trace is one call: the instructions and named data the model was given, in order, its answer as written, and whether it was sent at all.
type Trace struct {
	Stats
	Task         string
	Model        string
	Instructions string
	Input        []Block
	Answer       string
	Sent         bool
}

// Observer is told about every call once it is over; err is the call's error.
type Observer func(t Trace, err error)

// Client calls the planner with a cap on calls in flight and a breaker for a server that is away; background calls give way to routes and plans.
type Client struct {
	cfg      Config
	http     *http.Client
	slots    chan struct{}
	solo     chan struct{}
	cooldown time.Duration
	poll     time.Duration

	routeSystem  string
	routeGrammar string

	mu        sync.Mutex
	plans     []planCatalog // the ones lately planned with, the newest first
	failures  int
	openUntil time.Time
	active    int
	idle      chan struct{}
	preempt   context.CancelCauseFunc
	blind     bool
}

var errYield = errors.New("planner: gave way to a route or a plan")

// New returns a client for cfg, with defaults for every unset bound.
func New(cfg Config) *Client {
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.Slots <= 0 {
		cfg.Slots = defaultSlots
	}
	if cfg.RouteTimeout <= 0 {
		cfg.RouteTimeout = defaultRouteTimeout
	}
	if cfg.PlanTimeout <= 0 {
		cfg.PlanTimeout = defaultPlanTimeout
	}
	if cfg.ProfileTimeout <= 0 {
		cfg.ProfileTimeout = defaultProfileTimeout
	}
	// A dial that hangs must count as down, not as slow, or the breaker never opens for an address that is gone.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	transport.MaxIdleConnsPerHost = cfg.Slots + 1
	idle := make(chan struct{})
	close(idle)
	return &Client{
		cfg:      cfg,
		http:     &http.Client{Transport: transport},
		slots:    make(chan struct{}, cfg.Slots),
		solo:     make(chan struct{}, 1),
		cooldown: breakerCooldown,
		poll:     quietPoll,
		idle:     idle,

		routeSystem:  routeInstructions(cfg.Rules),
		routeGrammar: routeGrammar(cfg.Rules),
	}
}

// Enabled reports whether a planner is configured.
func (c *Client) Enabled() bool { return c != nil && c.cfg.URL != "" }

type call struct {
	kind         string
	timeout      time.Duration
	background   bool
	system       string
	input        []Block
	grammar      string
	maxTokens    int
	alternatives int
}

type exchanged struct {
	Stats
	answer string
	tokens []writtenToken
	sent   bool
}

type tokenChance struct {
	Token   string  `json:"token"`
	Logprob float64 `json:"logprob"`
}

type writtenToken struct {
	tokenChance
	Top []tokenChance `json:"top_logprobs"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string         `json:"model,omitempty"`
	Messages       []chatMessage  `json:"messages"`
	Temperature    float64        `json:"temperature"`
	MaxTokens      int            `json:"max_tokens"`
	TemplateKwargs templateKwargs `json:"chat_template_kwargs"`
	Grammar        string         `json:"grammar"`
	Logprobs       bool           `json:"logprobs,omitempty"`
	TopLogprobs    int            `json:"top_logprobs,omitempty"`
}

type templateKwargs struct {
	EnableThinking bool `json:"enable_thinking"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
		Logprobs struct {
			Content []writtenToken `json:"content"`
		} `json:"logprobs"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		Details          struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Timings struct {
		PromptN    int `json:"prompt_n"`
		CacheN     int `json:"cache_n"`
		PredictedN int `json:"predicted_n"`
	} `json:"timings"`
}

func (r *chatResponse) stats() Stats {
	st := Stats{
		PromptTokens: r.Usage.PromptTokens,
		CachedTokens: max(r.Usage.Details.CachedTokens, r.Timings.CacheN),
		OutputTokens: max(r.Usage.CompletionTokens, r.Timings.PredictedN),
	}
	if st.PromptTokens == 0 {
		st.PromptTokens = r.Timings.PromptN + r.Timings.CacheN
	}
	return st
}

func (r *chatResponse) tokens() []writtenToken {
	if len(r.Choices) == 0 {
		return nil
	}
	return r.Choices[0].Logprobs.Content
}

func (r *chatResponse) raw() string {
	if len(r.Choices) == 0 {
		return ""
	}
	return strings.TrimSpace(r.Choices[0].Message.Content)
}

func (r *chatResponse) content() (string, error) {
	if len(r.Choices) == 0 {
		return "", fmt.Errorf("%w: no choices", ErrInvalid)
	}
	msg := r.Choices[0].Message
	if strings.TrimSpace(msg.ReasoningContent) != "" || strings.Contains(msg.Content, "<think>") {
		return "", fmt.Errorf("%w: the answer carries reasoning", ErrInvalid)
	}
	content := strings.TrimSpace(msg.Content)
	if content == "" {
		return "", fmt.Errorf("%w: empty answer", ErrInvalid)
	}
	return content, nil
}

func (c *Client) run(ctx context.Context, k call, out any) (Trace, error) {
	t, _, err := c.runTokens(ctx, k, out)
	return t, err
}

func (c *Client) runTokens(ctx context.Context, k call, out any) (Trace, []writtenToken, error) {
	started := time.Now()
	var r exchanged
	err := fmt.Errorf("%w: breaker open", ErrDown)
	if c.allow() {
		if k.background {
			r, err = c.background(ctx, k, out)
		} else {
			leave := c.enter()
			r, err = c.timed(ctx, k, out)
			leave()
		}
		r.Took = time.Since(started)
		logCall(k.kind, r.Stats, err)
	}
	t := Trace{Stats: r.Stats, Task: k.kind, Model: c.cfg.Model, Instructions: k.system, Input: k.input, Answer: r.answer, Sent: r.sent}
	if c.cfg.Observe != nil {
		c.cfg.Observe(t, err)
	}
	return t, r.tokens, err
}

func (c *Client) timed(ctx context.Context, k call, out any) (exchanged, error) {
	ctx, cancel := context.WithTimeout(ctx, k.timeout)
	defer cancel()
	return c.exchange(ctx, k, out)
}

// enter counts a route or plan as waiting or running until the returned func is called, and cuts short a background call in flight.
func (c *Client) enter() func() {
	c.mu.Lock()
	c.active++
	if c.active == 1 {
		c.idle = make(chan struct{})
	}
	if c.preempt != nil {
		c.preempt(errYield)
	}
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.active--
		if c.active == 0 {
			close(c.idle)
		}
		c.mu.Unlock()
	}
}

// background runs one call at a time and only while the planner is quiet; a call cut short by a route or plan starts again once it is quiet.
func (c *Client) background(ctx context.Context, k call, out any) (exchanged, error) {
	select {
	case c.solo <- struct{}{}:
	case <-ctx.Done():
		return exchanged{}, waitError(ctx)
	}
	defer func() { <-c.solo }()
	yields, sent := 0, false
	for {
		if err := c.awaitQuiet(ctx); err != nil {
			return exchanged{Stats: Stats{Yields: yields}, sent: sent}, err
		}
		r, yielded, err := c.attempt(ctx, k, out)
		sent = sent || r.sent
		if !yielded {
			r.Yields, r.sent = yields, sent
			if err != nil && ctx.Err() != nil {
				err = waitError(ctx)
			}
			return r, err
		}
		yields++
		// Two replicas that give way to each other would otherwise restart in step.
		select {
		case <-time.After(time.Duration(rand.Int64N(int64(c.poll)))):
		case <-ctx.Done():
			return exchanged{Stats: Stats{Yields: yields}, sent: sent}, waitError(ctx)
		}
	}
}

func (c *Client) attempt(ctx context.Context, k call, out any) (exchanged, bool, error) {
	ctx, yield := context.WithCancelCause(ctx)
	defer yield(nil)
	c.mu.Lock()
	if c.active > 0 {
		c.mu.Unlock()
		return exchanged{}, true, nil
	}
	c.preempt = yield
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.preempt = nil
		c.mu.Unlock()
	}()
	done := make(chan struct{})
	defer close(done)
	safego.Go("planner: watch for other calls", func() { c.watch(ctx, done, yield) })
	r, err := c.timed(ctx, k, out)
	return r, err != nil && errors.Is(context.Cause(ctx), errYield), err
}

// watch gives way when the server reports a second slot at work: a call from another replica, which enter cannot see.
func (c *Client) watch(ctx context.Context, done <-chan struct{}, yield context.CancelCauseFunc) {
	t := time.NewTicker(c.poll)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			if c.processing(ctx) > 1 {
				yield(errYield)
				return
			}
		}
	}
}

// awaitQuiet returns once no route or plan of this client is waiting or running and the server reports no slot at work.
func (c *Client) awaitQuiet(ctx context.Context) error {
	for {
		c.mu.Lock()
		idle := c.idle
		c.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			return waitError(ctx)
		}
		if c.processing(ctx) == 0 {
			return nil
		}
		select {
		case <-time.After(c.poll):
		case <-ctx.Done():
			return waitError(ctx)
		}
	}
}

// processing counts the server's slots at work; -1 means no answer in time, which a busy server gives, and 0 covers a server that cannot tell.
func (c *Client) processing(ctx context.Context) int {
	c.mu.Lock()
	blind := c.blind
	c.mu.Unlock()
	if blind {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, slotsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.URL+"/slots", nil)
	if err != nil {
		return 0
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return -1
		}
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	var slots []struct {
		Processing bool `json:"is_processing"`
	}
	if resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, responseMax)).Decode(&slots) == nil {
		n := 0
		for _, s := range slots {
			if s.Processing {
				n++
			}
		}
		return n
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented {
		c.mu.Lock()
		c.blind = true
		c.mu.Unlock()
		logger.Warn("the planner does not report its slots, so background calls give way only to this replica's own calls", logs.HTTPStatusAttr(resp.StatusCode))
	}
	return 0
}

func waitError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: routes and plans kept the planner busy", ErrBusy)
	}
	return ctx.Err()
}

func (c *Client) exchange(ctx context.Context, k call, out any) (exchanged, error) {
	// A background call takes no slot: it runs only while none is taken and is cut short by the next call that takes one.
	if !k.background {
		if err := c.acquire(ctx); err != nil {
			return exchanged{}, err
		}
		defer func() { <-c.slots }()
	}
	r := exchanged{sent: true}
	resp, err := c.post(ctx, k)
	c.record(err)
	if err != nil {
		return r, err
	}
	r.Stats, r.answer, r.tokens = resp.stats(), resp.raw(), resp.tokens()
	content, err := resp.content()
	if err != nil {
		return r, err
	}
	return r, decodeStrict(content, out)
}

func (c *Client) acquire(ctx context.Context) error {
	select {
	case c.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctxError(ctx)
	}
}

func (c *Client) post(ctx context.Context, k call) (*chatResponse, error) {
	body, err := json.Marshal(chatRequest{
		Model: c.cfg.Model,
		Messages: []chatMessage{
			{Role: "system", Content: k.system},
			{Role: "user", Content: render(k.input)},
		},
		MaxTokens:   k.maxTokens,
		Grammar:     k.grammar,
		Logprobs:    k.alternatives > 0,
		TopLogprobs: k.alternatives,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode request: %v", ErrInvalid, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, responseMax))
	if err != nil {
		return nil, transportError(ctx, err)
	}
	if resp.StatusCode >= http.StatusInternalServerError {
		return nil, fmt.Errorf("%w: status %d", ErrDown, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d: %s", ErrInvalid, resp.StatusCode, errorDetail(raw))
	}
	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("%w: decode response: %v", ErrInvalid, err)
	}
	return &parsed, nil
}

func errorDetail(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return ""
	}
	return text.Truncate(e.Error.Message, errorDetailMax)
}

func ctxError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrSlow
	}
	return ctx.Err()
}

func transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctxError(ctx)
	}
	return fmt.Errorf("%w: %v", ErrDown, err)
}

func decodeStrict(content string, out any) error {
	dec := json.NewDecoder(strings.NewReader(content))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: answer is not the expected JSON: %v", ErrInvalid, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%w: text after the JSON answer", ErrInvalid)
	}
	return nil
}

func (c *Client) allow() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !time.Now().Before(c.openUntil)
}

func (c *Client) record(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case errors.Is(err, ErrDown):
		c.failures++
		if c.failures < breakerThreshold {
			return
		}
		// One failure after the cooldown opens the breaker again.
		c.failures = breakerThreshold - 1
		c.openUntil = time.Now().Add(c.cooldown)
		logger.Warn("the planner is unreachable, so calls are skipped for a while", logs.DelayAttr(c.cooldown))
	case err == nil || errors.Is(err, ErrInvalid):
		c.failures = 0
	}
}

func logCall(kind string, st Stats, err error) {
	logger.Info("planner call", logs.KindAttr(kind), readTokensAttr(max(st.PromptTokens-st.CachedTokens, 0)), cachedTokensAttr(st.CachedTokens), outputTokensAttr(st.OutputTokens), logs.DurationAttr(st.Took), yieldedAttr(st.Yields), logs.ErrAttr(err))
}
