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

var repoWork = regexp.MustCompile(`(?i)\b(pull requests?|(open|create|raise) a pr|git (clone|commit|push|rebase|checkout|diff|log)|repos?|repository|repositories|codebase|source code|refactor|failing (build|tests?)|unit tests?)\b`)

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
	size   Size
	brief  string
}

// Compile builds the harness and prompt for a new interactive session, falling back to the default harness when the planner cannot help.
func (c *Compiler) Compile(ctx context.Context, r Request) (Harness, Prompt) {
	if strings.TrimSpace(r.Text) == "" {
		return c.Static(r)
	}
	tools := allowedTools(r.Grant, r.Tools)
	skills := eligibleSkills(r)
	plan, _, err := c.planner.Plan(ctx, planner.PlanInput{
		Request: r.Text,
		Thread:  r.Thread,
		Profile: r.Profile,
		Recent:  r.Recent,
		Catalog: c.catalog(skills, tools),
	})
	if err != nil {
		h := c.assemble(r, tools, skills, choice{size: defaultSize(r.Text)}, SourceDefault)
		h.Notes = append(h.Notes, fallbackNote(err))
		return h, verbatim(r.Text)
	}
	picked := choice{skills: plan.Skills, groups: plan.ToolGroups, tier: plan.Model, size: Size(plan.Size), brief: plan.Brief}
	return c.assemble(r, tools, skills, picked, SourcePlanner), rewritten(plan.Prompt, r.Text)
}

// FollowUp rewrites a message in a running session; on any planner error the person's words go through unchanged.
func (c *Compiler) FollowUp(ctx context.Context, r Request, lastExchange string) Prompt {
	text, _, err := c.planner.Rewrite(ctx, planner.RewriteInput{Request: r.Text, LastExchange: lastExchange, Profile: r.Profile})
	if err != nil {
		return verbatim(r.Text)
	}
	return rewritten(text, r.Text)
}

// Static builds a harness without the planner, from the request's pin, for workflows, dashboards and projects.
func (c *Compiler) Static(r Request) (Harness, Prompt) {
	h := c.assemble(r, allowedTools(r.Grant, r.Tools), eligibleSkills(r), choice{size: defaultSize(r.Text)}, SourceDefault)
	return h, verbatim(r.Text)
}

func (c *Compiler) assemble(r Request, tools []Tool, skills []Skill, ch choice, source string) Harness {
	h := Harness{
		Instructions: r.Instructions,
		Context:      contextSection(r),
		Brief:        briefSection(ch.brief),
		Tools:        toolNames(c.offered(tools, ch.groups)),
		Model:        c.model(ch.tier),
		Size:         Light,
		Source:       source,
	}
	if ch.size == Code {
		h.Size = Code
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
	cat := planner.Catalog{
		Sizes: []planner.Option{
			{ID: string(Light), Description: "questions, lookups and reports answered through tools"},
			{ID: string(Code), Description: "work inside a repository checkout: reading many files, running or changing code"},
		},
	}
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
		if slices.Contains(alwaysOffered, t.Integration) {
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
		{tierGeneral, c.models.General, "a task with a few steps: a summary, an explanation, a draft, a report from one source"},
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

func fallbackNote(err error) string {
	const tail = " The default harness and the person's own words were used."
	switch {
	case errors.Is(err, planner.ErrDisabled):
		return "The planner is switched off." + tail
	case errors.Is(err, planner.ErrBusy):
		return "The planner was busy." + tail
	case errors.Is(err, planner.ErrSlow):
		return "The planner did not answer in time." + tail
	case errors.Is(err, planner.ErrDown):
		return "The planner is not reachable." + tail
	case errors.Is(err, planner.ErrInvalid):
		return "The planner could not take this request, or its answer could not be used." + tail
	}
	return "The planner call was cancelled." + tail
}
