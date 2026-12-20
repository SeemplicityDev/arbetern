// Package inbox keeps the notices a person has not seen yet: a session shared with them, a write waiting for their approval, an answer that arrived.
package inbox

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/store"
)

// Prefix is the state prefix holding one inbox object per person.
const Prefix = "inbox/"

// Kinds of notice.
const (
	KindShared   = "shared"
	KindApproval = "approval"
	KindAnswered = "answered"
)

const (
	keep     = 50
	maxTitle = 120
	maxText  = 280
)

// ErrPerson is returned for a person id that cannot name an inbox.
var ErrPerson = errors.New("inbox: invalid person")

var personRe = regexp.MustCompile(`^[A-Z0-9]{2,24}$`)

// Notice is one thing a person should hear about.
type Notice struct {
	Seq     int64     `json:"seq"`
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Session string    `json:"session,omitempty"`
	Title   string    `json:"title,omitempty"`
	Text    string    `json:"text,omitempty"`
	By      string    `json:"by,omitempty"`
}

type box struct {
	Next    int64    `json:"next"`
	Notices []Notice `json:"notices"`
}

// Store reads and writes inboxes in the state bucket.
type Store struct {
	b   *store.Backend
	now func() time.Time

	mu     sync.Mutex
	wakers map[string]chan struct{}
}

// New returns the inbox store over a state backend.
func New(b *store.Backend) *Store {
	return &Store{b: b, now: time.Now, wakers: map[string]chan struct{}{}}
}

func key(person string) string { return Prefix + person + ".json" }

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Add appends a notice to a person's inbox and returns it with its sequence number and time.
func (s *Store) Add(ctx context.Context, person string, n Notice) (Notice, error) {
	if !personRe.MatchString(person) {
		return Notice{}, ErrPerson
	}
	n.At = s.now().UTC()
	n.Title, n.Text = clip(n.Title, maxTitle), clip(n.Text, maxText)
	_, err := store.Merge(ctx, s.b, key(person), 0, func(doc *box) {
		n.Seq = max(doc.Next, 1)
		doc.Next = n.Seq + 1
		doc.Notices = append(doc.Notices, n)
		if extra := len(doc.Notices) - keep; extra > 0 {
			doc.Notices = doc.Notices[extra:]
		}
	})
	if err != nil {
		return Notice{}, err
	}
	s.wake(person)
	return n, nil
}

// After returns the kept notices with a sequence number above after, oldest first, and the newest sequence number; a negative after returns no notices.
func (s *Store) After(ctx context.Context, person string, after int64) (notices []Notice, latest int64, err error) {
	if !personRe.MatchString(person) {
		return nil, 0, ErrPerson
	}
	doc, _, err := store.GetJSON[box](ctx, s.b, key(person))
	if errors.Is(err, store.ErrNotFound) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	latest = max(doc.Next-1, 0)
	if after < 0 {
		return nil, latest, nil
	}
	for _, n := range doc.Notices {
		if n.Seq > after {
			notices = append(notices, n)
		}
	}
	return notices, latest, nil
}

// Changed returns a channel closed at the next notice added for person on this replica.
func (s *Store) Changed(person string) <-chan struct{} {
	if !personRe.MatchString(person) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := s.wakers[person]
	if ch == nil {
		ch = make(chan struct{})
		s.wakers[person] = ch
	}
	return ch
}

func (s *Store) wake(person string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.wakers[person]; ch != nil {
		close(ch)
		delete(s.wakers, person)
	}
}
