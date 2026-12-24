package live

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/sessions"
)

// Presence states a client reports.
const (
	PresenceHere     = "here"
	PresenceAway     = "away"
	PresenceDrafting = "drafting"
)

// Kinds of client.
const (
	ClientBrowser = "browser"
	ClientDesktop = "desktop"
)

const maxEventsPerFrame = 200

var (
	// ErrFull is returned when a session already has MaxViewers streams on this replica, or the person four of them.
	ErrFull = errors.New("live: the session has too many viewers")

	errClosed  = errors.New("live: rooms are closed")
	errDropped = errors.New("live: the viewer fell behind and was dropped")
	errNoView  = errors.New("live: a viewer needs a View")
)

// Sessions is what a room reads sessions through.
type Sessions interface {
	Get(ctx context.Context, id string) (*sessions.Session, error)
	Events(ctx context.Context, id string, after int64) ([]sessions.Event, error)
	Pending(ctx context.Context, id string) ([]sessions.Confirmation, error)
	Changed(id string) <-chan struct{}
}

// Presence is one person's connection to a session.
type Presence struct {
	ID     string    `json:"id"`
	Name   string    `json:"name,omitempty"`
	Client string    `json:"client"`
	State  string    `json:"state"`
	Since  time.Time `json:"since"`
	SeenAt time.Time `json:"seen_at"`
}

// Viewer is one stream's person and how the session is shown to them; the callbacks must not change what they are given.
type Viewer struct {
	Person  access.Principal
	Client  string
	After   int64
	Allowed func(ctx context.Context, s *sessions.Session) bool
	View    func(s *sessions.Session) any
	Roster  func(s *sessions.Session, people []Presence, pending []sessions.Confirmation) any
}

// Config tunes rooms and inbox streams; zero values take the defaults.
type Config struct {
	MaxViewers int           // per session on this replica, default 32
	Lifetime   time.Duration // default 5m
	Busy, Idle time.Duration // check cadence while a turn runs / otherwise, default 1s / 3s
	Ping       time.Duration // default 20s
	Instance   string        // this replica's name in presence objects, default store.InstanceID()
	// Stop, when closed, ends inbox streams with a restart bye.
	Stop <-chan struct{}

	recheck  time.Duration // how often every viewer's access is checked again
	drafting time.Duration // how long drafting lasts without renewal
	beat     time.Duration // how often an unchanged presence object is rewritten
	peers    time.Duration // least time between reads of other replicas' presence
	stale    time.Duration // age past which another replica's presence is ignored
	linger   time.Duration // how long a viewer sent away by Lifetime stays present, for its reconnect
	gap      time.Duration // least time between two reads of a session record
	inbox    time.Duration // inbox check cadence without a local wake
	queue    int           // frames a viewer may fall behind before it is dropped
	mine     int           // streams one person may hold on a session on this replica
}

func (c Config) withDefaults() Config {
	pick := func(d *time.Duration, def time.Duration) {
		if *d <= 0 {
			*d = def
		}
	}
	if c.MaxViewers <= 0 {
		c.MaxViewers = 32
	}
	if c.queue <= 0 {
		c.queue = 64
	}
	if c.mine <= 0 {
		c.mine = 4
	}
	if c.Instance == "" {
		c.Instance = store.InstanceID()
	}
	pick(&c.Lifetime, 5*time.Minute)
	pick(&c.Busy, time.Second)
	pick(&c.Idle, 3*time.Second)
	pick(&c.Ping, 20*time.Second)
	pick(&c.recheck, 30*time.Second)
	pick(&c.drafting, 8*time.Second)
	pick(&c.beat, 10*time.Second)
	pick(&c.peers, 5*time.Second)
	pick(&c.stale, 30*time.Second)
	pick(&c.linger, 3*time.Second)
	pick(&c.gap, 150*time.Millisecond)
	pick(&c.inbox, 5*time.Second)
	return c
}

type item struct {
	frame  Frame
	events []sessions.Event
	bye    bool
}

type viewer struct {
	Viewer
	st    *Stream
	queue chan item
	gone  chan struct{}

	// Guarded by Rooms.mu.
	state   string
	since   time.Time
	until   time.Time
	parting bool

	// Owned by the room loop.
	present   Presence
	cursor    int64
	checked   bool
	confirmed bool
	view      []byte
	roster    []byte
}

func (v *viewer) write(it item) error {
	if it.events == nil {
		return v.st.Send(it.frame)
	}
	for chunk := range slices.Chunk(it.events, maxEventsPerFrame) {
		f := Frame{
			Event: eventEvents,
			ID:    strconv.FormatInt(chunk[len(chunk)-1].Seq, 10),
			Data:  map[string][]sessions.Event{"events": chunk},
		}
		if err := v.st.Send(f); err != nil {
			return err
		}
	}
	return nil
}

