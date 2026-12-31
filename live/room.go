package live

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/sessions"
)

const (
	stepTimeout  = 15 * time.Second
	clearTimeout = 5 * time.Second
	// Another replica's presence object this many times older than stale was left by a replica that is gone.
	sweepAfter = 10
)

type presenceDoc struct {
	Instance string     `json:"instance"`
	People   []Presence `json:"people"`
}

func presencePrefix(session string) string { return sessions.Prefix + session + "/presence/" }

type room struct {
	r       *Rooms
	id      string
	viewers map[*viewer]struct{} // guarded by Rooms.mu
	nudge   chan struct{}

	// Everything below is owned by the loop.
	open, busy bool
	next       time.Time
	failures   int

	decides   []byte
	checkedAt time.Time

	pending    []sessions.Confirmation
	pendingIDs string

	wrote    []byte
	wroteAt  time.Time
	wroteTag string
	peers    []Presence
	peersAt  time.Time
	peersOK  time.Time
}

func (rm *room) poke() {
	select {
	case rm.nudge <- struct{}{}:
	default:
	}
}

func (rm *room) loop() {
	r := rm.r
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		if r.ctx.Err() != nil {
			rm.shutdown()
			return
		}
		// Taken before the read, so a change that lands during it still wakes the wait below.
		var changed <-chan struct{}
		if rm.open {
			changed = r.s.Changed(rm.id)
		}
		began := time.Now()
		alive := true
		safego.Run("live room", func() { alive = rm.step(began) })
		if !alive {
			return
		}

		wait := r.cfg.Idle
		if rm.busy {
			wait = r.cfg.Busy
		}
		if rm.open && changed == nil {
			wait = r.cfg.gap
		}
		if !rm.next.IsZero() {
			wait = min(wait, max(time.Until(rm.next), 0))
		}
		timer.Reset(wait)
		select {
		case <-r.ctx.Done():
			continue
		case <-timer.C:
			continue
		case <-changed:
		case <-rm.nudge:
		}
		if rest := r.cfg.gap - time.Since(began); rest > 0 {
			timer.Reset(rest)
			select {
			case <-r.ctx.Done():
			case <-timer.C:
			}
		}
	}
}

func (rm *room) step(now time.Time) (alive bool) {
	r := rm.r
	viewers, parted, empty := rm.snapshot(now)
	if empty {
		rm.clearPresence()
		return false
	}

	ctx, cancel := context.WithTimeout(r.ctx, stepTimeout)
	defer cancel()
	s, err := r.s.Get(ctx, rm.id)
	if errors.Is(err, sessions.ErrNotFound) {
		for _, v := range viewers {
			rm.bye(v, ByeEnded)
		}
		return true
	}
	if err != nil {
		rm.fail("read the session", err)
		return true
	}
	rm.failures = 0
	rm.open = s.State.Open()
	rm.busy = s.Turn != nil || s.State == sessions.Starting

	viewers = rm.admit(ctx, s, viewers, now)

	low := int64(math.MaxInt64)
	for _, v := range viewers {
		low = min(low, v.cursor)
	}
	var events []sessions.Event
	read := false
	if s.Events > low {
		if events, err = r.s.Events(ctx, rm.id, low); err != nil {
			rm.fail("read events", err)
			events = nil
		} else {
			read = true
			// Events are stored before the record counts them; ones it does not count yet wait for a step whose access check saw them.
			events = slices.DeleteFunc(ordered(events), func(e sessions.Event) bool { return e.Seq > s.Events })
		}
	}

	confirmations := rm.confirmations(ctx, s)
	resend := confirmations != nil

	local := make([]Presence, 0, len(viewers)+len(parted))
	for _, v := range viewers {
		local = append(local, v.present)
	}
	local = strongest(append(local, parted...), func(p Presence) string { return p.ID + "\x00" + p.Client })
	rm.writePresence(ctx, local, now)
	rm.readPeers(ctx, now)
	people := strongest(slices.Concat(local, rm.peers), func(p Presence) string { return p.ID })

	for _, v := range viewers {
		if !rm.sendView(v, s) || !rm.sendEvents(v, events) {
			continue
		}
		if resend || !v.confirmed {
			if confirmations == nil {
				confirmations = rm.confirmationsData()
			}
			if !rm.push(v, item{frame: Frame{Event: eventConfirmations, Data: confirmations}}) {
				continue
			}
			v.confirmed = true
		}
		if !rm.sendRoster(v, s, people) {
			continue
		}
		if !rm.open && (read || v.cursor >= s.Events) {
			rm.bye(v, ByeEnded)
		}
	}
	return true
}

