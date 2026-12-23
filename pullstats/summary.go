package pullstats

import (
	"cmp"
	"slices"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/internal/stats"
	"github.com/justmike1/arbetern/internal/window"
)

const (
	// maxPoints leaves each point of the trend room for two bars.
	maxPoints = 31
	maxListed = 100
)

// mergeBounds are the inclusive upper bounds, in hours, of the merge time distribution.
var mergeBounds = []float64{1, 4, 24, 72, 168}

// Figures counts what happened to pull requests over a window.
type Figures struct {
	Opened int `json:"opened"`
	Merged int `json:"merged"`
	// Closed counts the ones closed without a merge.
	Closed int `json:"closed"`
	// Open counts the ones still open when the window ends, whenever they were opened.
	Open int `json:"open"`
	// Additions and Deletions are the lines of the merged ones.
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
	// MergeRate is the merged share, from 0 to 1, of those merged or closed.
	MergeRate        float64 `json:"merge_rate"`
	MedianMergeHours float64 `json:"median_merge_hours"`
}

func (f Figures) idle() bool { return f.Opened+f.Merged+f.Closed == 0 }

// TrendRow is the figures of one point of the trend.
type TrendRow struct {
	window.Point
	Figures
}

// Row is the figures of one person, automation, repository or entry path.
type Row struct {
	Key string `json:"key"`
	// Label and Origin say who or what a person's or an automation's row is.
	Label  string         `json:"label,omitempty"`
	Origin *github.Origin `json:"origin,omitempty"`
	Figures
}

// Spread is how long the merged ones took, counted by upper bound in hours; the last bucket has none.
type Spread struct {
	Count   int       `json:"count"`
	Bounds  []float64 `json:"bounds"`
	Buckets []int     `json:"buckets"`
}

// SyncInfo says how far the ledger follows GitHub.
type SyncInfo struct {
	SyncedAt     time.Time `json:"synced_at,omitzero"`
	EveryMinutes int       `json:"every_minutes"`
	// Error is why the last sync failed, while it is newer than the last complete one.
	Error string `json:"error,omitempty"`
}

// Summary is the aggregated view served to the UI for a trailing window.
type Summary struct {
	Days   int      `json:"days"`
	Since  string   `json:"since"`
	Sync   SyncInfo `json:"sync"`
	Totals Figures  `json:"totals"`
	// Previous is the window of the same length before this one, where the ledger covers all of it.
	Previous     *Figures   `json:"previous,omitempty"`
	Trend        []TrendRow `json:"trend"`
	MergeTime    Spread     `json:"merge_time"`
	ByUser       []Row      `json:"by_user"`
	ByAutomation []Row      `json:"by_automation"`
	ByRepo       []Row      `json:"by_repo"`
	BySource     []Row      `json:"by_source"`
	// Pulls are the newest of the Active pull requests that were opened, merged or closed in the window.
	Pulls  []github.AuthoredPR `json:"pulls"`
	Active int                 `json:"active"`
}

type entry struct {
	*github.AuthoredPR
	opened, ended string // days; ended is empty while it is open
}

func (e entry) openAtEnd(w window.Window) bool {
	if w.Until == "" {
		return e.ended == ""
	}
	return e.opened < w.Until && (e.ended == "" || e.ended >= w.Until)
}

func (e entry) at() time.Time {
	if e.ended != "" {
		return e.ClosedAt
	}
	return e.CreatedAt
}

func (s *Store) entries() []entry {
	var out []entry
	s.docs.Range(func(_ string, m *month) {
		for _, pr := range m.Pulls {
			e := entry{AuthoredPR: pr, opened: window.Day(pr.CreatedAt)}
			if !pr.ClosedAt.IsZero() {
				e.ended = window.Day(pr.ClosedAt)
			}
			out = append(out, e)
		}
	})
	slices.SortFunc(out, func(a, b entry) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.URL, b.URL))
	})
	return out
}

func figures(prs []entry, w window.Window) (f Figures, hours []float64) {
	for _, pr := range prs {
		if w.Has(pr.opened) {
			f.Opened++
		}
		switch {
		case pr.ended == "" || !w.Has(pr.ended):
		case pr.MergedAt.IsZero():
			f.Closed++
		default:
			f.Merged++
			f.Additions += pr.Additions
			f.Deletions += pr.Deletions
			hours = append(hours, pr.MergedAt.Sub(pr.CreatedAt).Hours())
		}
		if pr.openAtEnd(w) {
			f.Open++
		}
	}
	f.MergeRate = stats.Ratio(f.Merged, f.Merged+f.Closed)
	f.MedianMergeHours = stats.Median(hours)
	return f, hours
}

