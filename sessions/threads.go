package sessions

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/store"
)

var (
	// ErrWider refuses to show a session where someone sees it who may not open it.
	ErrWider = errors.New("the session is seen by people who may not open the other one")
	// ErrWaiting refuses to show a session while a request waits whose sender may not read what it has used.
	ErrWaiting = errors.New("a request waits in the session whose sender may not read what the other one has used")
)

const (
	maxThreadSessions = 50
	maxPosts          = 50
	maxDrawsOn        = 50
)

// Post is a Slack thread a session wrote in from outside; ThreadTS is the thread's first message.
type Post struct {
	Channel  string    `json:"channel"`
	ThreadTS string    `json:"thread_ts"`
	URL      string    `json:"url,omitempty"`
	At       time.Time `json:"at"`
}

// ThreadSession is a session of a Slack thread: one that answers in it or, with Posted, one that wrote there from outside.
type ThreadSession struct {
	Session string    `json:"session"`
	Posted  bool      `json:"posted,omitempty"`
	At      time.Time `json:"at"`
}

type threadRecord struct {
	Channel  string          `json:"channel"`
	ThreadTS string          `json:"thread_ts"`
	Sessions []ThreadSession `json:"sessions"`
}

func threadKey(channel, threadTS string) string {
	return hashedKey(threadsPrefix, channel+":"+threadTS)
}

func newest[T any](list []T, most int) []T {
	return slices.Clone(list[max(0, len(list)-most):])
}

// PostedIn reports whether the session is known to have written in the thread from outside.
func (s *Session) PostedIn(channel, threadTS string) bool {
	return slices.ContainsFunc(s.Posts, func(p Post) bool { return p.Channel == channel && p.ThreadTS == threadTS })
}

func (c *Controller) addToThread(ctx context.Context, channel, threadTS string, member ThreadSession) error {
	_, err := store.Merge(ctx, c.b, threadKey(channel, threadTS), recordAttempts, func(d *threadRecord) {
		d.Channel, d.ThreadTS = channel, threadTS
		if slices.ContainsFunc(d.Sessions, func(m ThreadSession) bool { return m.Session == member.Session }) {
			return
		}
		if len(d.Sessions) >= maxThreadSessions {
			// What wrote there from outside is what the thread is about, so the oldest that only answered goes first.
			i := max(0, slices.IndexFunc(d.Sessions, func(m ThreadSession) bool { return !m.Posted }))
			d.Sessions = slices.Delete(d.Sessions, i, i+1)
		}
		d.Sessions = append(d.Sessions, member)
	})
	return err
}

// JoinThread lists a session among those of the Slack thread it answers in.
func (c *Controller) JoinThread(ctx context.Context, s *Session) error {
	if s.Channel == "" || s.ThreadTS == "" {
		return nil
	}
	return c.addToThread(ctx, s.Channel, s.ThreadTS, ThreadSession{Session: s.ID, At: s.CreatedAt})
}

// RecordPost links a session and a Slack thread it wrote in from outside, so that each leads to the other.
func (c *Controller) RecordPost(ctx context.Context, id string, p Post) error {
	if p.Channel == "" || p.ThreadTS == "" {
		return errors.New("sessions: a post needs a channel and a thread")
	}
	if p.At.IsZero() {
		p.At = c.now().UTC()
	}
	if err := c.addToThread(ctx, p.Channel, p.ThreadTS, ThreadSession{Session: id, Posted: true, At: p.At}); err != nil {
		return err
	}
	_, err := c.update(ctx, id, func(s *Session) bool {
		if s.PostedIn(p.Channel, p.ThreadTS) {
			return false
		}
		s.Posts = newest(append(s.Posts, p), maxPosts)
		return true
	})
	return err
}

// ThreadSessions lists the sessions of a Slack thread, the newest first.
func (c *Controller) ThreadSessions(ctx context.Context, channel, threadTS string) ([]ThreadSession, error) {
	d, _, err := store.GetJSON[threadRecord](ctx, c.b, threadKey(channel, threadTS))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	slices.Reverse(d.Sessions)
	return d.Sessions, nil
}

func (s *Session) addSource(id string) {
	if !slices.Contains(s.DrawsOn, id) {
		s.DrawsOn = newest(append(s.DrawsOn, id), maxDrawsOn)
	}
}

// Cite lists another session among those this one draws on, for something about it that everyone may read.
func (c *Controller) Cite(ctx context.Context, s *Session, id string) error {
	_, err := c.update(ctx, s.ID, func(cur *Session) bool {
		if cur.ID == id || slices.Contains(cur.DrawsOn, id) {
			return false
		}
		cur.addSource(id)
		return true
	})
	return err
}

// DrawOn records that the session is about to be shown what other did, before it is; after an error it must not be shown.
// Whoever sees it must from then on be able to read all that other has used, which covers answers for a request that waits in it already.
func (c *Controller) DrawOn(ctx context.Context, s, other *Session, covers func(p access.Principal, used access.Grant) bool) error {
	if s.ID == other.ID {
		return nil
	}
	read := other.Used.ReadOnly()
	var refused error
	_, err := c.update(ctx, s.ID, func(cur *Session) bool {
		refused = nil
		noShare := cur.NoShare || !other.openToAll() && !other.belongsTo(cur.Opener)
		switch {
		case !cur.Within(other):
			refused = ErrWider
		case slices.Contains(cur.DrawsOn, other.ID) && cur.Used.Covers(read) && cur.NoShare == noShare:
			return false
		case slices.ContainsFunc(cur.Pending, func(p Prompt) bool { return p.Speaker.ID != cur.Opener.ID && !covers(p.Speaker, read) }):
			refused = ErrWaiting
		}
		if refused != nil {
			return false
		}
		cur.addSource(other.ID)
		cur.Used = access.NewGrant(append(slices.Clone(cur.Used.Read), read.Read...), cur.Used.Write)
		cur.NoShare = noShare
		return true
	})
	if err == nil {
		err = refused
	}
	return err
}
