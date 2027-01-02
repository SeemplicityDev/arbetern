package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"sync"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	// hourMark is what a cache marker gains to have the provider keep what it covers for an hour in place of five minutes.
	hourMark       = `,"ttl":"1h"`
	maxRefusalBody = 4 << 10
	// hourDoubts is how many calls in a row must be answered only without the hour before a model is no longer asked for it.
	hourDoubts = 3
)

// Tools and instructions come before the conversation, whose markers keep five minutes: the API takes a longer life
// only ahead of a shorter one. A call that names a life of its own is left as it is, since it may rely on that order.
func hourBody(body []byte) (kept []byte, ok bool) {
	var braces []int
	for _, field := range members(body, "tools", "system") {
		list := body[field.start:field.end]
		for _, at := range markers(list) {
			var marker map[string]json.RawMessage
			switch {
			case json.Unmarshal(list[at.start:at.end], &marker) != nil:
			case marker["ttl"] != nil:
				return nil, false
			case string(marker["type"]) == `"ephemeral"`:
				braces = append(braces, field.start+at.end-1)
			}
		}
	}
	if len(braces) == 0 {
		return nil, false
	}
	kept = make([]byte, 0, len(body)+len(braces)*len(hourMark))
	from := 0
	for _, brace := range braces {
		kept = append(append(kept, body[from:brace]...), hourMark...)
		from = brace
	}
	return append(kept, body[from:]...), true
}

type span struct{ start, end int }

func markers(list []byte) (found []span) {
	dec := json.NewDecoder(bytes.NewReader(list))
	if t, err := dec.Token(); err != nil || t != json.Delim('[') {
		return nil
	}
	var entry json.RawMessage
	for dec.More() {
		if dec.Decode(&entry) != nil {
			return nil
		}
		from := int(dec.InputOffset()) - len(entry)
		for _, at := range members(entry, "cache_control") {
			found = append(found, span{from + at.start, from + at.end})
		}
	}
	return found
}

func members(object []byte, names ...string) (found []span) {
	dec := json.NewDecoder(bytes.NewReader(object))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var value json.RawMessage
	for dec.More() {
		key, err := dec.Token()
		if err != nil || dec.Decode(&value) != nil {
			return nil
		}
		for _, name := range names {
			if key == name {
				end := int(dec.InputOffset())
				found = append(found, span{end - len(value), end})
			}
		}
	}
	return found
}

// hourRefusals counts, for each model, the calls in a row that its provider answered only without the hour.
type hourRefusals struct {
	mu     sync.Mutex
	doubts map[string]int
}

func (r *hourRefusals) has(model string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.doubts[model] >= hourDoubts
}

func (r *hourRefusals) refused(model string, status int) (settled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.doubts[model] >= hourDoubts {
		return false
	}
	if r.doubts == nil {
		r.doubts = map[string]int{}
	}
	r.doubts[model]++
	// A provider that calls the request itself wrong has said what it refused, which settles it at once.
	if status == http.StatusBadRequest || status == http.StatusUnprocessableEntity {
		r.doubts[model] = hourDoubts
	}
	return r.doubts[model] >= hourDoubts
}

func (r *hourRefusals) answered(model string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.doubts[model] < hourDoubts {
		delete(r.doubts, model)
	}
}

// withoutHour sends a call that asked for the hour once more without it when the provider does not answer it, so that
// no call fails for the asking: a provider of the Messages API need not know that life.
type withoutHour struct {
	next http.RoundTripper
	g    *gateway
}

func (t withoutHour) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	c := callerFrom(req)
	if c == nil || c.plain == nil {
		return resp, err
	}
	plain := c.plain
	c.plain = nil
	switch {
	case err != nil:
		return resp, err
	case resp.StatusCode < http.StatusBadRequest:
		t.g.noHour.answered(c.model)
		return resp, nil
	case busy(resp.StatusCode):
		return resp, nil
	}
	again := req.Clone(req.Context())
	again.Body, again.ContentLength = io.NopCloser(bytes.NewReader(plain)), int64(len(plain))
	second, err := t.next.RoundTrip(again)
	if err != nil {
		return resp, nil
	}
	why, _ := io.ReadAll(io.LimitReader(resp.Body, maxRefusalBody))
	_ = resp.Body.Close()
	if second.StatusCode == http.StatusOK && t.g.noHour.refused(c.model, resp.StatusCode) {
		logger.Warn("the model provider keeps nothing for an hour, so sessions on this model ask for the usual five minutes",
			logs.ModelAttr(c.model), logs.ProviderAttr(t.g.o.Provider.Name()), logs.HTTPStatusAttr(resp.StatusCode), logs.DetailAttr(providerWords(why)))
	}
	return second, nil
}

// A provider that asks for fewer calls is not sent one more.
func busy(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable || status == 529
}

// Only the message of a provider's error answer is kept: the rest may repeat what a session sent.
func providerWords(answer []byte) string {
	var said struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(answer, &said) != nil {
		return ""
	}
	var inner struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(said.Error, &inner)
	return text.OneLine(cmp.Or(inner.Message, said.Message), maxEventField)
}
