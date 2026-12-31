package projects

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/datadog"
	"github.com/justmike1/arbetern/internal/redact"
	"github.com/justmike1/arbetern/internal/text"
)

// SignalType names where a project finds the problems it fixes.
type SignalType string

const (
	SignalDatadog        SignalType = "datadog"
	SignalDatadogMetrics SignalType = "datadog_metrics"
	SignalDependabot     SignalType = "dependabot"
	SignalJira           SignalType = "jira"
)

// signalKind is what differs between signal types outside their own scan and brief code.
type signalKind struct {
	// integration is where the problem is read, by its name in the access policy.
	integration  string
	noun         string
	headline     string
	needsDatadog bool
	normalize    func(s *Signal, in Signal) error
	scan         func(r *Registry, ctx context.Context, p *Project, led *Ledger, limits Limits, out *tickOutcome, force bool) (*Ledger, error)
	evidence     func(r *Registry, ctx context.Context, p *Project, g Group, now time.Time) (Group, error)
}

var signalTypes = []SignalType{SignalDatadog, SignalDatadogMetrics, SignalDependabot, SignalJira}

var signalKinds = map[SignalType]signalKind{
	SignalDatadog: {
		integration:  "datadog",
		noun:         "error group",
		headline:     "naming what failed, where, and how much",
		needsDatadog: true,
		normalize:    normalizeLogs,
		scan:         (*Registry).scan,
	},
	SignalDatadogMetrics: {
		integration:  "datadog",
		noun:         "metric series",
		headline:     "naming what failed, where, and how much",
		needsDatadog: true,
		normalize:    normalizeMetrics,
		scan:         (*Registry).scanMetrics,
		evidence:     (*Registry).evidence,
	},
	SignalDependabot: {
		integration: "github",
		noun:        "vulnerable dependency",
		headline:    "naming the package, the version it moves to, and the repository",
		normalize:   normalizeDependabot,
		scan:        (*Registry).scanDependabot,
	},
	SignalJira: {
		integration: "atlassian",
		noun:        "Jira issue",
		headline:    "naming what the issue asked for and what changed where",
		normalize:   normalizeJira,
		scan:        (*Registry).scanJira,
		evidence:    (*Registry).issueEvidence,
	},
}

// kindOf falls back to Datadog logs, the only signal a descriptor without a type can hold.
func kindOf(t SignalType) signalKind {
	if k, ok := signalKinds[t]; ok {
		return k
	}
	return signalKinds[SignalDatadog]
}

func quotedSignalTypes() string {
	quoted := make([]string, len(signalTypes))
	for i, t := range signalTypes {
		quoted[i] = strconv.Quote(string(t))
	}
	return orList(quoted)
}

func scanWindow(cursor string, lookback time.Duration, now time.Time) (since, until time.Time) {
	until = now.Add(-ingestionLag)
	since, err := time.Parse(time.RFC3339Nano, cursor)
	if err != nil || since.IsZero() {
		since = now.Add(-lookback)
	}
	if floor := now.Add(-maxLookback); since.Before(floor) {
		since = floor
	}
	return since, until
}

// catchesUp reports whether resuming at next reaches until within maxScanCatchUp if every interval reads as much log time as since..next.
func catchesUp(since, next, until time.Time, every time.Duration) bool {
	gain := next.Sub(since) - every
	return gain > 0 && until.Sub(next).Hours()*every.Hours() <= maxScanCatchUp.Hours()*gain.Hours()
}

func filterGroups(groups []datadog.ErrorGroup, pattern string) ([]datadog.ErrorGroup, error) {
	if pattern == "" {
		return groups, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(groups), func(g datadog.ErrorGroup) bool {
		if re.MatchString(g.Kind) || re.MatchString(g.Pattern) {
			return false
		}
		return !slices.ContainsFunc(g.Samples, func(s datadog.ErrorSample) bool { return re.MatchString(s.Message) })
	}), nil
}

// mergeSiteGroups folds the same group seen on another Datadog site into a; a group seen on both sites has no single site.
func mergeSiteGroups(a, b Group) Group {
	a.Count += b.Count
	a.FirstSeen = earliest(a.FirstSeen, b.FirstSeen)
	a.LastSeen = latest(a.LastSeen, b.LastSeen)
	if a.Site != b.Site {
		a.Site = ""
	}
	a.Service = joinServices(a.Service, b.Service)
	samples := append(slices.Clone(a.Samples), b.Samples...)
	slices.SortStableFunc(samples, func(x, y Sample) int { return strings.Compare(x.At, y.At) })
	if len(samples) > scanMaxSamples {
		samples = append(samples[:1], samples[len(samples)-scanMaxSamples+1:]...)
	}
	a.Samples = samples
	return a
}

// moreServices ends a service list cut at maxServiceChars; merging skips it.
const moreServices = "…"

func joinServices(a, b string) string {
	var services []string
	cut := false
	for _, s := range strings.Split(a+", "+b, ", ") {
		s = oneLine(s, maxServiceChars)
		cut = cut || s == moreServices
		if s != "" && s != moreServices && !slices.Contains(services, s) {
			services = append(services, s)
		}
	}
	if joined := strings.Join(services, ", "); !cut && len(joined) <= maxServiceChars {
		return joined
	}
	var kept []string
	size := len(moreServices)
	for _, s := range services {
		if size+len(s)+2 > maxServiceChars {
			break
		}
		kept, size = append(kept, s), size+len(s)+2
	}
	return strings.Join(append(kept, moreServices), ", ")
}

func groupFromDatadog(g datadog.ErrorGroup) Group {
	out := Group{
		Fingerprint: g.Fingerprint,
		Service:     joinServices(g.Service, ""),
		Kind:        oneLine(redact.Text(g.Kind), 200),
		Pattern:     oneLine(redact.Text(g.Pattern), 400),
		Frame:       oneLine(redact.Text(g.Frame), 300),
		Count:       g.Count,
		FirstSeen:   stamp(g.FirstSeen),
		LastSeen:    stamp(g.LastSeen),
	}
	for _, s := range g.Samples {
		out.Samples = append(out.Samples, Sample{
			At:      stamp(s.Timestamp),
			Message: text.Truncate(redact.Text(s.Message), sampleMessageChars),
			Stack:   text.TruncateStart(redact.Text(s.Stack), sampleStackChars),
		})
	}
	return out
}
