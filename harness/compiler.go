package harness

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/planner"
)

// MaxSkills is how many skills a plan or a pin may give a session.
const MaxSkills = 4

const groupDescriptionMax = 200

var alwaysOffered = []string{"arbetern", "slack"}

// Models are the models on offer, as a lineup or a roster gives them.
type Models interface {
	Pick(work string, level int, cost func(model string) (float64, bool)) llm.Model
	Find(name string) (llm.Model, bool)
	Resolve(name string) (llm.Model, bool)
}

// Compiler builds harnesses; the planner routes and shapes them and the grant decides what they may hold.
type Compiler struct {
	planner *planner.Client
	models  Models
	cost    func(model string) (float64, bool)
	narrow  bool
}

// NewCompiler returns a compiler; without a planner every harness is the default one.
func NewCompiler(p *planner.Client, models Models, cost func(model string) (float64, bool)) *Compiler {
	return &Compiler{planner: p, models: models, cost: cost}
}

// NarrowTools lets the planner's tool groups cut down the tools a session is offered; without it every allowed tool is offered.
func (c *Compiler) NarrowTools(on bool) { c.narrow = on }

type seat struct {
	model  llm.Model
	source string
	size   Size
	effort string
	notes  []string
}

func work(size Size) string {
	if size == Code {
		return llm.WorkCode
	}
	return llm.WorkOther
}

func (c *Compiler) costFor(r Request) func(model string) (float64, bool) {
	if r.Covered == nil {
		return c.cost
	}
	return func(model string) (float64, bool) {
		switch {
		case r.Covered(model):
			return 0, true
		case c.cost == nil:
			return 0, false
		}
		return c.cost(model)
	}
}

func (c *Compiler) interactive(r Request, size Size, route planner.Route, source string) seat {
	st := seat{model: c.models.Pick(work(size), route.Level, c.costFor(r)), source: source, size: size}
	chosen, named := r.Model, r.Model
	if chosen == "" {
		named = route.Model
	}
	if m, ok := c.models.Find(named); ok {
		st.model = m
		if chosen != "" {
			st.source = ModelChosen
		}
	} else if named != "" {
		st.notes = append(st.notes, fmt.Sprintf("The model %q is not on offer, so one was picked for the request.", oneLine(named, maxFieldRunes)))
	}
	st.effort = st.model.EffortFor(route.Level, route.Effort)
	return st
}

func (c *Compiler) pinned(pin *Pin) seat {
	st := seat{source: ModelDefault, size: Light}
	if pin != nil && pin.Size == Code {
		st.size = Code
	}
	st.model = c.models.Pick(work(st.size), llm.LevelStandard, c.cost)
	if pin == nil || strings.TrimSpace(pin.Model) == "" {
		return st
	}
	if m, ok := c.models.Resolve(pin.Model); ok {
		st.model, st.source = m, ModelPinned
	} else {
		st.notes = append(st.notes, fmt.Sprintf("Pinned model %q is not on offer, so the default model was used.", oneLine(pin.Model, maxFieldRunes)))
	}
	return st
}

// Start routes a new interactive session to its model, effort and pod size; the inference is nil when the planner was not asked.
func (c *Compiler) Start(ctx context.Context, r Request) (Harness, *Inference) {
	st := c.interactive(r, Code, planner.Route{Level: llm.LevelStandard}, ModelDefault)
	var inf *Inference
	if strings.TrimSpace(r.Text) != "" {
		route, trace, err := c.planner.Route(ctx, planner.RouteInput{Request: r.Text, Thread: r.Thread})
		if err != nil {
			_, note := fallback(err)
			st.notes = append(st.notes, note+" The default model and a pod for any kind of work were used.")
			inf = failed(trace, err)
		} else {
			size := Light
			if route.Code {
				size = Code
			}
			st = c.interactive(r, size, route, ModelRouted)
			inf = &Inference{Trace: trace, Outcome: OutcomeUsed}
		}
	}
	skills, source, notes := unplanned(r)
	st.notes = append(st.notes, notes...)
	return c.assemble(r, allowedTools(r.Grant, r.Tools), skills, nil, source, st), inf
}

// Compile applies the planner's plan to a started session's harness and prompt; its model, effort and pod size stay. Pinned skills need no plan.
func (c *Compiler) Compile(ctx context.Context, r Request, started Harness) (Harness, Prompt, *Inference) {
	st := seat{
		model:  llm.Model{ID: started.Model, Name: started.ModelName, API: started.API, Context: started.MaxContext, Output: started.MaxOutput},
		source: started.ModelSource, size: started.Size, effort: started.Effort, notes: started.Notes,
	}
	tools := allowedTools(r.Grant, r.Tools)
	skills, source, _ := unplanned(r)
	if strings.TrimSpace(r.Text) == "" || source == SourcePinned {
		return c.assemble(r, tools, skills, nil, source, st), verbatim(r.Text), nil
	}
	plan, trace, err := c.planner.Plan(ctx, planner.PlanInput{
		Request: r.Text,
		Thread:  r.Thread,
		Recent:  r.Recent,
		Catalog: c.catalog(skills, tools),
	})
	if err != nil {
		_, note := fallback(err)
		st.notes = append(slices.Clone(st.notes), note+" The default harness and the person's own words were used.")
		return c.assemble(r, tools, skills, nil, source, st), verbatim(r.Text), failed(trace, err)
	}
	p := rewritten(plan.Prompt, r.Text)
	return c.assemble(r, tools, pickSkills(skills, plan.Skills), plan.ToolGroups, SourcePlanner, st), p, &Inference{Trace: trace, Outcome: OutcomeUsed, Rewrote: p.Rewritten}
}

