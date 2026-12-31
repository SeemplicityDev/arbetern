// Package subscriptions lets a person connect their own plan at an AI provider, so that their sessions' model calls run
// on it. A plan is used only through the provider's own command line, in an always-on pod that holds the token.
package subscriptions

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"
)

// Prefix is the state prefix, with one object for each person and provider; none of them holds a token.
const Prefix = "subscriptions/"

// PodPrefix starts the name of every subscription's pod and Secret; the admission rules of helm-sessions name it too.
const PodPrefix = "arbetern-subscription-"

// DaysKept is how many days of usage a subscription keeps.
const DaysKept = 30

var (
	// ErrProvider is returned for a provider this deployment does not offer.
	ErrProvider = errors.New("no such provider")
	// ErrNotConnected is returned when a person has no subscription at a provider.
	ErrNotConnected = errors.New("no subscription is connected")
	// ErrTaken refuses a token that already serves someone else.
	ErrTaken = errors.New("this token is already connected by someone else")
	// ErrFull refuses a new subscription once the deployment holds as many as it may.
	ErrFull = errors.New("this deployment holds as many subscriptions as it may")
)

// TokenError says what is wrong with a pasted token, in words for the person who pasted it.
type TokenError struct{ Reason string }

func (e *TokenError) Error() string { return e.Reason }

// State is what a subscription is doing.
type State string

const (
	Starting State = "starting" // its pod is being set up, or the provider has not answered it yet
	Active   State = "active"
	Limited  State = "limited" // a usage limit of the plan is reached
	Refused  State = "refused" // the provider does not accept the token
	Down     State = "down"    // its pod does not run
	Gone     State = "gone"    // its pod was removed from the cluster, and the token with it
)

// Reasons for a Hold.
const (
	holdLimit   = "limit"
	holdRefused = "refused"
)

// Hold keeps a subscription from being asked until a time.
type Hold struct {
	Reason string    `json:"reason"`
	Window string    `json:"window,omitempty"` // the usage limit that is reached
	Since  time.Time `json:"since"`
	Until  time.Time `json:"until"`
}

// ModelHold is a model that is left alone until a time: the plan does not include it, or its own limit is reached.
type ModelHold struct {
	Model string    `json:"model"`
	Until time.Time `json:"until"`
}

// Window is one usage limit of a plan, as the provider last reported it.
type Window struct {
	ID       string    `json:"id"`
	Used     float64   `json:"used"` // the share that is used, from 0 to 1
	ResetsAt time.Time `json:"resets_at,omitzero"`
}

// Problem is why a call was not answered, for a reason that may pass.
type Problem struct {
	Detail string    `json:"detail"`
	At     time.Time `json:"at"`
}

// Usage is what calls took, in tokens.
type Usage struct {
	Requests   int64 `json:"requests,omitempty"`
	Input      int64 `json:"input,omitempty"`
	CacheRead  int64 `json:"cache_read,omitempty"`
	CacheWrite int64 `json:"cache_write,omitempty"`
	Output     int64 `json:"output,omitempty"`
}

func (u *Usage) add(o Usage) {
	u.Requests += o.Requests
	u.Input += o.Input
	u.CacheRead += o.CacheRead
	u.CacheWrite += o.CacheWrite
	u.Output += o.Output
}

// Tally is what a subscription served, and how many calls the deployment's own provider took over while it could not.
type Tally struct {
	Usage
	FellBack int64 `json:"fell_back,omitempty"`
}

// Day is the tally of one UTC day.
type Day struct {
	Day string `json:"day"`
	Tally
}

// View is a subscription as its person sees it.
type View struct {
	Provider    string    `json:"provider"`
	State       State     `json:"state"`
	Detail      string    `json:"detail,omitempty"` // why it is down
	ConnectedAt time.Time `json:"connected_at"`
	AnsweredAt  time.Time `json:"answered_at,omitzero"`
	// Hold is set while the deployment's own provider takes the person's calls over, and Models lists those it takes over by themselves.
	Hold   *Hold       `json:"hold,omitempty"`
	Models []ModelHold `json:"models,omitempty"`
	// Problem is why the last call that failed did, until one is answered again.
	Problem    *Problem  `json:"problem,omitempty"`
	Windows    []Window  `json:"windows"`
	ReportedAt time.Time `json:"reported_at,omitzero"` // when the provider last reported Windows
	Days       []Day     `json:"days"`                 // the days with usage, oldest first
}

