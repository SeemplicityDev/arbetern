package planner

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/text"
)

// The planner reads few tokens per request: on a CPU every token it reads or writes costs time a person waits for.
const (
	maxPromptChars  = 400
	maxProfileChars = 1200
	maxSkills       = 4
	requestViewMax  = 1200
	threadViewMax   = 500
	followUpMax     = 1000
	lastExchangeMax = 300
	profileTurnsMax = 20
	turnQuestionMax = 160

	planMaxTokens    = 300
	rewriteMaxTokens = 160
	profileMaxTokens = 600
)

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
	Models     []Option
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
	Model      string
}

// RewriteInput is a follow-up message with the exchange it follows.
type RewriteInput struct {
	Request      string
	LastExchange string
}

// Turn is one earlier request of a person.
type Turn struct {
	At       time.Time
	Question string
}

// ProfileInput is a person's current profile and the requests to fold into it.
type ProfileInput struct {
	Current string
	Turns   []Turn
}

type planAnswer struct {
	Prompt     string   `json:"prompt"`
	Skills     []string `json:"skills"`
	ToolGroups []string `json:"tool_groups"`
	Model      string   `json:"model"`
}

// Tasks a call can serve.
const (
	TaskPlan    = "plan"
	TaskRewrite = "rewrite"
	TaskProfile = "profile"
)

// Plan resolves a request's references and picks skills, tool groups and a model tier from the catalogue.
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

	var answer planAnswer
	tr, err := c.run(ctx, call{
		kind:    TaskPlan,
		timeout: c.cfg.PlanTimeout,
		wait:    true,
		system:  planSystem(catalog),
		input: data(
			Block{"earlier requests", bullets(newest(in.Recent))},
			Block{"thread", tailLines(clean(in.Thread), threadViewMax)},
			Block{label, view},
		),
		grammar:   planGrammar(catalog),
		maxTokens: planMaxTokens,
	}, &answer)
	if err != nil {
		return Plan{}, tr, err
	}
	plan := Plan{
		Prompt:     capRunes(clean(answer.Prompt), maxPromptChars),
		Skills:     known(answer.Skills, catalog.Skills),
		ToolGroups: known(answer.ToolGroups, catalog.ToolGroups),
		Model:      first(known([]string{answer.Model}, catalog.Models)),
	}
	// A rewrite of half a request would read as the whole of it.
	if cut {
		plan.Prompt = ""
	}
	if len(plan.Skills) > maxSkills {
		plan.Skills = plan.Skills[:maxSkills]
	}
	return plan, tr, nil
}

// Rewrite resolves what a follow-up refers to, or returns "" when it stands on its own; it fails at once with ErrBusy when no slot is free.
func (c *Client) Rewrite(ctx context.Context, in RewriteInput) (string, Trace, error) {
	if !c.Enabled() {
		return "", Trace{}, ErrDisabled
	}
	request := clean(in.Request)
	switch {
	case request == "":
		return "", c.refused(TaskRewrite), fmt.Errorf("%w: empty request", ErrInvalid)
	case len(request) > followUpMax:
		return "", c.refused(TaskRewrite), fmt.Errorf("%w: follow-up of %d bytes is above the cap of %d", ErrInvalid, len(request), followUpMax)
	}

	var answer struct {
		Prompt string `json:"prompt"`
	}
	tr, err := c.run(ctx, call{
		kind:    TaskRewrite,
		timeout: c.cfg.RewriteTimeout,
		system:  rewriteSystem,
		input: data(
			Block{"last exchange", text.Truncate(clean(in.LastExchange), lastExchangeMax)},
			Block{"message", request},
		),
		grammar:   grammar([]field{{"prompt", stringRule(0, maxPromptChars)}}),
		maxTokens: rewriteMaxTokens,
	}, &answer)
	if err != nil {
		return "", tr, err
	}
	return capRunes(clean(answer.Prompt), maxPromptChars), tr, nil
}

// Profile folds a person's newest requests into their profile of at most 1200 characters; it runs only while no plan or rewrite needs the planner.
func (c *Client) Profile(ctx context.Context, in ProfileInput) (string, Trace, error) {
	if !c.Enabled() {
		return "", Trace{}, ErrDisabled
	}
	turns := renderTurns(in.Turns)
	if len(turns) == 0 {
		return "", c.refused(TaskProfile), fmt.Errorf("%w: no turns", ErrInvalid)
	}

	var answer struct {
		Profile string `json:"profile"`
	}
	tr, err := c.run(ctx, call{
		kind:       TaskProfile,
		timeout:    c.cfg.ProfileTimeout,
		wait:       true,
		background: true,
		system:     profileSystem,
		input: data(
			Block{"current profile", capRunes(clean(in.Current), maxProfileChars)},
			Block{"requests, oldest first", strings.Join(turns, "\n")},
		),
		grammar:   grammar([]field{{"profile", stringRule(1, maxProfileChars)}}),
		maxTokens: profileMaxTokens,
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

func first(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return items[0]
}
