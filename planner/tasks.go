package planner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/text"
)

// The planner reads few tokens per request: on a CPU every token it reads or writes costs time a person waits for.
const (
	maxPromptChars = 400
	// A longer request would lose part of itself in a rewrite, and says what it is about on its own.
	maxRewritten    = 240
	maxProfileChars = 1200
	maxSkills       = 4
	requestViewMax  = 1200
	routeHeadMax    = 400
	routeTailMax    = 300
	routeTaskMax    = 80
	threadViewMax   = 500
	profileTurnsMax = 20
	turnQuestionMax = 160
	backgroundMax   = 4000

	routeMaxTokens   = 60
	planMaxTokens    = 300
	profileMaxTokens = 600
	warmMaxTokens    = 60

	// Each catalogue kept warm holds a piece of the server's prompt cache.
	maxWarmPlans  = 4
	planStaysWarm = 24 * time.Hour

	routeAlternatives = 5
	// routeLean is the probability at which the more demanding reading wins over the one the model wrote.
	routeLean = 0.2
)

const (
	workCode  = "code"
	workOther = "other"
)

var routeEfforts = []string{"quick", "standard", "hard"}

// MaxRecent is how many of a person's earlier requests a plan reads.
const MaxRecent = 3

// Option is one choice the planner may pick, with the description it picks by.
type Option struct {
	ID          string
	Description string
}

// Catalog lists everything the planner may pick from for one request; a list left empty is not offered.
type Catalog struct {
	Skills     []Option
	ToolGroups []Option
}

// RouteInput is one request and the thread it was sent in.
type RouteInput struct {
	Request string
	Thread  string
}

// Route is how a request should be served: Code when it works on a source repository, Level from 1 (quick) to 3 (hard).
type Route struct {
	Code  bool
	Level int
	// Model and Effort are what the rule the request fits asks for, if any.
	Model  string
	Effort string
	// Leaned is set when the level was a close call and the harder reading was taken.
	Leaned bool
}

// PlanInput is one request with the context that resolves it; Recent holds earlier requests, newest last.
type PlanInput struct {
	Request string
	Thread  string
	Recent  []string
	Catalog Catalog
}

// Plan is the planner's answer; Prompt is empty when the request stands on its own, and every id comes from the catalogue.
type Plan struct {
	Prompt     string
	Skills     []string
	ToolGroups []string
}

// Turn is one earlier request of a person.
type Turn struct {
	At       time.Time
	Question string
}

// The subjects a profile can be about.
const (
	AboutPerson       = "person"
	AboutChannel      = "channel"
	AboutOrganization = "organization"
)

// ProfileInput is the current profile of a person, a channel or the organization, and what to fold into it: the requests, and in Background what else is known of the subject. About left empty means a person.
type ProfileInput struct {
	About      string
	Current    string
	Background []Block
	Turns      []Turn
}

type planAnswer struct {
	Prompt     string   `json:"prompt"`
	Skills     []string `json:"skills"`
	ToolGroups []string `json:"tool_groups"`
}

// Tasks a call can serve.
const (
	TaskRoute   = "route"
	TaskPlan    = "plan"
	TaskProfile = "profile"
	TaskWarm    = "warm"
)

// Route reads what kind of work a request is and how hard it is.
func (c *Client) Route(ctx context.Context, in RouteInput) (Route, Trace, error) {
	if !c.Enabled() {
		return Route{}, Trace{}, ErrDisabled
	}
	request := clean(in.Request)
	if request == "" {
		return Route{}, c.refused(TaskRoute), fmt.Errorf("%w: empty request", ErrInvalid)
	}
	var answer []string
	tr, tokens, err := c.runTokens(ctx, c.routeCall(request, in.Thread), &answer)
	if err != nil {
		return Route{}, tr, err
	}
	route, err := readRoute(answer, tokens, routeLean, c.cfg.Rules)
	return route, tr, err
}

func (c *Client) routeCall(request, thread string) call {
	return call{
		kind:    TaskRoute,
		timeout: c.cfg.RouteTimeout,
		system:  c.routeSystem,
		input: data(
			Block{"thread", tailLines(clean(thread), threadViewMax)},
			Block{"request", ends(request, routeHeadMax, routeTailMax)},
		),
		grammar:      c.routeGrammar,
		maxTokens:    routeMaxTokens,
		alternatives: routeAlternatives,
	}
}

