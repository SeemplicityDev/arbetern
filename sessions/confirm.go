package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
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
	AnswerBy   time.Time `json:"answer_by"`
	AnsweredBy string    `json:"answered_by,omitempty"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
}

// Waits reports whether the confirmation can still be answered at now.
func (q Confirmation) Waits(now time.Time) bool {
	return q.State == ConfirmPending && now.Before(q.AnswerBy)
}

func confirmKey(session, id string) string { return Prefix + session + "/confirm/" + id + ".json" }

var askedPersonRe = regexp.MustCompile(`^[A-Z0-9]{2,24}$`)

type askedMark struct {
	AnswerBy time.Time `json:"answer_by"`
}

func askedFolder(person string) string {
	if !askedPersonRe.MatchString(person) {
		return ""
	}
	return askedPrefix + person + "/"
}

func askedKey(q Confirmation) string {
	folder := askedFolder(q.Speaker)
	if folder == "" {
		return ""
	}
	return folder + q.Session + "/" + q.ID + ".json"
}

func (c *Controller) forgetAsked(ctx context.Context, q Confirmation) {
	if key := askedKey(q); key != "" {
		_ = c.b.Delete(context.WithoutCancel(ctx), key, "")
	}
}

func hashArgs(args json.RawMessage) string {
	sum := sha256.Sum256(args)
	return hex.EncodeToString(sum[:])
}

// Ask stores a pending confirmation that can be answered for wait, and shows it to the speaker through the session's hooks.
func (c *Controller) Ask(ctx context.Context, s *Session, speaker access.Principal, tool, summary string, args json.RawMessage, wait time.Duration) (Confirmation, error) {
	id, err := store.NewID()
	if err != nil {
		return Confirmation{}, err
	}
	now := c.now().UTC()
	q := Confirmation{ID: id, Session: s.ID, Speaker: speaker.ID, Tool: tool, Summary: summary, ArgsHash: hashArgs(args), State: ConfirmPending, AskedAt: now, AnswerBy: now.Add(wait)}
	if _, err := store.PutJSON(ctx, c.b, confirmKey(s.ID, id), q, store.Condition{IfNoneMatch: true}); err != nil {
		return Confirmation{}, err
	}
	ask := c.Hooks(s.Kind).Ask
	if ask == nil {
		return q, fmt.Errorf("sessions: %s sessions cannot ask for a confirmation", s.Kind)
	}
	// The marker follows the confirmation, so a reader never finds one whose confirmation is still to be written.
	if key := askedKey(q); key != "" {
		if _, err := store.PutJSON(ctx, c.b, key, askedMark{AnswerBy: q.AnswerBy}, store.Condition{}); err != nil {
			logger.Warn("a confirmation could not be marked as waiting", logs.SessionAttr(s.ID), logs.ConfirmationAttr(id), logs.ErrAttr(err))
		}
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
	now := c.now()
	for _, q := range asked {
		if q != nil && q.Waits(now) {
			out = append(out, *q)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AskedAt.Before(out[j].AskedAt) })
	return out, nil
}

// Waiting lists the confirmations that wait for a person across every session, oldest first.
func (c *Controller) Waiting(ctx context.Context, person string) ([]Confirmation, error) {
	folder := askedFolder(person)
	if folder == "" {
		return nil, nil
	}
	objects, err := c.b.List(ctx, folder)
	if err != nil {
		return nil, err
	}
	marks, keys := make([]string, 0, len(objects)), make([]string, 0, len(objects))
	for _, o := range objects {
		session, id, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(o.Key, folder), ".json"), "/")
		if ok && ValidID(session) && store.IDRe.MatchString(id) {
			marks, keys = append(marks, o.Key), append(keys, confirmKey(session, id))
		}
	}
	asked, err := store.GetEach(ctx, c.b, keys, decodeJSON[Confirmation])
	if err != nil {
		return nil, err
	}
	var out []Confirmation
	now := c.now()
	for i, q := range asked {
		if q != nil && q.Speaker == person && q.Waits(now) {
			out = append(out, *q)
			continue
		}
		// A marker outlives its confirmation only when the replica that waited for the answer stopped before it could clear it.
		_ = c.b.Delete(context.WithoutCancel(ctx), marks[i], "")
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
		c.forgetAsked(ctx, *q)
		return *q, nil
	}
	switch now := c.now().UTC(); {
	case !now.Before(q.AnswerBy):
		q.State = ConfirmExpired
	case approve:
		q.State, q.AnsweredBy, q.AnsweredAt = ConfirmApproved, by.ID, now
	default:
		q.State, q.AnsweredBy, q.AnsweredAt = ConfirmDenied, by.ID, now
	}
	if _, err := store.PutJSON(ctx, c.b, confirmKey(session, id), q, store.Condition{IfMatch: tag}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return c.Answer(ctx, session, id, by, approve)
		}
		return Confirmation{}, err
	}
	c.forgetAsked(ctx, *q)
	c.wake(session)
	return *q, nil
}

// AwaitAnswer waits for the answer to a confirmation of exactly these arguments; when ctx ends first the confirmation expires.
func (c *Controller) AwaitAnswer(ctx context.Context, q Confirmation, args json.RawMessage) (approved bool, err error) {
	if q.ArgsHash != hashArgs(args) {
		return false, errors.New("sessions: confirmation does not match the call")
	}
	defer c.forgetAsked(ctx, q)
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
			if cur == nil {
				return false, nil
			}
			cur.State = ConfirmExpired
			sctx := context.WithoutCancel(ctx)
			_, err := store.PutJSON(sctx, c.b, confirmKey(q.Session, q.ID), cur, store.Condition{IfMatch: tag})
			if !errors.Is(err, store.ErrConflict) || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return false, nil
			}
			// An answer stored since the last look came before the time to answer ended, so it is the one that counts.
			settled, _, err := store.GetJSON[Confirmation](sctx, c.b, confirmKey(q.Session, q.ID))
			return err == nil && settled.State == ConfirmApproved && settled.ArgsHash == q.ArgsHash, nil
		case <-wait:
		case <-time.After(pollTick):
		}
	}
}
