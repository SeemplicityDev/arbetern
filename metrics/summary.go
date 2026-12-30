package metrics

import (
	"cmp"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/justmike1/arbetern/internal/window"
)

// TurnRow is one dimension's turn rollup, reduced for display.
type TurnRow struct {
	Key           string     `json:"key"`
	Latency       StatView   `json:"latency"`
	FirstResponse StatView   `json:"first_response"`
	AvgRounds     float64    `json:"avg_rounds"`
	AvgToolCalls  float64    `json:"avg_tool_calls"`
	ModelPct      float64    `json:"model_pct"`
	ToolPct       float64    `json:"tool_pct"`
	TokensPerSec  float64    `json:"tokens_per_sec"`
	Outcomes      []CountRow `json:"outcomes,omitempty"`
}

// CallRow is one model's provider round-trip rollup.
type CallRow struct {
	Key         string   `json:"key"`
	Latency     StatView `json:"latency"`
	Attempts    int64    `json:"attempts"`
	Retried     int64    `json:"retried"`
	RetryPct    float64  `json:"retry_pct"`
	RateLimited int64    `json:"rate_limited"`
	// The fields below are set for a backend that reports them, such as the planner.
	Unsent   int64            `json:"unsent,omitempty"`
	Read     int64            `json:"read,omitempty"`
	Cached   int64            `json:"cached,omitempty"`
	Wrote    int64            `json:"wrote,omitempty"`
	Outcomes map[string]int64 `json:"outcomes,omitempty"`
}

// ToolRow is one tool's latency rollup.
type ToolRow struct {
	Key     string   `json:"key"`
	Latency StatView `json:"latency"`
}

// CountRow is a plain labelled count.
type CountRow struct {
	Key   string  `json:"key"`
	Count int64   `json:"count"`
	Pct   float64 `json:"pct"`
}

// TrendRow is the turn latency of one point of the response time chart.
type TrendRow struct {
	window.Point
	Latency StatView `json:"latency"`
}

// Summary is the aggregated performance view served to the UI for a trailing
// window.
type Summary struct {
	Days  int    `json:"days"`
	Since string `json:"since"`
	// EstimatedThrough is the last day whose part in the breakdowns is a share of its month's, having none of its own.
	EstimatedThrough string `json:"estimated_through,omitempty"`

	Turns     TurnRow    `json:"turns"`
	ByLabel   []TurnRow  `json:"by_label"`
	BySource  []TurnRow  `json:"by_source"`
	ByModel   []TurnRow  `json:"by_model"`
	ByOutcome []CountRow `json:"by_outcome"`
	Calls     CallRow    `json:"calls"`
	ByCall    []CallRow  `json:"by_call"`
	ByTool    []ToolRow  `json:"by_tool"`
	Daily     []TrendRow `json:"daily"`
	Slowest   []Turn     `json:"slowest"`
	Recent    []Turn     `json:"recent"`
	Months    []string   `json:"months"`
	Runtime   Runtime    `json:"runtime"`
	Queue     any        `json:"queue,omitempty"`
	Deps      any        `json:"deps,omitempty"`
}

// Summarize aggregates the trailing `days` (UTC) into a single view. days<=0
// means the full retained history.
func (s *Store) Summarize(days int) Summary {
	// Taken before the lock: reading the memory stats stops the world briefly.
	rt := snapshotRuntime(s.startAt)
	// The two hooks reach into the queue and the breakers, which hold locks
	// of their own. Calling them while this store is locked would tie three
	// lock orders together for no reason, so they are resolved here and
	// invoked once the aggregation has let go.
	s.mu.RLock()
	queueFn, depsFn := s.queueStats, s.dependencies
	s.mu.RUnlock()

	out := s.aggregate(days, rt)
	if queueFn != nil {
		out.Queue = queueFn()
	}
	if depsFn != nil {
		out.Deps = depsFn()
	}
	return out
}

