package harness

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/planner"
)

const (
	tierFast    = "fast"
	tierGeneral = "general"
	tierCode    = "code"
	tierHeavy   = "heavy"

	maxSkills           = 4
	groupDescriptionMax = 200
)

var alwaysOffered = []string{"arbetern", "slack"}

var repoWork = regexp.MustCompile(`(?i)\b(pull requests?|prs?|git (clone|commit|push|rebase|checkout|diff|log)|repos?|repository|repositories|codebase|source code|refactor|failing (build|tests?)|unit tests?|helm)\b|github\.com/[\w.-]+/[\w.-]+/(pull|blob|tree|commit|compare)/`)

// Compiler builds harnesses; the planner shapes them and the grant decides what they may hold.
type Compiler struct {
	planner *planner.Client
	models  Models
	narrow  bool
}

// NewCompiler returns a compiler; a nil or disabled planner means every harness is the default one.
func NewCompiler(p *planner.Client, m Models) *Compiler {
	return &Compiler{planner: p, models: m}
}

// NarrowTools lets the planner's tool groups cut down the tools a session is offered; without it every allowed tool is offered.
func (c *Compiler) NarrowTools(on bool) { c.narrow = on }

type choice struct {
	skills []string
	groups []string
	tier   string
}

// Compile builds a new interactive session's harness and prompt, falling back to the default; the inference is nil when the planner was not asked.
func (c *Compiler) Compile(ctx context.Context, r Request) (Harness, Prompt, *Inference) {
	if strings.TrimSpace(r.Text) == "" {
		h, p := c.Static(r)
		return h, p, nil
	}
	tools := allowedTools(r.Grant, r.Tools)
	skills := eligibleSkills(r)
	plan, trace, err := c.planner.Plan(ctx, planner.PlanInput{
		Request: r.Text,
		Thread:  r.Thread,
		Recent:  r.Recent,
		Catalog: c.catalog(skills, tools),
	})
	if err != nil {
		h := c.assemble(r, tools, skills, choice{}, SourceDefault)
		h.Notes = append(h.Notes, fallbackNote(err))
		return h, verbatim(r.Text), failed(trace, err)
	}
	picked := choice{skills: plan.Skills, groups: plan.ToolGroups, tier: plan.Model}
	p := rewritten(plan.Prompt, r.Text)
	return c.assemble(r, tools, skills, picked, SourcePlanner), p, used(trace, p)
}

// FollowUp rewrites a follow-up, or keeps the person's words when the planner fails; the inference is nil when the planner was not asked.
func (c *Compiler) FollowUp(ctx context.Context, r Request, lastExchange string) (Prompt, *Inference) {
	text, trace, err := c.planner.Rewrite(ctx, planner.RewriteInput{Request: r.Text, LastExchange: lastExchange})
	if err != nil {
		return verbatim(r.Text), failed(trace, err)
	}
	p := rewritten(text, r.Text)
	return p, used(trace, p)
}

// Static builds a harness without the planner, from the request's pin, for workflows, dashboards and projects.
func (c *Compiler) Static(r Request) (Harness, Prompt) {
	h := c.assemble(r, allowedTools(r.Grant, r.Tools), eligibleSkills(r), choice{}, SourceDefault)
	return h, verbatim(r.Text)
}

func (c *Compiler) assemble(r Request, tools []Tool, skills []Skill, ch choice, source string) Harness {
	h := Harness{
		Instructions: r.Instructions,
		Context:      contextSection(r),
		Brief:        clean(r.Profile, maxBriefRunes), // the session's supervisor puts its own heading above it
		Tools:        toolNames(c.offered(tools, ch.groups)),
		Model:        c.model(ch.tier),
		Size:         defaultSize(r.Text), // the pod starts from Static before any plan exists, so a plan never sizes it
		Source:       source,
	}
	ids := ch.skills
	if r.Pin != nil {
		ids = append(slices.Clone(r.Pin.Skills), ids...)
		for _, id := range r.Pin.Skills {
			if !hasSkill(skills, id) {
				h.Notes = append(h.Notes, fmt.Sprintf("Pinned skill %q was left out: it does not exist or this run may not use it.", oneLine(id, maxFieldRunes)))
			}
		}
		if r.Pin.Size == Code {
			h.Size = Code
		}
		if m := c.pinnedModel(r.Pin.Model); m != "" {
			h.Model = m
		}
	}
	h.Skills = pickSkills(skills, ids)
	if r.Pin != nil {
		for _, id := range r.Pin.Skills {
			if hasSkill(skills, id) && !hasSkill(h.Skills, id) {
				h.Notes = append(h.Notes, fmt.Sprintf("Pinned skill %q was left out: a session loads at most %d skills.", oneLine(id, maxFieldRunes), maxSkills))
			}
		}
	}
	return h
}

func (c *Compiler) model(tier string) string {
	id := map[string]string{tierFast: c.models.Fast, tierCode: c.models.Code, tierHeavy: c.models.Heavy}[tier]
	if id == "" {
		return c.models.General
	}
	return id
}

func (c *Compiler) pinnedModel(pin string) string {
	pin = oneLine(pin, maxFieldRunes)
	if slices.Contains([]string{tierFast, tierGeneral, tierCode, tierHeavy}, pin) {
		return c.model(pin)
	}
	if llm.KnownModel(pin) {
		return llm.AnthropicModel(pin)
	}
	return pin
}

