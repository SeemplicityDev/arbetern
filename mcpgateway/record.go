package mcpgateway

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"
)

// Prefix is the state prefix, with one object for each person who connected a client.
const Prefix = "gateway/"

// DaysKept is how many days of calls are kept, and how long a client is remembered after its last request.
const DaysKept = 30

const (
	maxClients = 20
	unlisted   = ""
)

// Tally counts calls by how they went.
type Tally struct {
	Calls   int64 `json:"calls"`
	Failed  int64 `json:"failed,omitempty"`
	Refused int64 `json:"refused,omitempty"` // the access policy did not allow them
}

func (t *Tally) add(o Tally) {
	t.Calls += o.Calls
	t.Failed += o.Failed
	t.Refused += o.Refused
}

// Connection is one client of a person and how much it called.
type Connection struct {
	Client
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Tally
}

// Day is the tally of one UTC day.
type Day struct {
	Day string `json:"day"`
	Tally
}

// Source is what was called of one integration, or of what arbetern itself knows.
type Source struct {
	ID string `json:"id"`
	Tally
}

// View is the clients a person connected and what they called in the last DaysKept days.
type View struct {
	Clients []Connection `json:"clients"` // the one used last first
	Days    []Day        `json:"days"`    // the days with calls, oldest first
	Sources []Source     `json:"sources"` // the one called most first
}

// Person is one person's View as administrators see it.
type Person struct {
	Person string `json:"person"`
	View
}

type seen struct {
	Version string    `json:"version,omitempty"`
	First   time.Time `json:"first"`
	Last    time.Time `json:"last"`
}

type record struct {
	Person  string                                 `json:"person"`
	Clients map[string]seen                        `json:"clients"`
	Days    map[string]map[string]map[string]Tally `json:"days,omitempty"` // by day, client and source
}

var (
	personRe = regexp.MustCompile(`^[A-Z0-9]{2,24}$`)
	keyRe    = regexp.MustCompile(`^[A-Z0-9]{2,24}\.json$`)
)

func docKey(person string) string { return person + ".json" }

func dayOf(at time.Time) string { return at.UTC().Format(time.DateOnly) }

func newRecord(person string) *record {
	return &record{Person: person, Clients: map[string]seen{}, Days: map[string]map[string]map[string]Tally{}}
}

func (r *record) check() error {
	if !personRe.MatchString(r.Person) {
		return fmt.Errorf("the clients of %q: not a valid record", r.Person)
	}
	return nil
}

func (r *record) see(c Client, first, last time.Time) {
	s, known := r.Clients[c.Name]
	if !known || first.Before(s.First) {
		s.First = first
	}
	if !last.Before(s.Last) {
		s.Version, s.Last = c.Version, last
	}
	r.Clients[c.Name] = s
}

func (r *record) count(day, client, source string, t Tally) {
	clients := r.Days[day]
	if clients == nil {
		clients = map[string]map[string]Tally{}
		r.Days[day] = clients
	}
	if clients[client] == nil {
		clients[client] = map[string]Tally{}
	}
	sum := clients[client][source]
	sum.add(t)
	clients[client][source] = sum
}

func (r *record) eachCount(fn func(day, client, source string, t Tally)) {
	for day, clients := range r.Days {
		for client, sources := range clients {
			for source, t := range sources {
				fn(day, client, source, t)
			}
		}
	}
}

func (r *record) add(o *record) {
	for name, s := range o.Clients {
		r.see(Client{Name: name, Version: s.Version}, s.First, s.Last)
	}
	o.eachCount(r.count)
}

func (r *record) lastSeen() time.Time {
	var last time.Time
	for _, s := range r.Clients {
		if s.Last.After(last) {
			last = s.Last
		}
	}
	return last
}

func (r *record) forgetOld(now time.Time) {
	oldest := dayOf(now.AddDate(0, 0, 1-DaysKept))
	maps.DeleteFunc(r.Days, func(day string, _ map[string]map[string]Tally) bool { return day < oldest })
	maps.DeleteFunc(r.Clients, func(_ string, s seen) bool { return dayOf(s.Last) < oldest })
	if len(r.Clients) > maxClients {
		names := slices.SortedFunc(maps.Keys(r.Clients), func(a, b string) int { return r.Clients[b].Last.Compare(r.Clients[a].Last) })
		for _, name := range names[maxClients:] {
			delete(r.Clients, name)
		}
	}
	// A client may call itself something else every time: what it called stays in the sums, its names do not.
	for day, clients := range r.Days {
		for name, sources := range clients {
			if _, listed := r.Clients[name]; listed || name == unlisted {
				continue
			}
			delete(clients, name)
			for source, t := range sources {
				r.count(day, unlisted, source, t)
			}
		}
	}
}

func (r *record) view() View {
	days, sources, clients := map[string]Tally{}, map[string]Tally{}, map[string]Tally{}
	tally := func(m map[string]Tally, key string, t Tally) {
		sum := m[key]
		sum.add(t)
		m[key] = sum
	}
	r.eachCount(func(day, client, source string, t Tally) {
		tally(days, day, t)
		tally(clients, client, t)
		tally(sources, source, t)
	})
	v := View{Clients: []Connection{}, Days: []Day{}, Sources: []Source{}}
	for name, s := range r.Clients {
		v.Clients = append(v.Clients, Connection{Client: Client{Name: name, Version: s.Version}, FirstSeen: s.First, LastSeen: s.Last, Tally: clients[name]})
	}
	slices.SortFunc(v.Clients, func(a, b Connection) int { return cmp.Or(b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.Name, b.Name)) })
	for _, day := range slices.Sorted(maps.Keys(days)) {
		v.Days = append(v.Days, Day{Day: day, Tally: days[day]})
	}
	for id, t := range sources {
		v.Sources = append(v.Sources, Source{ID: id, Tally: t})
	}
	slices.SortFunc(v.Sources, func(a, b Source) int { return cmp.Or(cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.ID, b.ID)) })
	return v
}