// snapshot settles who is connected: it lets drafting and lingering run out, and removes the room when nobody is left.
func (rm *room) snapshot(now time.Time) (viewers []*viewer, parted []Presence, empty bool) {
	r := rm.r
	r.mu.Lock()
	defer r.mu.Unlock()
	rm.next = time.Time{}
	for v := range rm.viewers {
		if v.parting && !now.Before(v.until) {
			delete(rm.viewers, v)
			continue
		}
		if !v.parting && v.state == PresenceDrafting && !now.Before(v.until) {
			v.state, v.since = PresenceHere, now
		}
		if (v.parting || v.state == PresenceDrafting) && (rm.next.IsZero() || v.until.Before(rm.next)) {
			rm.next = v.until
		}
		p := Presence{ID: v.Person.ID, Name: v.Person.Name, Client: v.Client, State: v.state, Since: v.since.UTC()}
		if v.parting {
			parted = append(parted, p)
			continue
		}
		v.present = p
		viewers = append(viewers, v)
	}
	if len(rm.viewers) == 0 {
		if r.rooms[rm.id] == rm {
			delete(r.rooms, rm.id)
		}
		return nil, nil, true
	}
	return viewers, parted, false
}

func (rm *room) admit(ctx context.Context, s *sessions.Session, viewers []*viewer, now time.Time) []*viewer {
	decides, _ := json.Marshal([]any{s.Opener.ID, s.Share, s.Used, s.Shown})
	all := !bytes.Equal(decides, rm.decides) || now.Sub(rm.checkedAt) >= rm.r.cfg.recheck
	if all {
		rm.decides, rm.checkedAt = decides, now
	}
	return slices.DeleteFunc(viewers, func(v *viewer) bool {
		if (all || !v.checked) && v.Allowed != nil && !v.Allowed(ctx, s) {
			rm.bye(v, ByeAccess)
			return true
		}
		v.checked = true
		return false
	})
}

// confirmations refreshes the pending set and returns the frame data when the set changed, else nil.
func (rm *room) confirmations(ctx context.Context, s *sessions.Session) json.RawMessage {
	var pending []sessions.Confirmation
	if s.Turn != nil && rm.open {
		var err error
		if pending, err = rm.r.s.Pending(ctx, rm.id); err != nil {
			rm.fail("list confirmations", err)
			return nil
		}
	}
	ids := make([]string, len(pending))
	for i, q := range pending {
		ids[i] = q.ID
	}
	slices.Sort(ids)
	joined := strings.Join(ids, ",")
	changed := joined != rm.pendingIDs
	rm.pending, rm.pendingIDs = pending, joined
	if !changed {
		return nil
	}
	return rm.confirmationsData()
}

func (rm *room) confirmationsData() json.RawMessage {
	data, _ := json.Marshal(map[string][]sessions.Confirmation{"confirmations": append([]sessions.Confirmation{}, rm.pending...)})
	return data
}

func (rm *room) sendView(v *viewer, s *sessions.Session) bool {
	data, err := json.Marshal(v.View(s))
	if err != nil {
		rm.fail("encode the session", err)
		return true
	}
	if bytes.Equal(data, v.view) {
		return true
	}
	v.view = data
	return rm.push(v, item{frame: Frame{Event: eventSession, Data: json.RawMessage(data)}})
}

func (rm *room) sendEvents(v *viewer, events []sessions.Event) bool {
	i, _ := slices.BinarySearchFunc(events, v.cursor+1, func(e sessions.Event, seq int64) int { return cmp.Compare(e.Seq, seq) })
	if i >= len(events) {
		return true
	}
	v.cursor = events[len(events)-1].Seq
	return rm.push(v, item{events: events[i:]})
}

func (rm *room) sendRoster(v *viewer, s *sessions.Session, people []Presence) bool {
	var roster any
	if v.Roster == nil {
		roster = plainRoster(people)
	} else {
		roster = v.Roster(s, slices.Clone(people), slices.Clone(rm.pending))
	}
	data, err := json.Marshal(roster)
	if err != nil {
		rm.fail("encode the roster", err)
		return true
	}
	if bytes.Equal(data, v.roster) {
		return true
	}
	v.roster = data
	return rm.push(v, item{frame: Frame{Event: eventPresence, Data: json.RawMessage(data)}})
}

// push queues an item without waiting; a viewer whose queue is full is dropped.
func (rm *room) push(v *viewer, it item) bool {
	select {
	case v.queue <- it:
		return true
	default:
	}
	rm.remove(v)
	close(v.gone)
	v.st.abort()
	logger.Warn("a viewer that fell behind was dropped", logs.SessionAttr(rm.id), logs.PrincipalAttr(v.Person.ID), viewerClientAttr(v.Client))
	return false
}

func (rm *room) bye(v *viewer, reason string) {
	if rm.push(v, item{frame: Bye(reason), bye: true}) {
		rm.remove(v)
		rm.poke()
	}
}

func (rm *room) remove(v *viewer) {
	rm.r.mu.Lock()
	delete(rm.viewers, v)
	rm.r.mu.Unlock()
}

func (rm *room) shutdown() {
	r := rm.r
	r.mu.Lock()
	viewers := slices.DeleteFunc(slices.Collect(maps.Keys(rm.viewers)), func(v *viewer) bool { return v.parting })
	if r.rooms[rm.id] == rm {
		delete(r.rooms, rm.id)
	}
	r.mu.Unlock()
	for _, v := range viewers {
		rm.bye(v, ByeRestart)
	}
	rm.clearPresence()
}

