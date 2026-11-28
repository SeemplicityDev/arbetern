package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/sessions"
)

var (
	errGone = errors.New("the gateway no longer accepts this session")
	errLost = errors.New("the gateway was unreachable for too long")
)

type statusError struct{ code int }

func (e *statusError) Error() string { return fmt.Sprintf("the gateway answered HTTP %d", e.code) }

type gateway struct {
	base  string
	token string
	http  *http.Client
	grace time.Duration

	mu     sync.Mutex
	lastOK time.Time
	once   sync.Once
	lost   chan struct{}
}

func newGateway(base, token string, grace time.Duration) *gateway {
	return &gateway{
		base:   strings.TrimRight(base, "/"),
		token:  token,
		http:   &http.Client{Transport: directTransport()},
		grace:  grace,
		lastOK: time.Now(),
		lost:   make(chan struct{}),
	}
}

func directTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}

func (g *gateway) post(ctx context.Context, path string, timeout time.Duration, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, g.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		g.failed(ctx)
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusGone:
		g.reached()
		return errGone
	case resp.StatusCode/100 != 2:
		g.failed(ctx)
		return &statusError{resp.StatusCode}
	case err != nil:
		g.failed(ctx)
		return err
	}
	g.reached()
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func (g *gateway) reached() {
	g.mu.Lock()
	g.lastOK = time.Now()
	g.mu.Unlock()
}

// A request the caller cancelled says nothing about the gateway, so it does not count.
func (g *gateway) failed(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	gone := time.Since(g.lastOK) > g.grace
	g.mu.Unlock()
	if gone {
		g.once.Do(func() { close(g.lost) })
	}
}

func (g *gateway) ended(ctx context.Context, reason, detail string, tries int, timeout time.Duration) error {
	var err error
	for i := range tries {
		if i > 0 && !sleep(ctx, time.Second) {
			break
		}
		err = g.post(ctx, sessions.PathEnded, timeout, sessions.EndedRequest{Reason: reason, Detail: detail}, nil)
		if err == nil || errors.Is(err, errGone) {
			return nil
		}
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
