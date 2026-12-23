// Package window is the trailing run of UTC days the usage views report on, and its division into the points of a trend.
package window

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/internal/apidoc"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

// MaxBars is how many points a chart of one series has room for, so that 90 days are still drawn day by day.
const MaxBars = 92

const (
	defaultDays = 30
	maxDays     = 3650 // a longer window is the whole history
	summaryTTL  = 10 * time.Second
	maxCached   = 8
)

// Window is a run of UTC days; its zero value is the whole history.
type Window struct {
	Since string // its first day
	Until string // the day after its last one, empty while it is still running
}

// Last returns the window of the last days up to and including now's; days of 0 or less is the whole history.
func Last(days int, now time.Time) Window {
	if days <= 0 {
		return Window{}
	}
	return Window{Since: Day(now.UTC().AddDate(0, 0, 1-days))}
}

// Has reports whether day is in the window.
func (w Window) Has(day string) bool { return day >= w.Since && (w.Until == "" || day < w.Until) }

// HasMonth reports whether month starts in the window, so that a running window has all of its days.
func (w Window) HasMonth(month string) bool { return w.Has(month + "-01") }

// Point is one bar of a trend: a run of days.
type Point struct {
	Key string `json:"key"`          // its first day
	To  string `json:"to,omitempty"` // its last day, when it has more than one
}

// Points divides the window into days, weeks or four weeks, the shortest that make at most limit points; the whole history starts on first.
func (w Window) Points(first string, now time.Time, limit int) []Point {
	since, err := time.Parse(time.DateOnly, cmp.Or(w.Since, first))
	if err != nil {
		return nil
	}
	end, _ := time.Parse(time.DateOnly, Day(now))
	days := int(end.Sub(since)/(24*time.Hour)) + 1
	step := 28
	switch {
	case days <= limit:
		step = 1
	case days <= 7*limit:
		step = 7
	}
	var out []Point
	// Counted back from today, so that only the first point can fall short of the others.
	for ; !end.Before(since); end = end.AddDate(0, 0, -step) {
		from := end.AddDate(0, 0, 1-step)
		if from.Before(since) {
			from = since
		}
		p := Point{Key: Day(from)}
		if from.Before(end) {
			p.To = Day(end)
		}
		out = append(out, p)
	}
	slices.Reverse(out)
	return out
}

// PointOf returns the index of the point day falls in, or -1.
func PointOf(points []Point, day string) int {
	i, found := slices.BinarySearchFunc(points, day, func(p Point, day string) int { return cmp.Compare(p.Key, day) })
	switch {
	case found:
		return i
	case i == 0 || day > points[i-1].To:
		return -1
	}
	return i - 1
}

// Earliest returns the first of the days that key days, or first when that is earlier still; an empty first is no day.
func Earliest[T any](first string, days map[string]T) string {
	for day := range days {
		if first == "" || day < first {
			first = day
		}
	}
	return first
}

// Day is the key of t's UTC day.
func Day(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// Month is the key of t's UTC month.
func Month(t time.Time) string { return t.UTC().Format("2006-01") }

// Param describes the query parameter Handler reads.
var Param = apidoc.Param{Name: "days", Type: "integer", Doc: "The window in days, 30 when left out; 0 is the whole history."}

// Handler answers GET with the summary of the window the days parameter names, each kept for a few seconds.
func Handler[T any](summarize func(days int) T) http.HandlerFunc {
	summaries := ttlcache.NewKeyed(summaryTTL, maxCached, func(_ context.Context, days int) (T, error) { return summarize(days), nil })
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sum, err := summaries.Get(r.Context(), daysOf(r.URL.Query().Get("days")))
		if err != nil {
			return
		}
		httpx.WriteJSON(w, http.StatusOK, sum)
	}
}

func daysOf(param string) int {
	n, err := strconv.Atoi(param)
	switch {
	case err != nil || n < 0:
		return defaultDays
	case n > maxDays:
		return 0
	}
	return n
}
