package supervisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const refusal = "Not permitted in this session."

// exchange is one prompt in a session of the engine and what came of it: a turn's own, or a subagent's.
type exchange struct {
	s        *supervisor
	session  string
	key      string
	agent    int
	id       string
	tools    map[string]string
	called   map[string]bool
	finished map[string]bool
	refused  map[string]bool
}

// The engine's own message ids open with a millisecond stamp and sort by it, so this id keeps that shape ahead of the part taken from the key.
func promptID(key string, at time.Time) string {
	sum := sha256.Sum256([]byte(key))
	stamp := uint64(at.UnixMilli()) << 12 & (1<<48 - 1)
	return fmt.Sprintf("msg_%012x%s", stamp, hex.EncodeToString(sum[:7]))
}

func (s *supervisor) newExchange(session, key string, agent int) exchange {
	x := exchange{
		s: s, session: session, key: key, agent: agent,
		tools: map[string]string{}, called: map[string]bool{}, finished: map[string]bool{}, refused: map[string]bool{},
	}
	x.id = promptID(x.scoped(key), time.Now())
	return x
}

// scoped keeps an id apart from the same one of another subagent of the turn.
func (x *exchange) scoped(id string) string {
	if x.agent == 0 {
		return id
	}
	return strconv.Itoa(x.agent) + "/" + id
}

func (x *exchange) emit(e sessions.Event) int64 {
	e.Turn, e.Agent = x.key, x.agent
	return x.s.emit(e)
}

func (x *exchange) note(text string) {
	x.emit(sessions.Event{Type: sessions.EventNote, Text: clip(text, 500)})
}

func (x *exchange) observe(e engineEvent) {
	d := e.Data
	switch e.Type {
	case "session.tool.input.started":
		x.tools[d.ID] = d.Name
	case "session.tool.called":
		if x.called[d.ID] {
			return
		}
		x.called[d.ID] = true
		x.emit(sessions.Event{Type: sessions.EventToolCalled, Tool: x.tools[d.ID], CallID: x.scoped(d.ID), Args: d.args()})
	case "session.tool.success", "session.tool.failed":
		if x.finished[d.ID] {
			return
		}
		x.finished[d.ID] = true
		done := sessions.Event{Type: sessions.EventToolDone, Tool: x.tools[d.ID], CallID: x.scoped(d.ID), Exit: d.exit()}
		if e.Type == "session.tool.failed" {
			done.Failed, done.Text = true, clip(d.errorText(), 500)
		}
		x.emit(done)
	case "session.retry.scheduled":
		x.note(fmt.Sprintf("the model call failed (%s); attempt %d is scheduled", orDefault(clip(d.errorText(), 200), "no detail"), d.Attempt))
	case "session.compaction.ended":
		x.note("the conversation had grown long, so what came before was summarised")
	case "permission.asked":
		x.refuse(d)
	}
}

// closeSteps ends the steps whose results nobody waits for any more, so that they do not count as running.
func (x *exchange) closeSteps() {
	for _, id := range slices.Sorted(maps.Keys(x.called)) {
		if !x.finished[id] {
			x.finished[id] = true
			x.emit(sessions.Event{Type: sessions.EventToolDone, Tool: x.tools[id], CallID: x.scoped(id), Failed: true, Text: "stopped before it had a result"})
		}
	}
}

func (x *exchange) refuse(d eventData) {
	if x.refused[d.ID] {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := x.s.api.reject(ctx, x.session, d.ID, refusal); err != nil {
		x.s.log.Warn("a permission request could not be refused", permissionAttr(d.ID), logs.ErrAttr(err))
		return
	}
	x.refused[d.ID] = true
	x.note(fmt.Sprintf("refused a request to %s %s", orDefault(d.Action, "act on"), clip(strings.Join(d.Resources, ", "), 200)))
}

func (x *exchange) reply() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	msgs, err := x.s.api.recent(ctx, x.session)
	if err != nil {
		return ""
	}
	replies, _ := repliesTo(msgs, x.id)
	for _, m := range replies {
		if text := m.text(); m.Finish == "stop" && text != "" {
			return text
		}
	}
	return ""
}

func repliesTo(msgs []engineMessage, promptID string) (replies []engineMessage, found bool) {
	for _, m := range msgs {
		if m.ID == promptID {
			return replies, true
		}
		if m.Type == "assistant" {
			replies = append(replies, m)
		}
	}
	return nil, false
}

// settled asks the engine itself whether the exchange is over, for when the events that would say so were lost.
func (x *exchange) settled(ctx context.Context) (finish string, over bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if asked, err := x.s.api.pendingPermissions(ctx, x.session); err == nil {
		for _, d := range asked {
			x.refuse(d)
		}
	}
	active, err := x.s.api.active(ctx, x.session)
	if err != nil || active {
		return "", false
	}
	msgs, err := x.s.api.recent(ctx, x.session)
	if err != nil {
		return "", false
	}
	replies, found := repliesTo(msgs, x.id)
	if !found || len(replies) == 0 {
		return "", false
	}
	return replies[0].Finish, true
}
