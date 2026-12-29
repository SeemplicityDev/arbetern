package llm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
)

const (
	listTimeout  = 20 * time.Second
	checkTimeout = 30 * time.Second
	// checkDepth is how many releases of a family are tried, newest first, before the family is left out.
	checkDepth = 3
)

// Roster is a lineup whose families run on the newest release the provider serves the account.
type Roster struct {
	provider Provider
	entries  Lineup
	limits   func(id string) (context, output int)

	refreshing sync.Mutex
	state      atomic.Pointer[rosterState]

	// checks guards what the checks found: the releases that passed, and the last word logged about each other one.
	checks   sync.Mutex
	answered map[string]bool
	noted    map[string]string
}

type rosterState struct {
	lineup Lineup
	// running maps each family of the lineup to the release it runs on; a family left out has none.
	running map[string]string
	// families is what the provider lists, by family, newest release first; empty when the lineup names no family.
	families map[string][]Listing
}

// OpenRoster puts the lineup's families on the releases the provider serves; limits, which may be nil, gives a model's token limits where nothing else does.
func OpenRoster(ctx context.Context, p Provider, lineup Lineup, limits func(id string) (context, output int)) (*Roster, error) {
	r := &Roster{provider: p, entries: lineup, limits: limits, answered: map[string]bool{}, noted: map[string]string{}}
	if err := r.Refresh(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// Refresh moves each family to its newest release that runs; when it fails the roster keeps what it had.
func (r *Roster) Refresh(ctx context.Context) error {
	r.refreshing.Lock()
	defer r.refreshing.Unlock()
	next := &rosterState{running: map[string]string{}}
	if slices.ContainsFunc(r.entries, Model.floats) {
		listCtx, cancel := context.WithTimeout(ctx, listTimeout)
		listed, err := r.provider.Models(listCtx)
		cancel()
		if err != nil {
			return fmt.Errorf("listing the models %s serves: %w", r.provider.Name(), err)
		}
		next.families = byFamily(listed)
	}
	adopted := make([]*Model, len(r.entries))
	var wg sync.WaitGroup
	for i, e := range r.entries {
		if !e.floats() {
			adopted[i] = &e
			continue
		}
		wg.Go(func() { adopted[i] = r.adopt(ctx, e, next.families[e.ID]) })
	}
	wg.Wait()
	for i, m := range adopted {
		if m == nil {
			continue
		}
		if r.entries[i].floats() {
			next.running[r.entries[i].ID] = m.ID
		}
		// A family on the release another entry names is one model: it keeps the first entry's place, and a level if either has one.
		switch j := slices.IndexFunc(next.lineup, func(o Model) bool { return sameModel(o.ID, m.ID) }); {
		case j < 0:
			next.lineup = append(next.lineup, *m)
		case next.lineup[j].Level == 0 && m.Level > 0:
			next.lineup[j] = *m
		}
	}
	if err := next.lineup.covers(); err != nil {
		if why := r.leftOut(next); why != "" {
			return fmt.Errorf("%w: %s", err, why)
		}
		return err
	}
	r.report(r.state.Swap(next), next)
	return nil
}

// adopt puts a family's entry on its newest release that runs; one whose check stayed open is taken when none passes.
func (r *Roster) adopt(ctx context.Context, e Model, releases []Listing) *Model {
	var open *Model
	for _, release := range releases[:min(len(releases), checkDepth)] {
		m := e.on(release)
		if r.passed(m.ID) {
			return &m
		}
		checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
		err := check(checkCtx, r.provider, m)
		cancel()
		switch {
		case err == nil:
			r.note(m.ID, "")
			return &m
		case errors.Is(err, errRefused):
			r.note(m.ID, "is listed but does not run: "+err.Error())
		default:
			r.note(m.ID, "could not be checked: "+err.Error())
			if open == nil {
				open = &m
			}
		}
	}
	return open
}

func (r *Roster) leftOut(st *rosterState) string {
	var unlisted, refused []string
	for _, e := range r.entries {
		switch {
		case !e.floats() || st.running[e.ID] != "":
		case len(st.families[e.ID]) == 0:
			unlisted = append(unlisted, e.ID)
		default:
			refused = append(refused, e.ID)
		}
	}
	var parts []string
	if len(unlisted) > 0 {
		parts = append(parts, fmt.Sprintf("%s lists no release of %s", r.provider.Name(), strings.Join(unlisted, ", ")))
	}
	if len(refused) > 0 {
		parts = append(parts, "no listed release runs of "+strings.Join(refused, ", "))
	}
	return strings.Join(parts, "; ")
}

func (r *Roster) passed(id string) bool {
	r.checks.Lock()
	defer r.checks.Unlock()
	return r.answered[id]
}

// note records what a release's check found and logs it when that changed; an empty word is a pass.
func (r *Roster) note(id, word string) {
	r.checks.Lock()
	defer r.checks.Unlock()
	if r.answered[id] = word == ""; r.noted[id] != word {
		r.noted[id] = word
		if word != "" {
			logger.Warn("a model release did not pass its check", logs.ModelAttr(id), logs.DetailAttr(word))
		}
	}
}

func (r *Roster) report(prev, next *rosterState) {
	for _, e := range r.entries {
		if !e.floats() {
			continue
		}
		was, known := "", prev != nil
		if known {
			was = prev.running[e.ID]
		}
		now := next.running[e.ID]
		switch {
		case known && was == now:
		case now == "":
			logger.Warn("a model is left out: the provider serves no release of it that runs", logs.ModelAttr(e.ID), logs.ProviderAttr(r.provider.Name()))
		case was == "":
			logger.Info("a model runs on a release", logs.ModelAttr(e.ID), releaseAttr(now))
		default:
			logger.Info("a model moved to another release", logs.ModelAttr(e.ID), previousReleaseAttr(was), releaseAttr(now))
		}
	}
}

func byFamily(listed []Listing) map[string][]Listing {
	families := map[string][]Listing{}
	for _, l := range listed {
		if l.Family != "" {
			families[l.Family] = append(families[l.Family], l)
		}
	}
	for _, releases := range families {
		slices.SortFunc(releases, func(a, b Listing) int {
			return cmp.Or(readName(b.ID).compare(readName(a.ID)), strings.Compare(a.ID, b.ID))
		})
	}
	return families
}

// ranked prices a release the price table does not list yet as the release before it, so a new version keeps its family's place.
func (st *rosterState) ranked(cost func(id string) (float64, bool)) func(id string) (float64, bool) {
	if cost == nil {
		return nil
	}
	return func(id string) (float64, bool) {
		if c, ok := cost(id); ok {
			return c, true
		}
		releases := st.families[Family(id)]
		i := slices.IndexFunc(releases, func(l Listing) bool { return l.ID == id })
		if i < 0 {
			return 0, false
		}
		for _, older := range releases[i+1:] {
			if c, ok := cost(older.ID); ok {
				return c, true
			}
		}
		return 0, false
	}
}

func (r *Roster) sized(m Model) Model {
	if m.ID != "" && m.Context == 0 && r.limits != nil {
		m.Context, m.Output = r.limits(m.ID)
	}
	return m
}

// Lineup returns the models on offer now.
func (r *Roster) Lineup() Lineup { return slices.Clone(r.state.Load().lineup) }

// Pick returns the cheapest model that takes the work at the level; see Lineup.Pick.
func (r *Roster) Pick(work string, level int, cost func(id string) (float64, bool)) Model {
	st := r.state.Load()
	return r.sized(st.lineup.Pick(work, level, st.ranked(cost)))
}

// Find returns the model on offer a name selects; see Lineup.Find.
func (r *Roster) Find(name string) (Model, bool) {
	m, ok := r.state.Load().lineup.Find(name)
	return r.sized(m), ok
}

// Resolve returns the model a descriptor names; see Lineup.Resolve. A Claude family the lineup does not have runs on its newest listed release.
func (r *Roster) Resolve(name string) (Model, bool) {
	st := r.state.Load()
	if m, ok := st.lineup.Resolve(name); ok {
		return r.sized(m), true
	}
	named := readName(name)
	releases := st.families[named.family]
	if !named.floats() || !named.claude() || len(releases) == 0 || slices.ContainsFunc(r.entries, func(e Model) bool { return e.ID == named.family }) {
		return Model{}, false
	}
	return r.sized(Model{API: APIMessages}.on(releases[0])), true
}