// Held is a person's subscription as administrators see it.
type Held struct {
	Person string `json:"person"`
	Pod    string `json:"pod"`
	View
}

type record struct {
	Person      string               `json:"person"`
	Provider    string               `json:"provider"`
	Pod         string               `json:"pod"`
	Gone        bool                 `json:"gone,omitempty"` // someone removed the pod from the cluster
	TokenHash   string               `json:"token_hash"`
	ConnectedAt time.Time            `json:"connected_at"`
	AnsweredAt  time.Time            `json:"answered_at,omitzero"`
	Problem     *Problem             `json:"problem,omitempty"`
	Hold        *Hold                `json:"hold,omitempty"`
	Models      map[string]time.Time `json:"models,omitempty"` // until when a single model is left alone
	Windows     []Window             `json:"windows,omitempty"`
	ReportedAt  time.Time            `json:"reported_at,omitzero"`
	Days        map[string]Tally     `json:"days,omitempty"`
}

var (
	personRe = regexp.MustCompile(`^[A-Z0-9]{2,24}$`)
	keyRe    = regexp.MustCompile(`^[A-Z0-9]{2,24}\.[a-z][a-z0-9-]{0,31}\.json$`)
	podRe    = regexp.MustCompile(`^` + PodPrefix + `[0-9a-f]{16}$`)
)

func docKey(person, provider string) string { return person + "." + provider + ".json" }

func (r *record) key() string { return docKey(r.Person, r.Provider) }

func (r *record) check() error {
	if !keyRe.MatchString(r.key()) || !podRe.MatchString(r.Pod) {
		return fmt.Errorf("subscription of %q at %q: not a valid record", r.Person, r.Provider)
	}
	return nil
}

func (r *record) held(now time.Time) bool { return r.Hold != nil && now.Before(r.Hold.Until) }

func (r *record) heldFor(model string, now time.Time) bool {
	return r.held(now) || now.Before(r.Models[model])
}

func (r *record) holdModel(model string, until, now time.Time) {
	maps.DeleteFunc(r.Models, func(_ string, until time.Time) bool { return !now.Before(until) })
	if r.Models == nil {
		r.Models = map[string]time.Time{}
	}
	r.Models[model] = until.UTC()
}

func (r *record) refused() bool { return r.Hold != nil && r.Hold.Reason == holdRefused }

// checked reports whether the provider has answered the token once, before which it serves no session.
func (r *record) checked() bool { return !r.AnsweredAt.IsZero() }

func (r *record) state(pod PodStatus, now time.Time) (State, string) {
	switch {
	case !pod.Present:
		return Gone, ""
	case r.refused():
		return Refused, ""
	case !pod.Ready && pod.Detail != "":
		return Down, pod.Detail
	case !pod.Ready:
		return Starting, ""
	case r.held(now):
		return Limited, ""
	case r.checked():
		return Active, ""
	case r.Problem != nil:
		return Down, r.Problem.Detail
	}
	return Starting, ""
}

func (r *record) view(pod PodStatus, now time.Time) View {
	v := View{
		Provider: r.Provider, ConnectedAt: r.ConnectedAt, AnsweredAt: r.AnsweredAt, Problem: r.Problem,
		Windows: slices.Clone(r.Windows), ReportedAt: r.ReportedAt, Days: []Day{},
	}
	if v.Windows == nil {
		v.Windows = []Window{}
	}
	v.State, v.Detail = r.state(pod, now)
	if r.held(now) {
		hold := *r.Hold
		v.Hold = &hold
	}
	for model, until := range r.Models {
		if now.Before(until) {
			v.Models = append(v.Models, ModelHold{Model: model, Until: until})
		}
	}
	slices.SortFunc(v.Models, func(a, b ModelHold) int { return cmp.Compare(a.Model, b.Model) })
	for day, t := range r.Days {
		v.Days = append(v.Days, Day{Day: day, Tally: t})
	}
	slices.SortFunc(v.Days, func(a, b Day) int { return cmp.Compare(a.Day, b.Day) })
	return v
}

func (r *record) forgetOldDays(now time.Time) {
	oldest := dayOf(now.AddDate(0, 0, 1-DaysKept))
	maps.DeleteFunc(r.Days, func(day string, _ Tally) bool { return day < oldest })
}

func dayOf(at time.Time) string { return at.UTC().Format(time.DateOnly) }