// Static builds a harness without the planner, from the request's pin, for workflows, dashboards and projects.
func (c *Compiler) Static(r Request) (Harness, Prompt) {
	st := c.pinned(r.Pin)
	skills, notes := pinnedSkills(eligibleSkills(r), r.Pin.skills())
	st.notes = append(st.notes, notes...)
	return c.assemble(r, allowedTools(r.Grant, r.Tools), skills, nil, SourceDefault, st), verbatim(r.Text)
}

func (c *Compiler) assemble(r Request, tools []Tool, skills []Skill, groups []string, source string, st seat) Harness {
	offered, onRequest := c.split(tools, groups)
	return Harness{
		Instructions: r.Instructions,
		Context:      contextSection(r) + onRequestSection(onRequest),
		Brief:        clean(r.Profile, maxBriefRunes), // the session's supervisor puts its own heading above it
		Skills:       skills,
		Tools:        toolNames(offered),
		OnRequest:    toolNames(onRequest),
		Model:        st.model.ID,
		ModelName:    st.model.Name,
		ModelSource:  st.source,
		API:          st.model.API,
		Effort:       st.effort,
		MaxContext:   st.model.Context,
		MaxOutput:    st.model.Output,
		Size:         st.size,
		Source:       source,
		Notes:        slices.Clone(st.notes),
	}
}

func unplanned(r Request) (skills []Skill, source string, notes []string) {
	eligible := eligibleSkills(r)
	if ids := r.Pin.skills(); len(ids) > 0 {
		skills, notes = pinnedSkills(eligible, ids)
		return skills, SourcePinned, notes
	}
	// With no choice made nothing is left out: the session cannot ask for a skill it does not see.
	return eligible, SourceDefault, nil
}

func pinnedSkills(eligible []Skill, ids []string) (skills []Skill, notes []string) {
	skills = pickSkills(eligible, ids)
	for _, id := range ids {
		switch {
		case !hasSkill(eligible, id):
			notes = append(notes, fmt.Sprintf("Pinned skill %q was left out: it does not exist or this run may not use it.", oneLine(id, maxFieldRunes)))
		case !hasSkill(skills, id):
			notes = append(notes, fmt.Sprintf("Pinned skill %q was left out: a session loads at most %d pinned skills.", oneLine(id, maxFieldRunes), MaxSkills))
		}
	}
	return skills, notes
}

// UnusableSkills returns the pinned skills that do not exist or that the request's person may not use.
func UnusableSkills(r Request) []string {
	eligible := eligibleSkills(r)
	return slices.DeleteFunc(slices.Clone(r.Pin.skills()), func(id string) bool { return hasSkill(eligible, id) })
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
	if !c.narrow {
		return cat
	}
	for _, g := range toolGroups(tools) {
		if !slices.Contains(alwaysOffered, g.integration) {
			cat.ToolGroups = append(cat.ToolGroups, planner.Option{ID: g.integration, Description: oneLine(strings.Join(g.names, ", "), groupDescriptionMax)})
		}
	}
	return cat
}

type toolGroup struct {
	integration string
	names       []string
}

func toolGroups(tools []Tool) []toolGroup {
	var out []toolGroup
	for _, t := range tools {
		i := slices.IndexFunc(out, func(g toolGroup) bool { return g.integration == t.Integration })
		if i < 0 {
			i, out = len(out), append(out, toolGroup{integration: t.Integration})
		}
		out[i].names = append(out[i].names, t.Name)
	}
	return out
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

func (c *Compiler) split(tools []Tool, groups []string) (offered, onRequest []Tool) {
	if !c.narrow {
		return tools, nil
	}
	return narrow(tools, groups)
}

func narrow(tools []Tool, groups []string) (offered, onRequest []Tool) {
	// A choice that names no group of these tools is no choice: nothing is left out.
	if !slices.ContainsFunc(tools, func(t Tool) bool { return slices.Contains(groups, t.Integration) }) {
		return tools, nil
	}
	for _, t := range tools {
		if slices.Contains(groups, t.Integration) || slices.Contains(alwaysOffered, t.Integration) {
			offered = append(offered, t)
		} else {
			onRequest = append(onRequest, t)
		}
	}
	return offered, onRequest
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

func eligibleSkills(r Request) []Skill { return Eligible(r.Skills, r.Grant, r.Subjects) }

// Eligible returns the skills somebody with the grant is offered who matches the access subjects.
func Eligible(all []Skill, grant access.Grant, subjects []string) []Skill {
	var out []Skill
	for _, s := range all {
		if s.ID == "" || hasSkill(out, s.ID) || !readable(grant, s.Integrations) || !inAudience(s.Audience, subjects) {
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
		if len(out) == MaxSkills {
			break
		}
	}
	return out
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

// OutcomeOf names how a planner call ended; "" when the planner is switched off.
func OutcomeOf(err error) string {
	if err == nil {
		return OutcomeUsed
	}
	outcome, _ := fallback(err)
	return outcome
}

func failed(t planner.Trace, err error) *Inference {
	outcome, _ := fallback(err)
	if outcome == "" {
		return nil
	}
	return &Inference{Trace: t, Outcome: outcome, Detail: err.Error()}
}