func readRoute(answer []string, tokens []writtenToken, lean float64, rules []Rule) (Route, error) {
	parts := 3
	if len(rules) > 0 {
		parts++
	}
	if len(answer) != parts {
		return Route{}, fmt.Errorf("%w: a route of %d parts", ErrInvalid, len(answer))
	}
	work, effort := answer[1], slices.Index(routeEfforts, answer[2])
	if effort < 0 || (work != workCode && work != workOther) {
		return Route{}, fmt.Errorf("%w: unknown work or effort", ErrInvalid)
	}
	route := Route{Code: work == workCode, Level: effort + 1}
	if !route.Code && chance(tokens, workOther, workCode) >= lean {
		route.Code = true
	}
	if effort+1 < len(routeEfforts) && chance(tokens, routeEfforts[effort], routeEfforts[effort+1]) >= lean {
		route.Level, route.Leaned = route.Level+1, true
	}
	if len(rules) > 0 {
		return route.under(rules, answer[3])
	}
	return route, nil
}

// Warm has the server read the instructions of the route and of the plans lately made, so that the next ones find them cached.
func (c *Client) Warm(ctx context.Context) error {
	if !c.Enabled() {
		return ErrDisabled
	}
	var route []string
	if err := c.warm(ctx, c.routeSystem, c.routeGrammar, &route); err != nil {
		return err
	}
	for _, p := range c.warmPlans() {
		var plan planAnswer
		if err := c.warm(ctx, p.system, p.grammar, &plan); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) warm(ctx context.Context, system, grammar string, answer any) error {
	_, err := c.run(ctx, call{
		kind: TaskWarm, timeout: warmTimeout, background: true, system: system,
		input: data(Block{"request", "hello"}), grammar: grammar, maxTokens: warmMaxTokens,
	}, answer)
	// An answer that is of no use changes nothing: the server has read the instructions by then.
	if errors.Is(err, ErrInvalid) {
		return nil
	}
	return err
}

// planCatalog is the part of a plan's prompt that people with the same access share.
type planCatalog struct {
	system, grammar string
	at              time.Time
}

func (c *Client) keepWarm(system, grammar string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.plans = slices.DeleteFunc(c.plans, func(p planCatalog) bool { return p.system == system })
	c.plans = slices.Insert(c.plans, 0, planCatalog{system: system, grammar: grammar, at: time.Now()})
	c.plans = c.plans[:min(len(c.plans), maxWarmPlans)]
}

func (c *Client) warmPlans() []planCatalog {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.plans = slices.DeleteFunc(c.plans, func(p planCatalog) bool { return time.Since(p.at) > planStaysWarm })
	return slices.Clone(c.plans)
}

func chance(tokens []writtenToken, chosen, other string) float64 {
	word := func(token string) string { return strings.Trim(token, ` "`) }
	for i := len(tokens) - 1; i >= 0; i-- {
		if word(tokens[i].Token) != chosen {
			continue
		}
		for _, alt := range tokens[i].Top {
			if word(alt.Token) == other {
				return math.Exp(alt.Logprob)
			}
		}
		break
	}
	return 0
}

// A long request states what it is about at its start and what it asks for at its end.
func ends(s string, head, tail int) string {
	if len(s) <= head+tail {
		return s
	}
	return text.Truncate(s, head) + "\n" + text.TruncateStart(s, tail)
}

// Plan resolves a request's references and picks skills and tool groups from the catalogue.
func (c *Client) Plan(ctx context.Context, in PlanInput) (Plan, Trace, error) {
	if !c.Enabled() {
		return Plan{}, Trace{}, ErrDisabled
	}
	request := clean(in.Request)
	if request == "" {
		return Plan{}, c.refused(TaskPlan), fmt.Errorf("%w: empty request", ErrInvalid)
	}
	label := "request"
	view := text.TruncatePlain(request, requestViewMax)
	cut := view != request
	if cut {
		label = "request, cut"
	}
	catalog := in.Catalog.normalized()
	system := planSystem(catalog)
	c.keepWarm(system, planGrammar(catalog, 0))
	// Only a short request leans on what was said before it, and only where something was.
	rewrite := 0
	if (in.Thread != "" || len(in.Recent) > 0) && utf8.RuneCountInString(request) <= maxRewritten {
		rewrite = maxPromptChars
	}

	var answer planAnswer
	tr, err := c.run(ctx, call{
		kind:    TaskPlan,
		timeout: c.cfg.PlanTimeout,
		system:  system,
		input: data(
			Block{"earlier requests", bullets(newest(in.Recent))},
			Block{"thread", tailLines(clean(in.Thread), threadViewMax)},
			Block{label, view},
		),
		grammar:   planGrammar(catalog, rewrite),
		maxTokens: planMaxTokens,
	}, &answer)
	if err != nil {
		return Plan{}, tr, err
	}
	plan := Plan{
		Prompt:     capRunes(clean(answer.Prompt), maxPromptChars),
		Skills:     known(answer.Skills, catalog.Skills),
		ToolGroups: known(answer.ToolGroups, catalog.ToolGroups),
	}
	// A rewrite of half a request would read as the whole of it.
	if cut || rewrite == 0 {
		plan.Prompt = ""
	}
	if len(plan.Skills) > maxSkills {
		plan.Skills = plan.Skills[:maxSkills]
	}
	return plan, tr, nil
}

// Profile folds the newest requests into the profile of who or what they are about, at most 1200 characters; it runs only while no route or plan needs the planner.
func (c *Client) Profile(ctx context.Context, in ProfileInput) (string, Trace, error) {
	if !c.Enabled() {
		return "", Trace{}, ErrDisabled
	}
	system, ok := profileSystems[cmp.Or(in.About, AboutPerson)]
	if !ok {
		return "", c.refused(TaskProfile), fmt.Errorf("%w: no profile is kept of %q", ErrInvalid, in.About)
	}
	turns := renderTurns(in.Turns)
	input := []Block{{"current profile", capRunes(clean(in.Current), maxProfileChars)}}
	known := len(turns) > 0
	for _, b := range in.Background {
		text := capRunes(clean(b.Text), backgroundMax)
		known = known || text != ""
		input = append(input, Block{b.Name, text})
	}
	if !known {
		return "", c.refused(TaskProfile), fmt.Errorf("%w: no turns", ErrInvalid)
	}
	input = append(input, Block{"requests, oldest first", strings.Join(turns, "\n")})

	var answer struct {
		Profile string `json:"profile"`
	}
	tr, err := c.run(ctx, call{
		kind:       TaskProfile,
		timeout:    c.cfg.ProfileTimeout,
		background: true,
		system:     system,
		input:      data(input...),
		grammar:    grammar([]field{{"profile", stringRule(1, maxProfileChars)}}),
		maxTokens:  profileMaxTokens,
	}, &answer)
	if err != nil {
		return "", tr, err
	}
	profile := capRunes(clean(answer.Profile), maxProfileChars)
	if profile == "" {
		return "", tr, fmt.Errorf("%w: empty profile", ErrInvalid)
	}
	return profile, tr, nil
}

func (c *Client) refused(task string) Trace { return Trace{Task: task, Model: c.cfg.Model} }

func newest(items []string) []string {
	var out []string
	for i := len(items) - 1; i >= 0 && len(out) < MaxRecent; i-- {
		if line := oneLine(items[i], recentItemMax); line != "" {
			out = append(out, line)
		}
	}
	slices.Reverse(out)
	return out
}

func renderTurns(turns []Turn) []string {
	sorted := slices.Clone(turns)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.After(sorted[j].At) })
	var out []string
	for _, t := range sorted {
		if len(out) == profileTurnsMax {
			break
		}
		q := oneLine(t.Question, turnQuestionMax)
		if q == "" {
			continue
		}
		if !t.At.IsZero() {
			q = t.At.UTC().Format("2006-01-02") + ": " + q
		}
		out = append(out, "- "+q)
	}
	slices.Reverse(out)
	return out
}

func known(picked []string, catalog []Option) []string {
	allowed := ids(catalog)
	var out []string
	for _, id := range picked {
		if slices.Contains(allowed, id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
