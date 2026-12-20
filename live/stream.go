// Package live serves Server-Sent Events: session rooms with presence, and a person's inbox.
package live

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Reasons a stream gives in its closing bye frame.
const (
	ByeEnded    = "ended"
	ByeAccess   = "access"
	ByeRestart  = "restart"
	ByeFull     = "full"
	ByeLifetime = "lifetime"
)

const (
	eventSession       = "session"
	eventEvents        = "events"
	eventConfirmations = "confirmations"
	eventPresence      = "presence"
	eventBye           = "bye"
	eventReady         = "ready"
	eventNotice        = "notice"
)

const writeWait = 15 * time.Second

var errAborted = errors.New("live: the stream was dropped")

// Frame is one Server-Sent Event; Data is sent as one line of JSON.
type Frame struct {
	Event string
	ID    string
	Data  any
}

// Bye is the frame that ends a stream.
func Bye(reason string) Frame {
	return Frame{Event: eventBye, Data: map[string]string{"reason": reason}}
}

// Cursor is where a reconnecting client left off: the Last-Event-ID header, else the after parameter, else absent.
func Cursor(r *http.Request, absent int64) int64 {
	for _, raw := range []string{r.Header.Get("Last-Event-ID"), r.URL.Query().Get("after")} {
		if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			return n
		}
	}
	return absent
}

// Stream writes frames to one client.
type Stream struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	rc      *http.ResponseController
	aborted atomic.Bool
}

var streamHeaders = map[string]string{
	"Content-Type":      "text/event-stream",
	"Cache-Control":     "no-store",
	"X-Accel-Buffering": "no",
}

// Open starts an event stream on w, or fails when w cannot flush.
func Open(w http.ResponseWriter, _ *http.Request) (*Stream, error) {
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return nil, fmt.Errorf("live: clear the write deadline: %w", err)
	}
	if !flushes(w) {
		return nil, errors.New("live: the response cannot stream")
	}
	h := w.Header()
	for k, v := range streamHeaders {
		h.Set(k, v)
	}
	// The status goes through w: a flush alone reaches past a wrapping writer, which would then set it a second time.
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return nil, fmt.Errorf("live: the response cannot stream: %w", err)
	}
	return &Stream{w: w, rc: rc}, nil
}

func flushes(w http.ResponseWriter) bool {
	for {
		switch t := w.(type) {
		case http.Flusher, interface{ FlushError() error }:
			return true
		case interface{ Unwrap() http.ResponseWriter }:
			w = t.Unwrap()
		default:
			return false
		}
	}
}

// Send writes one frame and flushes it.
func (s *Stream) Send(f Frame) error {
	data, err := json.Marshal(f.Data)
	if err != nil {
		return fmt.Errorf("live: encode %s frame: %w", f.Event, err)
	}
	var b bytes.Buffer
	b.Grow(len(data) + len(f.Event) + len(f.ID) + 24)
	if f.Event != "" {
		b.WriteString("event: " + f.Event + "\n")
	}
	if f.ID != "" {
		b.WriteString("id: " + f.ID + "\n")
	}
	b.WriteString("data: ")
	b.Write(data)
	b.WriteString("\n\n")
	return s.write(b.Bytes())
}

// Ping writes a comment line that keeps the connection open through proxies.
func (s *Stream) Ping() error { return s.write([]byte(": ping\n\n")) }

func (s *Stream) write(p []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aborted.Load() {
		return errAborted
	}
	// A client that stopped reading must fail the write instead of holding this goroutine.
	_ = s.rc.SetWriteDeadline(time.Now().Add(writeWait))
	if _, err := s.w.Write(p); err != nil {
		return err
	}
	return s.rc.Flush()
}

func (s *Stream) abort() {
	s.aborted.Store(true)
	_ = s.rc.SetWriteDeadline(time.Unix(1, 0))
}