func (c *Compiler) catalog(skills []Skill, tools []Tool) planner.Catalog {
	var cat planner.Catalog
	for _, s := range skills {
		desc := s.Description
		if desc == "" {
			desc = s.Name
		}
		cat.Skills = append(cat.Skills, planner.Option{ID: s.ID, Description: desc})
	}
	names := map[string][]string{}
	var order []string
	for _, t := range tools {
		if !c.narrow || slices.Contains(alwaysOffered, t.Integration) {
			continue
		}
		if _, ok := names[t.Integration]; !ok {
			order = append(order, t.Integration)
		}
		names[t.Integration] = append(names[t.Integration], t.Name)
	}
	for _, integration := range order {
		cat.ToolGroups = append(cat.ToolGroups, planner.Option{ID: integration, Description: oneLine(strings.Join(names[integration], ", "), groupDescriptionMax)})
	}
	tiers := []struct{ id, model, desc string }{
		{tierFast, c.models.Fast, "a greeting or one quick lookup"},
		{tierGeneral, c.models.General, "a task with a few steps, such as a summary, a draft or a report from one source"},
		{tierCode, c.models.Code, "reading, reviewing or changing source code, pull requests, builds or tests"},
		{tierHeavy, c.models.Heavy, "an open-ended investigation that correlates several systems"},
	}
	for _, t := range tiers {
		if t.model != "" {
			cat.Models = append(cat.Models, planner.Option{ID: t.id, Description: t.desc})
		}
	}
	return cat
}

func allowedTools(g access.Grant, tools []Tool) []Tool {
	var out []Tool
	for _, t := range tools {
		action := access.Read
		if t.Write {
			action = access.Write
		}
		if t.Name != "" && g.Allows(t.Integration, action) {
			out = append(out, t)
		}
	}
	return out
}

func (c *Compiler) offered(tools []Tool, groups []string) []Tool {
	if !c.narrow {
		return tools
	}
	return narrow(tools, groups)
}

func narrow(tools []Tool, groups []string) []Tool {
	offered := false
	for _, t := range tools {
		if slices.Contains(groups, t.Integration) {
			offered = true
			break
		}
	}
	if !offered {
		return tools
	}
	var out []Tool
	for _, t := range tools {
		if slices.Contains(groups, t.Integration) || slices.Contains(alwaysOffered, t.Integration) {
			out = append(out, t)
		}
	}
	return out
}

func toolNames(tools []Tool) []string {
	out := []string{}
	for _, t := range tools {
		if !slices.Contains(out, t.Name) {
			out = append(out, t.Name)
		}
	}
	return out
}

func eligibleSkills(r Request) []Skill {
	var out []Skill
	for _, s := range r.Skills {
		if s.ID == "" || hasSkill(out, s.ID) || !readable(r.Grant, s.Integrations) || !inAudience(s.Audience, r.Subjects) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func readable(g access.Grant, integrations []string) bool {
	for _, integration := range integrations {
		if !g.Allows(integration, access.Read) {
			return false
		}
	}
	return true
}

func inAudience(audience, subjects []string) bool {
	if len(audience) == 0 {
		return true
	}
	for _, a := range audience {
		if slices.Contains(subjects, a) {
			return true
		}
	}
	return false
}

func hasSkill(skills []Skill, id string) bool {
	return slices.ContainsFunc(skills, func(s Skill) bool { return s.ID == id })
}

func pickSkills(eligible []Skill, ids []string) []Skill {
	var out []Skill
	for _, id := range ids {
		i := slices.IndexFunc(eligible, func(s Skill) bool { return s.ID == id })
		if i < 0 || hasSkill(out, id) {
			continue
		}
		out = append(out, eligible[i])
		if len(out) == maxSkills {
			break
		}
	}
	return out
}

func defaultSize(text string) Size {
	if repoWork.MatchString(text) {
		return Code
	}
	return Light
}

var fallbacks = []struct {
	err     error
	outcome string
	note    string
}{
	{planner.ErrDisabled, "", "The planner is switched off."},
	{planner.ErrBusy, OutcomeBusy, "The planner was busy."},
	{planner.ErrSlow, OutcomeSlow, "The planner did not answer in time."},
	{planner.ErrDown, OutcomeDown, "The planner is not reachable."},
	{planner.ErrInvalid, OutcomeInvalid, "The planner could not take this request, or its answer could not be used."},
	{nil, OutcomeCancelled, "The planner call was cancelled."},
}

func fallback(err error) (outcome, note string) {
	for _, f := range fallbacks {
		if f.err == nil || errors.Is(err, f.err) {
			return f.outcome, f.note
		}
	}
	return "", ""
}

func fallbackNote(err error) string {
	_, note := fallback(err)
	return note + " The default harness and the person's own words were used."
}

func used(t planner.Trace, p Prompt) *Inference {
	return &Inference{Trace: t, Outcome: OutcomeUsed, Rewrote: p.Rewritten}
}

func failed(t planner.Trace, err error) *Inference {
	outcome, _ := fallback(err)
	if outcome == "" {
		return nil
	}
	return &Inference{Trace: t, Outcome: outcome, Detail: err.Error()}
}