// Summarize aggregates the trailing days (UTC) into a single view; 0 or less is the whole ledger.
func (s *Store) Summarize(days int) Summary {
	now := time.Now()
	w := window.Last(days, now)
	prs := s.entries()
	out := Summary{Days: days, Since: w.Since, Sync: s.syncInfo(), Trend: []TrendRow{}, Pulls: []github.AuthoredPR{}}

	var hours []float64
	out.Totals, hours = figures(prs, w)
	out.MergeTime = spread(hours)
	first := ""
	if len(prs) > 0 {
		first = prs[0].opened
	}
	if before := (window.Window{Since: window.Last(2*days, now).Since, Until: w.Since}); days > 0 && first != "" && first <= before.Since {
		f, _ := figures(prs, before)
		out.Previous = &f
	}
	points := w.Points(first, now, maxPoints)
	for i, p := range points {
		span := window.Window{Since: p.Key}
		if i+1 < len(points) {
			span.Until = points[i+1].Key
		}
		f, _ := figures(prs, span)
		out.Trend = append(out.Trend, TrendRow{Point: p, Figures: f})
	}

	named := s.namer()
	out.ByUser = rows(prs, w, named, func(pr entry) string {
		if pr.Origin == nil || pr.Origin.Kind != github.OriginUser {
			return ""
		}
		return cmp.Or(pr.Origin.ID, pr.Origin.Name)
	})
	out.ByAutomation = rows(prs, w, named, func(pr entry) string {
		if pr.Origin == nil || pr.Origin.Kind == github.OriginUser {
			return ""
		}
		return string(pr.Origin.Kind) + "/" + pr.Label + "/" + pr.Origin.ID
	})
	out.ByRepo = rows(prs, w, nil, func(pr entry) string { return pr.Repo })
	out.BySource = rows(prs, w, nil, func(pr entry) string { return cmp.Or(string(pr.Source), "(unknown)") })

	active := slices.DeleteFunc(prs, func(pr entry) bool { return !w.Has(pr.opened) && (pr.ended == "" || !w.Has(pr.ended)) })
	slices.SortStableFunc(active, func(a, b entry) int { return b.at().Compare(a.at()) })
	out.Active = len(active)
	for _, pr := range active[:min(len(active), maxListed)] {
		listed := *pr.AuthoredPR
		listed.Origin = named(pr)
		out.Pulls = append(out.Pulls, listed)
	}
	return out
}

func (s *Store) syncInfo() SyncInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return SyncInfo{SyncedAt: s.state.SyncedAt, EveryMinutes: int(s.every / time.Minute), Error: s.state.Error}
}

func (s *Store) namer() func(entry) *github.Origin {
	s.mu.RLock()
	resolve := s.resolve
	s.mu.RUnlock()
	type key struct {
		origin github.Origin
		label  string
	}
	known := map[key]*github.Origin{}
	return func(pr entry) *github.Origin {
		if pr.Origin == nil || resolve == nil {
			return pr.Origin
		}
		k := key{*pr.Origin, pr.Label}
		if known[k] == nil {
			o := *pr.Origin
			o.Name = resolve(pr.AutomatedPR)
			known[k] = &o
		}
		return known[k]
	}
}

func rows(prs []entry, w window.Window, named func(entry) *github.Origin, keyOf func(entry) string) []Row {
	groups := map[string][]entry{}
	for _, pr := range prs {
		if k := keyOf(pr); k != "" {
			groups[k] = append(groups[k], pr)
		}
	}
	out := []Row{}
	for k, group := range groups {
		f, _ := figures(group, w)
		if f.idle() {
			continue
		}
		row := Row{Key: k, Figures: f}
		if named != nil {
			newest := group[len(group)-1]
			row.Label, row.Origin = newest.Label, named(newest)
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b Row) int {
		return cmp.Or(cmp.Compare(b.Opened, a.Opened), cmp.Compare(b.Merged, a.Merged), cmp.Compare(a.Key, b.Key))
	})
	return out
}

func spread(hours []float64) Spread {
	out := Spread{Count: len(hours), Bounds: mergeBounds, Buckets: make([]int, len(mergeBounds)+1)}
	for _, h := range hours {
		i, _ := slices.BinarySearch(mergeBounds, h)
		out.Buckets[i]++
	}
	return out
}
