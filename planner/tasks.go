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

const (
	maxPromptChars   = 2000
	maxBriefChars    = 500
	maxRewriteChars  = 800
	maxProfileChars  = 1200
	maxSkills        = 4
	rewriteInputMax  = 2000
	turnQuestionMax  = 800
	turnAnswerMax    = 600
	planMaxTokens    = 1500
	rewriteMaxTokens = 400
	profileMaxTokens = 900
)

// Option is one choice the planner may pick, with the description it picks by.
type Option struct {
	ID          string
	Description string
}

// Catalog lists everything the planner may pick from for one request.
type Catalog struct {
	Skills     []Option
	ToolGroups []Option
	Models     []Option
	Sizes      []Option
}

// PlanInput is one request with the history that shapes it; Recent holds earlier requests, newest last.
type PlanInput struct {
	Request string
	Thread  string
	Profile string
	Recent  []string
	Catalog Catalog
}

// Plan is the planner's answer; every id in it comes from the catalogue it was given.
type Plan struct {
	Prompt     string
	Brief      string
	Skills     []string
	ToolGroups []string
	Model      string
	Size       string
}

// RewriteInput is a follow-up message with the exchange it follows.
type RewriteInput struct {
	Request      string
	LastExchange string
	Profile      string
}

// Turn is one finished question and answer.
type Turn struct {
	At       time.Time
	Question string
	Answer   string
}

// ProfileInput is a person's current profile and the turns to fold into it.
type ProfileInput struct {
	Current string
	Turns   []Turn
}

type planAnswer struct {
	Prompt     string   `json:"prompt"`
	Brief      string   `json:"brief"`
	Skills     []string `json:"skills"`
	ToolGroups []string `json:"tool_groups"`
	Model      string   `json:"model"`
	Size       string   `json:"size"`
}

// Plan rewrites a request, writes the brief and picks skills, tool groups, model tier and size from the catalogue.
func (c *Client) Plan(ctx context.Context, in PlanInput) (Plan, Stats, error) {
	if !c.Enabled() {
		return Plan{}, Stats{}, ErrDisabled
	}
	request, budget, err := checkRequest(in.Request, c.cfg.MaxInputChars)
	if err != nil {
		return Plan{}, Stats{}, err
	}
	thread, profile := clean(in.Thread), clean(in.Profile)
	recent := lines(in.Recent)
	fit(budget, &thread, &recent, &profile)
	catalog := in.Catalog.normalized()

	var answer planAnswer
	st, err := c.run(ctx, call{
		kind:      "plan",
		timeout:   c.cfg.PlanTimeout,
		wait:      true,
		system:    planSystem(catalog),
		user:      block("profile", profile) + block("recent requests", bullets(recent)) + block("thread", thread) + block("request", request),
		format:    planFormat(catalog),
		maxTokens: planMaxTokens,
	}, &answer)
	if err != nil {
		return Plan{}, st, err
	}
	plan := Plan{
		Prompt:     capRunes(clean(answer.Prompt), maxPromptChars),
		Brief:      capRunes(clean(answer.Brief), maxBriefChars),
		Skills:     known(answer.Skills, catalog.Skills),
		ToolGroups: known(answer.ToolGroups, catalog.ToolGroups),
		Model:      first(known([]string{answer.Model}, catalog.Models)),
		Size:       first(known([]string{answer.Size}, catalog.Sizes)),
	}
	if len(plan.Skills) > maxSkills {
		plan.Skills = plan.Skills[:maxSkills]
	}
	if plan.Prompt == "" {
		return Plan{}, st, fmt.Errorf("%w: empty prompt", ErrInvalid)
	}
	return plan, st, nil
}

// Rewrite clarifies a follow-up in a running session; it fails at once with ErrBusy when no slot is free.
func (c *Client) Rewrite(ctx context.Context, in RewriteInput) (string, Stats, error) {
	if !c.Enabled() {
		return "", Stats{}, ErrDisabled
	}
	request, budget, err := checkRequest(in.Request, min(c.cfg.MaxInputChars, rewriteInputMax))
	if err != nil {
		return "", Stats{}, err
	}
	last, profile := clean(in.LastExchange), clean(in.Profile)
	var none []string
	fit(budget, &last, &none, &profile)

	var answer struct {
		Prompt string `json:"prompt"`
	}
	st, err := c.run(ctx, call{
		kind:      "rewrite",
		timeout:   c.cfg.RewriteTimeout,
		system:    rewriteSystem,
		user:      block("profile", profile) + block("last exchange", last) + block("message", request),
		format:    responseFormat("rewrite", []property{{"prompt", stringSchema(1, maxRewriteChars)}}),
		maxTokens: rewriteMaxTokens,
	}, &answer)
	if err != nil {
		return "", st, err
	}
	prompt := capRunes(clean(answer.Prompt), maxRewriteChars)
	if prompt == "" {
		return "", st, fmt.Errorf("%w: empty prompt", ErrInvalid)
	}
	return prompt, st, nil
}

// Profile folds turns into a person's compact profile of at most 1200 characters.
func (c *Client) Profile(ctx context.Context, in ProfileInput) (string, Stats, error) {
	if !c.Enabled() {
		return "", Stats{}, ErrDisabled
	}
	turns := renderTurns(in.Turns)
	if len(turns) == 0 {
		return "", Stats{}, fmt.Errorf("%w: no turns", ErrInvalid)
	}
	current := clean(in.Current)
	var none string
	fit(c.cfg.MaxInputChars, &none, &turns, &current)

	var answer struct {
		Profile string `json:"profile"`
	}
	st, err := c.run(ctx, call{
		kind:      "profile",
		timeout:   c.cfg.ProfileTimeout,
		wait:      true,
		system:    profileSystem,
		user:      block("current profile", current) + block("turns", strings.Join(turns, "\n\n")),
		format:    responseFormat("profile", []property{{"profile", stringSchema(1, maxProfileChars)}}),
		maxTokens: profileMaxTokens,
	}, &answer)
	if err != nil {
		return "", st, err
	}
	profile := capRunes(clean(answer.Profile), maxProfileChars)
	if profile == "" {
		return "", st, fmt.Errorf("%w: empty profile", ErrInvalid)
	}
	return profile, st, nil
}

func checkRequest(raw string, limit int) (string, int, error) {
	request := clean(raw)
	if request == "" {
		return "", 0, fmt.Errorf("%w: empty request", ErrInvalid)
	}
	if len(request) > limit {
		return "", 0, fmt.Errorf("%w: request of %d bytes is above the input cap of %d", ErrInvalid, len(request), limit)
	}
	return request, limit - len(request), nil
}

func lines(items []string) []string {
	var out []string
	for _, item := range items {
		if line := oneLine(item, recentItemMax); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func renderTurns(turns []Turn) []string {
	sorted := slices.Clone(turns)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })
	var out []string
	for _, t := range sorted {
		q := text.Truncate(clean(t.Question), turnQuestionMax)
		if q == "" {
			continue
		}
		entry := "asked: " + q
		if !t.At.IsZero() {
			entry = "[" + t.At.UTC().Format("2006-01-02 15:04") + "] " + entry
		}
		if a := text.Truncate(clean(t.Answer), turnAnswerMax); a != "" {
			entry += "\nanswered: " + a
		}
		out = append(out, entry)
	}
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