func (rm *room) fail(what string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	rm.failures++
	if rm.failures == 1 || rm.failures%30 == 0 {
		logger.Warn("a step of a live stream failed", logs.SessionAttr(rm.id), logs.OperationAttr(what), logs.ErrAttr(err), logs.FailuresAttr(rm.failures))
	}
}

func (rm *room) presenceKey() string {
	return presencePrefix(rm.id) + rm.r.cfg.Instance + ".json"
}

// writePresence stores who is connected here when that changed or the beat is due, and stamps the people with the write time.
func (rm *room) writePresence(ctx context.Context, local []Presence, now time.Time) {
	r := rm.r
	if r.b == nil {
		return
	}
	same, _ := json.Marshal(local)
	if !bytes.Equal(same, rm.wrote) || now.Sub(rm.wroteAt) >= r.cfg.beat {
		doc := presenceDoc{Instance: r.cfg.Instance, People: slices.Clone(local)}
		for i := range doc.People {
			doc.People[i].SeenAt = now.UTC()
		}
		tag, err := store.PutJSON(ctx, r.b, rm.presenceKey(), doc, store.Condition{})
		if err != nil {
			rm.fail("write presence", err)
		} else {
			rm.wrote, rm.wroteAt, rm.wroteTag = same, now, tag
		}
	}
	for i := range local {
		local[i].SeenAt = rm.wroteAt.UTC()
	}
}

func (rm *room) readPeers(ctx context.Context, now time.Time) {
	r := rm.r
	if r.b == nil || now.Sub(rm.peersAt) < r.cfg.peers {
		return
	}
	rm.peersAt = now
	objects, err := r.b.List(ctx, presencePrefix(rm.id))
	if err != nil {
		rm.fail("list presence", err)
		if now.Sub(rm.peersOK) > r.cfg.stale {
			rm.peers = nil
		}
		return
	}
	own := rm.presenceKey()
	var peers []Presence
	for _, o := range objects {
		if o.Key == own {
			continue
		}
		if age := now.Sub(o.LastModified); age > r.cfg.stale {
			if age > sweepAfter*r.cfg.stale {
				_ = r.b.Delete(ctx, o.Key, o.ETag)
			}
			continue
		}
		doc, _, err := store.GetJSON[presenceDoc](ctx, r.b, o.Key)
		if err != nil {
			continue
		}
		peers = append(peers, doc.People...)
	}
	rm.peers, rm.peersOK = peers, now
}

// clearPresence deletes this replica's object unless a newer room for the same session has written it since.
func (rm *room) clearPresence() {
	r := rm.r
	if r.b == nil || rm.wroteTag == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), clearTimeout)
	defer cancel()
	if err := r.b.Delete(ctx, rm.presenceKey(), rm.wroteTag); err != nil && !errors.Is(err, store.ErrConflict) {
		logger.Warn("presence not deleted", logs.SessionAttr(rm.id), logs.ErrAttr(err))
	}
	rm.wroteTag = ""
}

func plainRoster(people []Presence) any {
	type row struct {
		ID     string    `json:"id"`
		Name   string    `json:"name,omitempty"`
		Client string    `json:"client"`
		State  string    `json:"state"`
		Since  time.Time `json:"since"`
	}
	rows := make([]row, len(people))
	for i, p := range people {
		rows[i] = row{ID: p.ID, Name: p.Name, Client: p.Client, State: p.State, Since: p.Since}
	}
	return map[string][]row{"people": rows}
}

func ordered(events []sessions.Event) []sessions.Event {
	bySeq := func(a, b sessions.Event) int { return cmp.Compare(a.Seq, b.Seq) }
	if !slices.IsSortedFunc(events, bySeq) {
		slices.SortStableFunc(events, bySeq)
	}
	return slices.CompactFunc(events, func(a, b sessions.Event) bool { return a.Seq == b.Seq })
}

var (
	stateRank  = map[string]int{PresenceAway: 1, PresenceHere: 2, PresenceDrafting: 3}
	clientRank = map[string]int{ClientBrowser: 1, ClientDesktop: 2}
)

// strongest keeps one entry per key (drafting over here over away, desktop over browser, then the newest) and lists the newest first.
func strongest(people []Presence, key func(Presence) string) []Presence {
	best := map[string]Presence{}
	for _, p := range people {
		k := key(p)
		cur, ok := best[k]
		if !ok || cmp.Or(
			cmp.Compare(stateRank[p.State], stateRank[cur.State]),
			cmp.Compare(clientRank[p.Client], clientRank[cur.Client]),
			p.Since.Compare(cur.Since),
		) > 0 {
			best[k] = p
		}
	}
	out := make([]Presence, 0, len(best))
	for _, p := range best {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Presence) int {
		return cmp.Or(b.Since.Compare(a.Since), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Client, b.Client))
	})
	return out
}
