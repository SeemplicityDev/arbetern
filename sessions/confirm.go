package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/store"
)

// States of a confirmation.
const (
	ConfirmPending  = "pending"
	ConfirmApproved = "approved"
	ConfirmDenied   = "denied"
	ConfirmExpired  = "expired"
)

var ErrNotYours = errors.New("only the person who asked may answer")

// Confirmation is a write waiting for the person it runs for; it is bound to one call with its exact arguments.
type Confirmation struct {
	ID         string    `json:"id"`
	Session    string    `json:"session"`
	Speaker    string    `json:"speaker"`
	Tool       string    `json:"tool"`
	Summary    string    `json:"summary"`
	ArgsHash   string    `json:"args_hash"`
	State      string    `json:"state"`
	AskedAt    time.Time `json:"asked_at"`
	AnsweredBy string    `json:"answered_by,omitempty"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
}

func confirmKey(session, id string) string { return Prefix + session + "/confirm/" + id + ".json" }

func hashArgs(args json.RawMessage) string {
	sum := sha256.Sum256(args)
	return hex.EncodeToString(sum[:])
}

// Ask stores a pending confirmation and shows it to the speaker through the session's hooks.
func (c *Controller) Ask(ctx context.Context, s *Session, speaker access.Principal, tool, summary string, args json.RawMessage) (Confirmation, error) {
	id, err := store.NewID()
	if err != nil {
		return Confirmation{}, err
	}
	q := Confirmation{ID: id, Session: s.ID, Speaker: speaker.ID, Tool: tool, Summary: summary, ArgsHash: hashArgs(args), State: ConfirmPending, AskedAt: c.now().UTC()}
	if _, err := store.PutJSON(ctx, c.b, confirmKey(s.ID, id), q, store.Condition{IfNoneMatch: true}); err != nil {
		return Confirmation{}, err
	}
	ask := c.Hooks(s.Kind).Ask
	if ask == nil {
		return q, fmt.Errorf("sessions: %s sessions cannot ask for a confirmation", s.Kind)
	}
	ask(ctx, s, q)
	return q, nil
}

// Pending lists the confirmations of a session that still wait for an answer, oldest first.
func (c *Controller) Pending(ctx context.Context, session string) ([]Confirmation, error) {
	if !ValidID(session) {
		return nil, ErrNotFound
	}
	objects, err := c.b.List(ctx, Prefix+session+"/confirm/")
	if err != nil {
		return nil, err
	}
	asked, err := store.GetEach(ctx, c.b, keysOf(objects), decodeJSON[Confirmation])
	if err != nil {
		return nil, err
	}
	var out []Confirmation
	for _, q := range asked {
		if q != nil && q.State == ConfirmPending {
			out = append(out, *q)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AskedAt.Before(out[j].AskedAt) })
	return out, nil
}

// Answer settles a pending confirmation; only the person it was asked of may answer, and only once.
func (c *Controller) Answer(ctx context.Context, session, id string, by access.Principal, approve bool) (Confirmation, error) {
	if !ValidID(session) || !store.IDRe.MatchString(id) {
		return Confirmation{}, ErrNotFound
	}
	q, tag, err := store.GetJSON[Confirmation](ctx, c.b, confirmKey(session, id))
	if errors.Is(err, store.ErrNotFound) {
		return Confirmation{}, ErrNotFound
	}
	if err != nil {
		return Confirmation{}, err
	}
	if by.IsZero() || by.ID != q.Speaker {
		return *q, ErrNotYours
	}
	if q.State != ConfirmPending {
		return *q, nil
	}
	q.State = ConfirmDenied
	if approve {
		q.State = ConfirmApproved
	}
	q.AnsweredBy, q.AnsweredAt = by.ID, c.now().UTC()
	if _, err := store.PutJSON(ctx, c.b, confirmKey(session, id), q, store.Condition{IfMatch: tag}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return c.Answer(ctx, session, id, by, approve)
		}
		return Confirmation{}, err
	}
	c.wake(session)
	return *q, nil
}

// AwaitAnswer waits for the answer to a confirmation of exactly these arguments; when ctx ends first the confirmation expires.
func (c *Controller) AwaitAnswer(ctx context.Context, q Confirmation, args json.RawMessage) (approved bool, err error) {
	if q.ArgsHash != hashArgs(args) {
		return false, errors.New("sessions: confirmation does not match the call")
	}
	for {
		wait := c.waiter(q.Session)
		cur, tag, err := store.GetJSON[Confirmation](ctx, c.b, confirmKey(q.Session, q.ID))
		if err != nil && ctx.Err() == nil {
			return false, err
		}
		if err == nil && cur.State != ConfirmPending {
			return cur.State == ConfirmApproved && cur.ArgsHash == q.ArgsHash, nil
		}
		select {
		case <-ctx.Done():
			if cur != nil {
				cur.State = ConfirmExpired
				_, _ = store.PutJSON(context.WithoutCancel(ctx), c.b, confirmKey(q.Session, q.ID), cur, store.Condition{IfMatch: tag})
			}
			return false, nil
		case <-wait:
		case <-time.After(pollTick):
		}
	}
}