func (s *Store) aggregate(days int, rt Runtime) Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	w := window.Last(days, now)
	first := ""
	for _, m := range s.months {
		first = window.Earliest(first, m.Days)
	}
	points := w.Points(first, now, window.MaxBars)
	trend := make([]Stat, len(points))
	out := Summary{Days: days, Since: w.Since, Daily: []TrendRow{}, Runtime: rt}
	total := &TurnStat{}
	var by split
	var slow []Turn
	out.Months = slices.Sorted(maps.Keys(s.months))
	for _, mk := range out.Months {
		m := s.months[mk]
		for _, day := range slices.Sorted(maps.Keys(m.Days)) {
			if !w.Has(day) {
				continue
			}
			total.merge(m.Days[day])
			if i := window.PointOf(points, day); i >= 0 {
				trend[i].merge(&m.Days[day].Latency)
			}
			if d := m.DaySplits[day]; d != nil {
				slow = append(slow, d.Slowest...)
			}
		}
		out.EstimatedThrough = max(out.EstimatedThrough, m.mergeWindow(w, &by))
	}
	for i, p := range points {
		out.Daily = append(out.Daily, TrendRow{Point: p, Latency: trend[i].view(false)})
	}

	out.Turns = turnRow("all", total, true)
	out.ByLabel = turnRows(by.Labels)
	out.BySource = turnRows(by.Sources)
	out.ByModel = turnRows(by.Models)
	out.ByOutcome = outcomeRows(total)

	allCalls := &CallStat{}
	for _, c := range by.Calls {
		allCalls.merge(c)
	}
	out.Calls = callRow("all", allCalls)
	out.ByCall = callRows(by.Calls)
	out.ByTool = toolRows(by.Tools)
	recent := recentIn(s.recent, w)
	out.Slowest = slowest(append(slow, recent...))
	out.Recent = recent[:min(len(recent), maxSummaryRecent)]
	return out
}

func turnRow(key string, t *TurnStat, histogram bool) TurnRow {
	r := TurnRow{Key: key, Latency: t.Latency.view(histogram), FirstResponse: t.FirstResponse.view(false)}
	if n := t.Latency.Count; n > 0 {
		r.AvgRounds = round2(float64(t.Rounds) / float64(n))
		r.AvgToolCalls = round2(float64(t.ToolCalls) / float64(n))
	}
	if t.Latency.SumMS > 0 {
		// Subagents call the model side by side, so its time can add up to more than the turns took.
		r.ModelPct = min(round2(float64(t.ModelMS)/float64(t.Latency.SumMS)*100), 100)
		r.ToolPct = round2(float64(t.ToolMS) / float64(t.Latency.SumMS) * 100)
	}
	if t.ModelMS > 0 {
		r.TokensPerSec = round2(float64(t.OutputTokens) / (float64(t.ModelMS) / 1000))
	}
	if histogram {
		r.Outcomes = outcomeRows(t)
	}
	return r
}

func turnRows(m map[string]*TurnStat) []TurnRow {
	out := make([]TurnRow, 0, len(m))
	for k, t := range m {
		if t.Latency.Count == 0 {
			continue
		}
		out = append(out, turnRow(k, t, false))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Latency.Count != out[j].Latency.Count {
			return out[i].Latency.Count > out[j].Latency.Count
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func outcomeRows(t *TurnStat) []CountRow {
	if len(t.Outcomes) == 0 {
		return nil
	}
	var total int64
	for _, n := range t.Outcomes {
		total += n
	}
	out := make([]CountRow, 0, len(t.Outcomes))
	for k, n := range t.Outcomes {
		row := CountRow{Key: k, Count: n}
		if total > 0 {
			row.Pct = round2(float64(n) / float64(total) * 100)
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func callRow(key string, c *CallStat) CallRow {
	r := CallRow{
		Key: key, Latency: c.Latency.view(false), Attempts: c.Attempts, Retried: c.Retried, RateLimited: c.RateLimited,
		Unsent: c.Unsent, Read: c.Read, Cached: c.Cached, Wrote: c.Wrote, Outcomes: c.Outcomes,
	}
	if c.Latency.Count > 0 {
		r.RetryPct = round2(float64(c.Retried) / float64(c.Latency.Count) * 100)
	}
	return r
}

func callRows(m map[string]*CallStat) []CallRow {
	out := make([]CallRow, 0, len(m))
	for k, c := range m {
		if c.Latency.Count == 0 {
			continue
		}
		out = append(out, callRow(k, c))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Latency.Count != out[j].Latency.Count {
			return out[i].Latency.Count > out[j].Latency.Count
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func toolRows(m map[string]*Stat) []ToolRow {
	out := make([]ToolRow, 0, len(m))
	for k, st := range m {
		if st.Count == 0 {
			continue
		}
		out = append(out, ToolRow{Key: k, Latency: st.view(false)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Latency.Count != out[j].Latency.Count {
			return out[i].Latency.Count > out[j].Latency.Count
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func recentIn(all []Turn, w window.Window) []Turn {
	out := make([]Turn, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		if w.Has(window.Day(all[i].At)) {
			out = append(out, all[i])
		}
	}
	return out
}

func slowest(turns []Turn) []Turn {
	slices.SortFunc(turns, func(a, b Turn) int {
		return cmp.Or(cmp.Compare(b.DurationMS, a.DurationMS), b.At.Compare(a.At), cmp.Compare(a.Label, b.Label))
	})
	// The recent feed repeats turns the day splits hold.
	turns = slices.CompactFunc(turns, func(a, b Turn) bool {
		return a.DurationMS == b.DurationMS && a.Label == b.Label && a.At.Equal(b.At)
	})
	return turns[:min(len(turns), maxSlowestTurns)]
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }
