package access

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

const (
	AuditTool         = "tool"
	AuditConfirm      = "confirm"
	AuditDeny         = "deny"
	AuditPolicy       = "policy"
	AuditKey          = "key"
	AuditAPI          = "api"
	AuditDevice       = "device"
	AuditShare        = "share"
	AuditJoin         = "join"
	AuditContext      = "context"
	AuditSubscription = "subscription"
	AuditGateway      = "gateway"
)

const (
	auditPrefix       = "audit/"
	auditDay          = "2006-01-02"
	auditBuffer       = 4096
	auditFinalTimeout = 10 * time.Second
	auditEvery        = 10 * time.Second
	auditReadWindow   = 8
)

var auditDayRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Entry is one audit record; Args must already be redacted by the caller.
type Entry struct {
	At          time.Time `json:"at"`
	Session     string    `json:"session,omitempty"`
	Principal   string    `json:"principal,omitempty"`
	Key         string    `json:"key,omitempty"`    // the name of the API key the principal is, when it is one
	Device      string    `json:"device,omitempty"` // the id of the desktop device the entry is about
	Kind        string    `json:"kind,omitempty"`
	Tool        string    `json:"tool,omitempty"`
	Integration string    `json:"integration,omitempty"`
	Action      Action    `json:"action,omitempty"`
	Allowed     bool      `json:"allowed,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	Args        string    `json:"args,omitempty"`
	Detail      string    `json:"detail,omitempty"`
	TookMS      int64     `json:"took_ms,omitempty"`
	Dropped     int64     `json:"dropped,omitempty"`
}

// Audit is an append-only log of access events kept in the state bucket.
type Audit struct {
	backend *store.Backend

	mu      sync.Mutex
	pending []Entry
	dropped int64
	keyName func(principal string) string

	flush sync.Mutex

	stop     chan struct{}
	stopOnce sync.Once
}

// NewAudit returns an audit log that writes under the backend's audit/ prefix.
func NewAudit(b *store.Backend) *Audit { return &Audit{backend: b, stop: make(chan struct{})} }

// Record buffers one entry without blocking; when the buffer is full the oldest entry is lost and counted.
func (a *Audit) Record(e Entry) {
	if a == nil {
		return
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.At = e.At.UTC()
	a.mu.Lock()
	defer a.mu.Unlock()
	if e.Key == "" && a.keyName != nil {
		e.Key = a.keyName(e.Principal)
	}
	a.pending = append(a.pending, e)
	a.trim()
}

func (a *Audit) nameKeys(nameOf func(principal string) string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.keyName = nameOf
	a.mu.Unlock()
}

func (a *Audit) trim() {
	over := len(a.pending) - auditBuffer
	if over <= 0 {
		return
	}
	for _, lost := range a.pending[:over] {
		a.dropped += 1 + lost.Dropped
	}
	a.pending = a.pending[over:]
}

// Start flushes on a ticker until ctx ends or Close is called; the returned channel closes after the final flush.
func (a *Audit) Start(ctx context.Context, every time.Duration) <-chan struct{} {
	done := make(chan struct{})
	if a == nil {
		close(done)
		return done
	}
	if every <= 0 {
		auditLogger.Warn("the flush interval is not positive, so the default is used", givenIntervalAttr(every), logs.IntervalAttr(auditEvery))
		every = auditEvery
	}
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if err := a.Flush(ctx); err != nil && ctx.Err() == nil {
					auditLogger.Error("audit entries not written, keeping them for the next flush", logs.ErrAttr(err))
				}
				continue
			case <-ctx.Done():
			case <-a.stop:
			}
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditFinalTimeout)
			if err := a.Flush(last); err != nil {
				auditLogger.Error("the last audit entries were not written", logs.ErrAttr(err))
			}
			cancel()
			return
		}
	}()
	return done
}

// Close stops the ticker and flushes what is buffered; call it last on shutdown.
func (a *Audit) Close(ctx context.Context) error {
	if a == nil {
		return nil
	}
	a.stopOnce.Do(func() {
		if a.stop != nil {
			close(a.stop)
		}
	})
	return a.Flush(ctx)
}

func (a *Audit) take() []Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	batch := a.pending
	a.pending = nil
	if len(batch) > 0 && a.dropped > 0 {
		batch[0].Dropped += a.dropped
		a.dropped = 0
	}
	return batch
}

func (a *Audit) restore(batch []Entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pending = append(batch, a.pending...)
	a.trim()
}

// Flush writes the buffered entries as one JSON-lines object per day; entries that fail to write stay buffered, ones that cannot be encoded are dropped and counted.
func (a *Audit) Flush(ctx context.Context) error {
	if a == nil || a.backend == nil {
		return errNoBackend
	}
	a.flush.Lock()
	defer a.flush.Unlock()
	batch := a.take()
	if len(batch) == 0 {
		return nil
	}
	byDay := map[string][]Entry{}
	var days []string
	for _, e := range batch {
		day := e.At.Format(auditDay)
		if _, ok := byDay[day]; !ok {
			days = append(days, day)
		}
		byDay[day] = append(byDay[day], e)
	}
	suffix := store.InstanceID() + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + ".jsonl"
	var failed []Entry
	var errs []error
	for _, day := range days {
		if unwritten, err := a.writeDay(ctx, auditPrefix+day+"/"+suffix, byDay[day]); err != nil {
			errs = append(errs, err)
			failed = append(failed, unwritten...)
		}
	}
	if len(failed) > 0 {
		a.restore(failed)
	}
	return errors.Join(errs...)
}

func (a *Audit) writeDay(ctx context.Context, key string, entries []Entry) ([]Entry, error) {
	var buf bytes.Buffer
	var skipped int64
	encoded := make([]Entry, 0, len(entries))
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			auditLogger.Error("an audit entry cannot be encoded and was skipped", logs.ErrAttr(err))
			skipped += 1 + e.Dropped
			continue
		}
		buf.Write(line)
		buf.WriteByte('\n')
		encoded = append(encoded, e)
	}
	if skipped > 0 {
		a.mu.Lock()
		a.dropped += skipped
		a.mu.Unlock()
	}
	if len(encoded) == 0 {
		return nil, nil
	}
	if _, err := a.backend.Put(ctx, key, buf.Bytes(), "application/x-ndjson", store.Condition{IfNoneMatch: true}); err != nil {
		return encoded, fmt.Errorf("audit: write %s: %w", key, err)
	}
	return nil, nil
}

func flushedAt(o store.Object) time.Time {
	name := strings.TrimSuffix(o.Key[strings.LastIndex(o.Key, "/")+1:], ".jsonl")
	if i := strings.LastIndex(name, "-"); i >= 0 {
		if nanos, err := strconv.ParseInt(name[i+1:], 10, 64); err == nil {
			return time.Unix(0, nanos)
		}
	}
	return o.LastModified
}

// Read returns the day's entries (YYYY-MM-DD, UTC), newest first; limit <= 0 returns all of them.
func (a *Audit) Read(ctx context.Context, day string, limit int) ([]Entry, error) {
	if a == nil || a.backend == nil {
		return nil, errNoBackend
	}
	if !auditDayRe.MatchString(day) {
		return nil, fmt.Errorf("audit: %q is not a day (use YYYY-MM-DD)", day)
	}
	objects, err := a.backend.List(ctx, auditPrefix+day+"/")
	if err != nil {
		return nil, fmt.Errorf("audit: list %s: %w", day, err)
	}
	sort.SliceStable(objects, func(i, j int) bool { return flushedAt(objects[i]).After(flushedAt(objects[j])) })
	var out []Entry
	newestFirst := func() {
		sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	}
	for window := range slices.Chunk(objects, auditReadWindow) {
		// Entries are never newer than their object's flush time, so older objects cannot change the first limit entries.
		if limit > 0 && len(out) >= limit {
			newestFirst()
			if !flushedAt(window[0]).After(out[limit-1].At) {
				break
			}
		}
		keys := make([]string, len(window))
		for i, o := range window {
			keys[i] = o.Key
		}
		batches, err := store.GetEach(ctx, a.backend, keys, decodeLines)
		if err != nil {
			return nil, fmt.Errorf("audit: read %s: %w", day, err)
		}
		out = append(out, slices.Concat(batches...)...)
	}
	newestFirst()
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func decodeLines(body []byte) ([]Entry, error) {
	var out []Entry
	for _, line := range bytes.Split(body, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}
