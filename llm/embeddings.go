package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/text"
)

const (
	embeddingRequestTimeout = 60 * time.Second
	maxEmbeddingInputChars  = 24000
	maxResponseBody         = 10 << 20
	baseRetryDelay          = 2 * time.Second
	maxRetryDelay           = 60 * time.Second
)

// Embedder produces text embeddings with an Amazon Titan model on Bedrock.
type Embedder struct {
	model      string
	dims       int
	httpClient *http.Client
	bedrock    *bedrockConfig
}

// DefaultEmbeddingDimensions is the native output size of a known embedding
// model, or 0 when the model is unknown and the size must be configured.
func DefaultEmbeddingDimensions(model string) int {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "titan-embed-text-v2"):
		return 1024
	case strings.Contains(m, "titan-embed-text-v1"):
		return 1536
	}
	return 0
}

// NewBedrockEmbedder embeds with an Amazon Titan text-embedding model.
func NewBedrockEmbedder(ctx context.Context, region, model, apiKey string, dims int) (*Embedder, error) {
	if !strings.HasPrefix(strings.ToLower(model), "amazon.titan-embed") {
		return nil, fmt.Errorf("unsupported Bedrock embedding model %q (amazon.titan-embed-* is supported)", model)
	}
	bc, err := newBedrockConfig(ctx, region, apiKey)
	if err != nil {
		return nil, err
	}
	return &Embedder{model: model, dims: dims, httpClient: &http.Client{Timeout: embeddingRequestTimeout}, bedrock: bc}, nil
}

// Model is the embedding model or deployment name.
func (e *Embedder) Model() string { return e.model }

// Dimensions is the length of every vector Embed returns.
func (e *Embedder) Dimensions() int { return e.dims }

// Embed returns one vector per text, in order; a failing backend is skipped by its breaker rather than waited on.
func (e *Embedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	clipped := make([]string, len(texts))
	for i, t := range texts {
		clipped[i] = text.TruncatePlain(t, maxEmbeddingInputChars)
	}
	br := breakerFor("embeddings:"+e.model, "Embeddings ("+e.model+")")
	if !br.allow() {
		return nil, fmt.Errorf("%w: embeddings model %s", ErrDependencyDown, e.model)
	}
	var (
		out [][]float32
		err error
	)
	out, err = e.embedTitan(ctx, clipped)
	// A caller that gave up says nothing about the backend.
	if err != nil && ctx.Err() == nil {
		br.fail(err)
		return nil, err
	}
	if err != nil {
		br.abandon()
		return nil, err
	}
	br.ok()
	return out, nil
}

func (e *Embedder) embedTitan(ctx context.Context, texts []string) ([][]float32, error) {
	v2 := strings.Contains(strings.ToLower(e.model), "v2")
	out := make([][]float32, 0, len(texts))
	for _, t := range texts {
		body := map[string]any{"inputText": t}
		if v2 {
			body["dimensions"] = e.dims
			body["normalize"] = true
		}
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		resp, err := e.post(ctx, e.bedrock.invokeURL(e.model), payload, func(r *http.Request) error {
			return e.bedrock.authorize(ctx, r, payload)
		})
		if err != nil {
			return nil, err
		}
		var parsed struct {
			Embedding []float32 `json:"embedding"`
		}
		if err := json.Unmarshal(resp, &parsed); err != nil {
			return nil, fmt.Errorf("decode embedding: %w", err)
		}
		if len(parsed.Embedding) != e.dims {
			return nil, fmt.Errorf("model %s returned %d dimensions, expected %d", e.model, len(parsed.Embedding), e.dims)
		}
		out = append(out, parsed.Embedding)
	}
	return out, nil
}

func (e *Embedder) post(ctx context.Context, apiURL string, payload []byte, authorize func(*http.Request) error) ([]byte, error) {
	var lastStatus int
	var lastBody []byte
	for attempt := 0; attempt <= 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		if err := authorize(req); err != nil {
			return nil, err
		}
		resp, err := e.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("embeddings request failed: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
		retryAfter := resp.Header.Get("Retry-After")
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read embeddings response: %w", err)
		}
		if resp.StatusCode == http.StatusOK {
			return body, nil
		}
		lastStatus, lastBody = resp.StatusCode, body
		if !isRetryable(resp.StatusCode) {
			break
		}
		wait := retryDelay(retryAfter, attempt)
		log.Printf("[llm] embeddings retryable %d, backing off %s", resp.StatusCode, wait)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("embeddings API returned %d: %s", lastStatus, extractAPIErrorMessage(lastBody))
}

func isRetryable(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests || statusCode >= 500
}

// retryDelay honours Retry-After and otherwise backs off with jitter, so callers that failed together do not come back together.
func retryDelay(retryAfter string, attempt int) time.Duration {
	var d time.Duration
	if ra := strings.TrimSpace(retryAfter); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
			d = time.Duration(secs) * time.Second
		} else if t, err := http.ParseTime(ra); err == nil {
			if until := time.Until(t); until > 0 {
				d = until
			}
		}
	}
	if d == 0 {
		d = baseRetryDelay << attempt
	}
	if d > maxRetryDelay {
		d = maxRetryDelay
	}
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}