// Rooms holds this replica's session streams, one room per session with viewers.
type Rooms struct {
	s      Sessions
	b      *store.Backend
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	rooms  map[string]*room
	closed bool
}

// NewRooms returns the rooms over a session source; presence is shared between replicas through b.
func NewRooms(s Sessions, b *store.Backend, cfg Config) *Rooms {
	ctx, cancel := context.WithCancel(context.Background())
	return &Rooms{s: s, b: b, cfg: cfg.withDefaults(), ctx: ctx, cancel: cancel, rooms: map[string]*room{}}
}

// Serve streams a session to one viewer until the request ends, the viewer is sent away or it falls too far behind.
func (r *Rooms) Serve(ctx context.Context, st *Stream, session string, v Viewer) error {
	if v.View == nil {
		return errNoView
	}
	vw, rm, err := r.join(st, session, v)
	if errors.Is(err, errClosed) {
		return st.Send(Bye(ByeRestart))
	}
	if err != nil {
		return err
	}
	parting := false
	defer func() { r.leave(rm, vw, parting) }()

	lifetime := time.NewTimer(r.cfg.Lifetime)
	defer lifetime.Stop()
	ping := time.NewTicker(r.cfg.Ping)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-vw.gone:
			return errDropped
		case <-lifetime.C:
			parting = true
			return st.Send(Bye(ByeLifetime))
		case <-ping.C:
			if err := st.Ping(); err != nil {
				return err
			}
		case it := <-vw.queue:
			if err := vw.write(it); err != nil {
				return err
			}
			if it.bye {
				return nil
			}
		}
	}
}

func (r *Rooms) join(st *Stream, session string, v Viewer) (*viewer, *room, error) {
	if v.Client != ClientDesktop {
		v.Client = ClientBrowser
	}
	now := time.Now()
	vw := &viewer{
		Viewer: v,
		st:     st,
		queue:  make(chan item, r.cfg.queue),
		gone:   make(chan struct{}),
		state:  PresenceHere,
		since:  now,
		cursor: max(v.After, 0),
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, errClosed
	}
	rm := r.rooms[session]
	if rm == nil {
		rm = &room{r: r, id: session, viewers: map[*viewer]struct{}{}, nudge: make(chan struct{}, 1)}
		r.rooms[session] = rm
		r.wg.Add(1)
		safego.Go("live room", func() {
			defer r.wg.Done()
			rm.loop()
		})
	}
	connected, mine := 0, 0
	var earlier *viewer
	for o := range rm.viewers {
		switch {
		case !o.parting:
			connected++
			if o.Person.ID == v.Person.ID {
				mine++
			}
		case o.Person.ID == v.Person.ID && o.Client == v.Client:
			earlier = o
		}
	}
	if connected >= r.cfg.MaxViewers || mine >= r.cfg.mine {
		return nil, nil, ErrFull
	}
	if earlier != nil {
		vw.state, vw.since = earlier.state, earlier.since
		delete(rm.viewers, earlier)
	}
	rm.viewers[vw] = struct{}{}
	rm.poke()
	return vw, rm, nil
}

func (r *Rooms) leave(rm *room, vw *viewer, parting bool) {
	r.mu.Lock()
	if _, ok := rm.viewers[vw]; ok {
		if parting {
			vw.parting, vw.until = true, time.Now().Add(r.cfg.linger)
			if vw.state == PresenceDrafting {
				vw.state = PresenceHere
			}
		} else {
			delete(rm.viewers, vw)
		}
	}
	r.mu.Unlock()
	rm.poke()
}

// SetPresence changes the state of a person's streams on a session; false when they have none on this replica.
func (r *Rooms) SetPresence(session string, who access.Principal, client, state string) bool {
	switch state {
	case PresenceHere, PresenceAway, PresenceDrafting:
	default:
		return false
	}
	r.mu.Lock()
	rm := r.rooms[session]
	if rm == nil {
		r.mu.Unlock()
		return false
	}
	now := time.Now()
	apply := func(sameClient bool) (found bool) {
		for v := range rm.viewers {
			if v.parting || v.Person.ID != who.ID || (sameClient && v.Client != client) {
				continue
			}
			if v.state != state {
				v.state, v.since = state, now
			}
			if state == PresenceDrafting {
				v.until = now.Add(r.cfg.drafting)
			}
			found = true
		}
		return found
	}
	found := apply(true) || apply(false)
	r.mu.Unlock()
	if found {
		rm.poke()
	}
	return found
}

// Nudge makes a session's room look at the session now instead of at its next check.
func (r *Rooms) Nudge(session string) {
	r.mu.Lock()
	rm := r.rooms[session]
	r.mu.Unlock()
	if rm != nil {
		rm.poke()
	}
}

// Close sends every viewer away with a restart bye and stops all rooms.
func (r *Rooms) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.cancel()
	r.wg.Wait()
}
