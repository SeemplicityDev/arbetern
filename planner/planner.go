// Package planner is the client of the local model that rewrites prompts, picks from the catalogue and keeps per-person profiles.
package planner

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
	"strings"
	"sync"
	"time"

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
	defaultPlanTimeout    = 45 * time.Second
	defaultRewriteTimeout = 4 * time.Second
	defaultProfileTimeout = 120 * time.Second
	defaultMaxInputChars  = 24000
	dialTimeout           = 3 * time.Second
	breakerThreshold      = 3
	breakerCooldown       = 15 * time.Second
	responseMax           = 1 << 20
	errorDetailMax        = 200
)

// Config locates the planner and bounds its calls; MaxInputChars counts the bytes of request-specific input.
type Config struct {
	URL            string
	Model          string
	Slots          int
	PlanTimeout    time.Duration
	RewriteTimeout time.Duration
	ProfileTimeout time.Duration
	MaxInputChars  int
}

// Stats is what one call read and wrote, and how long it took including the wait for a slot.
type Stats struct {
	PromptTokens int
	CachedTokens int
	OutputTokens int
	Took         time.Duration
}

// Client calls the planner with a cap on calls in flight and a breaker for a server that is away.
type Client struct {
	cfg      Config
	http     *http.Client
	slots    chan struct{}
	cooldown time.Duration

	mu        sync.Mutex
	failures  int
	openUntil time.Time
}

// New returns a client for cfg, with defaults for every unset bound.
func New(cfg Config) *Client {
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.Slots <= 0 {
		cfg.Slots = defaultSlots
	}
	if cfg.PlanTimeout <= 0 {
		cfg.PlanTimeout = defaultPlanTimeout
	}
	if cfg.RewriteTimeout <= 0 {
		cfg.RewriteTimeout = defaultRewriteTimeout
	}
	if cfg.ProfileTimeout <= 0 {
		cfg.ProfileTimeout = defaultProfileTimeout
	}
	if cfg.MaxInputChars <= 0 {
		cfg.MaxInputChars = defaultMaxInputChars
	}
	// A dial that hangs must count as down, not as slow, or the breaker never opens for an address that is gone.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	transport.MaxIdleConnsPerHost = cfg.Slots
	return &Client{
		cfg:      cfg,
		http:     &http.Client{Transport: transport},
		slots:    make(chan struct{}, cfg.Slots),
		cooldown: breakerCooldown,
	}
}

// Enabled reports whether a planner is configured.
func (c *Client) Enabled() bool { return c != nil && c.cfg.URL != "" }

type call struct {
	kind      string
	timeout   time.Duration
	wait      bool
	system    string
	user      string
	format    json.RawMessage
	maxTokens int
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string          `json:"model,omitempty"`
	Messages       []chatMessage   `json:"messages"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      int             `json:"max_tokens"`
	TemplateKwargs templateKwargs  `json:"chat_template_kwargs"`
	ResponseFormat json.RawMessage `json:"response_format"`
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

func (c *Client) run(ctx context.Context, k call, out any) (Stats, error) {
	started := time.Now()
	if !c.allow() {
		return Stats{}, fmt.Errorf("%w: breaker open", ErrDown)
	}
	ctx, cancel := context.WithTimeout(ctx, k.timeout)
	defer cancel()
	st, err := c.exchange(ctx, k, out)
	st.Took = time.Since(started)
	logCall(k.kind, st, err)
	return st, err
}

func (c *Client) exchange(ctx context.Context, k call, out any) (Stats, error) {
	if err := c.acquire(ctx, k.wait); err != nil {
		return Stats{}, err
	}
	defer func() { <-c.slots }()
	resp, err := c.post(ctx, k)
	c.record(err)
	if err != nil {
		return Stats{}, err
	}
	st := resp.stats()
	content, err := resp.content()
	if err != nil {
		return st, err
	}
	return st, decodeStrict(content, out)
}

func (c *Client) acquire(ctx context.Context, wait bool) error {
	select {
	case c.slots <- struct{}{}:
		return nil
	default:
	}
	if !wait {
		return ErrBusy
	}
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
			{Role: "user", Content: k.user},
		},
		MaxTokens:      k.maxTokens,
		ResponseFormat: k.format,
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
		return fmt.Errorf("%w: text after the JSON object", ErrInvalid)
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
		log.Printf("[planner] unreachable, skipping calls for %s", c.cooldown)
	case err == nil || errors.Is(err, ErrInvalid):
		c.failures = 0
	}
}

func logCall(kind string, st Stats, err error) {
	line := fmt.Sprintf("[planner] %s read=%d cached=%d wrote=%d ms=%d",
		kind, max(st.PromptTokens-st.CachedTokens, 0), st.CachedTokens, st.OutputTokens, st.Took.Milliseconds())
	if err != nil {
		line += " err=" + err.Error()
	}
	log.Print(line)
}
