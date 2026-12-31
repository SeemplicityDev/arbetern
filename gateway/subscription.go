package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/subscriptions"
)

// Subscriptions puts a model call to a person's own plan; ok is false when the call has to go to the provider.
type Subscriptions interface {
	Ask(ctx context.Context, person string, c subscriptions.Call) (answer *subscriptions.Answer, ok bool)
}

// fromSubscription answers a call from the plan of the person the turn runs for. False leaves the call to the provider, with nothing written yet.
func (g *gateway) fromSubscription(w http.ResponseWriter, req *http.Request, c *caller, api modelAPI) bool {
	who := c.s.Speaker()
	// A plan is used on its owner's terms, not on the deployment's, so what a sensitive integration returned is not sent through one.
	if g.o.Subscriptions == nil || who.Kind != access.Person || !c.s.MayUsePlans() || req.URL.Path != api.prefix+api.meteredPath {
		return false
	}
	sent := time.Now()
	answer, ok := g.o.Subscriptions.Ask(req.Context(), who.ID, subscriptions.Call{Session: c.s.ID, API: api.name, Model: c.model, Effort: c.effort(), Body: c.asked})
	if !ok {
		return false
	}
	out := openEventStream(w)
	defer out.close()
	stored := false
	store := func() {
		if stored {
			return
		}
		stored = true
		usage, _ := answer.Usage()
		g.addSubscriptionUsage(c, usage, time.Since(sent))
	}
	defer store()
	defer answer.Close()
	for {
		ev, err := answer.Next()
		if err != nil {
			logger.Warn("a subscription's answer broke off", logs.SessionAttr(c.s.ID), logs.ErrAttr(err))
			// The status is sent already, so the engine learns it from the stream, and tries again.
			raw, _ := json.Marshal(modelErrorBody("overloaded_error", "the answer broke off; try again"))
			ev = subscriptions.Event{Type: "error", Data: raw}
		}
		_, ended := answer.Usage()
		if ended {
			// As with answerTap, the session's total is stored by the time the pod can ask again.
			store()
		}
		if gone := out.send(ev); gone != nil || ended || err != nil {
			return true
		}
	}
}

// A model can think for minutes without a word. The provider's own API sends pings meanwhile, which a plan's command line does not pass on.
const pingEvery = 20 * time.Second

type eventStream struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	ping   *time.Timer
	closed bool
}

func openEventStream(w http.ResponseWriter) *eventStream {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	s := &eventStream{w: w}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ping = time.AfterFunc(pingEvery, func() {
		_ = s.send(subscriptions.Event{Type: "ping", Data: json.RawMessage(`{"type":"ping"}`)})
	})
	return s
}

func (s *eventStream) send(ev subscriptions.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.ping.Reset(pingEvery)
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", ev.Type, ev.Data); err != nil {
		return err
	}
	_ = http.NewResponseController(s.w).Flush()
	return nil
}

func (s *eventStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.ping.Stop()
}

// The tokens count toward the session's own limit. They cost the deployment nothing, so the usage ledger has no entry for them.
func (g *gateway) addSubscriptionUsage(c *caller, u subscriptions.Usage, took time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), usageWriteTimeout)
	defer cancel()
	err := g.c.AddUsage(ctx, c.s.ID, sessions.Usage{
		Requests: 1, Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, ModelMS: took.Milliseconds(),
	}, c.fixedTokens(u.Input+u.CacheRead+u.CacheWrite))
	if err != nil {
		logger.Error("usage not recorded", logs.SessionAttr(c.s.ID), logs.ErrAttr(err))
	}
}
