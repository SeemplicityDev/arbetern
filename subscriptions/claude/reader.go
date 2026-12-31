package claude

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/subscriptions"
)

const (
	windowOverage  = "overage"
	windowFable    = "seven_day_overage_included"
	modelWindow    = "seven_day_"
	statusRejected = "rejected"
)

type reader struct {
	tools   int
	usage   tokens
	stopped bool // the answer said why it stopped, without which it broke off
	limit   *limits
	hidden  int // blocks of the answer that the session does not get
	hiding  bool
}

type line struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype"`
	Event   json.RawMessage `json:"event"`
	Tools   []string        `json:"tools"`
	Limits  *limits         `json:"rate_limit_info"`
	Error   string          `json:"error"`
	Status  int             `json:"api_error_status"`
}

type tokens struct {
	Input      int64 `json:"input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	Output     int64 `json:"output_tokens"`
}

func (t *tokens) atLeast(o tokens) {
	t.Input, t.CacheRead = max(t.Input, o.Input), max(t.CacheRead, o.CacheRead)
	t.CacheWrite, t.Output = max(t.CacheWrite, o.CacheWrite), max(t.Output, o.Output)
}

func (t tokens) total() subscriptions.Usage {
	return subscriptions.Usage{Input: t.Input, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite, Output: t.Output}
}

// Read implements subscriptions.Reader.
func (r *reader) Read(raw []byte) subscriptions.Reply {
	var l line
	if json.Unmarshal(raw, &l) != nil {
		return subscriptions.Reply{}
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" && len(l.Tools) != r.tools {
			return r.failed(subscriptions.FailedRequest, "Claude Code did not take all of the session's tools")
		}
	case "stream_event":
		return r.event(l.Event)
	case "rate_limit_event":
		if l.Limits != nil {
			r.limit = l.Limits
			reached, ofModel := l.Limits.reached()
			return subscriptions.Reply{Limits: &subscriptions.Limits{Windows: l.Limits.windows(), Reached: reached, OfModel: ofModel}}
		}
	case "assistant":
		if l.Error != "" {
			return r.refused(l.Error, l.Status)
		}
	case "result":
		return r.failed(subscriptions.FailedRequest, "Claude Code answered without asking the model")
	}
	return subscriptions.Reply{}
}

func (r *reader) event(raw json.RawMessage) subscriptions.Reply {
	var ev struct {
		Type    string          `json:"type"`
		Index   int             `json:"index"`
		Block   json.RawMessage `json:"content_block"`
		Message struct {
			Usage tokens `json:"usage"`
		} `json:"message"`
		Usage tokens `json:"usage"`
		Delta struct {
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Type == "" {
		return subscriptions.Reply{}
	}
	reply := subscriptions.Reply{Event: &subscriptions.Event{Type: ev.Type, Data: raw}}
	switch ev.Type {
	case "message_start":
		r.usage.atLeast(ev.Message.Usage)
		reply.Usage = r.usage.total()
	case "content_block_start", "content_block_delta", "content_block_stop":
		reply.Event = r.ofContent(ev.Type, ev.Index, ev.Block, raw)
	case "message_delta":
		r.usage.atLeast(ev.Usage)
		r.stopped = r.stopped || ev.Delta.StopReason != ""
		reply.Usage = r.usage.total()
	case "message_stop":
		if !r.stopped {
			return r.failed(subscriptions.FailedForNow, "the answer broke off")
		}
		reply.Last = true
	}
	return reply
}

// The session gets text and tool calls only: thinking would have its next call elsewhere refused, as in carriedOver.
func (r *reader) ofContent(kind string, index int, content, raw json.RawMessage) *subscriptions.Event {
	if kind == "content_block_start" {
		var of struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		_ = json.Unmarshal(content, &of)
		if r.hiding = of.Type != "text" && of.Type != "tool_use"; r.hiding {
			r.hidden++
		}
		if bare, ours := strings.CutPrefix(of.Name, toolPrefix); ours {
			raw = with(raw, "content_block", with(content, "name", bare))
		}
	}
	switch {
	case r.hiding:
		return nil
	case r.hidden > 0:
		raw = with(raw, "index", index-r.hidden)
	}
	return &subscriptions.Event{Type: kind, Data: raw}
}

func with(object json.RawMessage, key string, value any) json.RawMessage {
	fields := block{}
	_ = json.Unmarshal(object, &fields)
	fields[key], _ = json.Marshal(value)
	changed, _ := json.Marshal(fields)
	return changed
}

func (r *reader) failed(kind subscriptions.FailureKind, detail string) subscriptions.Reply {
	return subscriptions.Reply{Failure: &subscriptions.Failure{Kind: kind, Detail: detail}}
}

// A person reads these on the console.
var refusals = map[string]string{
	"server_error":    "Claude had an error of its own or was overloaded",
	"overloaded":      "Claude was overloaded",
	"rate_limit":      "Claude did not take more calls",
	"model_not_found": "the plan does not include the model",
	"invalid_request": "Claude did not accept the conversation",
}

func (r *reader) refused(code string, status int) subscriptions.Reply {
	// Claude Code has no code of its own for most requests that the API does not accept as they are.
	if code == "unknown" && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge) {
		code = "invalid_request"
	}
	kind := subscriptions.FailedForNow
	var until time.Time
	switch code {
	case "authentication_failed", "oauth_org_not_allowed", "account_on_hold", "billing_error":
		kind = subscriptions.FailedToken
	case "model_not_found":
		kind = subscriptions.FailedModel
	case "invalid_request", "max_output_tokens":
		kind = subscriptions.FailedRequest
	case "rate_limit":
		if r.limit == nil {
			break
		}
		if reached, ofModel := r.limit.reached(); ofModel {
			kind, until = subscriptions.FailedModel, reached.Until
		} else if reached != nil {
			kind = subscriptions.FailedLimit
		}
	}
	reply := r.failed(kind, cmp.Or(refusals[code], "Claude answered with the error "+code))
	reply.Failure.Until = until
	return reply
}

// limits is what Claude Code reports of the plan after a call; its times are in seconds since 1970.
type limits struct {
	Status       string            `json:"status"`
	Window       string            `json:"rateLimitType"`
	ResetsAt     int64             `json:"resetsAt"`
	Used         float64           `json:"utilization"`
	UsingOverage bool              `json:"isUsingOverage"`
	OverageInUse bool              `json:"overageInUse"`
	Windows      map[string]window `json:"unifiedWindows"`
}

type window struct {
	Used     float64 `json:"utilization"`
	ResetsAt int64   `json:"resetsAt"`
	Status   string  `json:"status"`
}

func (w window) reached() bool { return w.ResetsAt > 0 && (w.Status == statusRejected || w.Used >= 1) }

func at(seconds int64) time.Time { return time.Unix(seconds, 0).UTC() }

func (l *limits) windows() []subscriptions.Window {
	var out []subscriptions.Window
	for id, w := range l.Windows {
		out = append(out, subscriptions.Window{ID: id, Used: w.Used, ResetsAt: at(w.ResetsAt)})
	}
	if len(out) == 0 && l.Window != "" && l.Used > 0 && l.ResetsAt > 0 {
		out = append(out, subscriptions.Window{ID: l.Window, Used: l.Used, ResetsAt: at(l.ResetsAt)})
	}
	slices.SortFunc(out, func(a, b subscriptions.Window) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func ofPlan(window string) bool {
	family, ofFamily := strings.CutPrefix(window, modelWindow)
	return window != "" && window != windowOverage && window != windowFable && (!ofFamily || !llm.IsClaude(family))
}

// A plan that goes on at extra cost has reached its limit too: that money is the person's. When no limit that all models share
// explains the cost, it is the called model that the plan has no room for.
func (l *limits) reached() (hold *subscriptions.Hold, ofModel bool) {
	if l.Status != statusRejected && !l.UsingOverage && !l.OverageInUse {
		return nil, false
	}
	for id, w := range l.Windows {
		if w.reached() && ofPlan(id) && (hold == nil || at(w.ResetsAt).After(hold.Until)) {
			hold = &subscriptions.Hold{Window: id, Until: at(w.ResetsAt)}
		}
	}
	switch {
	case hold != nil:
		return hold, false
	case ofPlan(l.Window) && l.ResetsAt > 0:
		return &subscriptions.Hold{Window: l.Window, Until: at(l.ResetsAt)}, false
	}
	hold = &subscriptions.Hold{Window: l.Window}
	if l.ResetsAt > 0 {
		hold.Until = at(l.ResetsAt)
	}
	return hold, true
}
