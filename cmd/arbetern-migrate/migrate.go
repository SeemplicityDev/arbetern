package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/internal/journal"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/mcp"
	"github.com/justmike1/arbetern/projects"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/skills"
)

const (
	actor              = "arbetern-migrate"
	oldProjectSessions = "project-sessions/"
	oldChatTranscripts = "chat/"
)

var projectWrites = []string{"github", "atlassian"}

type inputAgent struct {
	ID            string   `json:"id"`
	AllowedTeams  []string `json:"allowed_teams"`
	AllowedEmails []string `json:"allowed_emails"`
	SharedMemory  bool     `json:"shared_memory"`
}

func (a inputAgent) seed() access.SeedAgent {
	return access.SeedAgent{ID: a.ID, Teams: a.AllowedTeams, Emails: a.AllowedEmails}
}

type inputList struct {
	Teams  []string `json:"teams"`
	Emails []string `json:"emails"`
}

func (l inputList) seed() access.SeedList { return access.SeedList{Teams: l.Teams, Emails: l.Emails} }

type input struct {
	Agents                 []inputAgent        `json:"agents"`
	RestrictedIntegrations map[string][]string `json:"restricted_integrations"`
	OpenIntegrations       []string            `json:"open_integrations"`
	UnattendedIntegrations []string            `json:"unattended_integrations"`
	ProjectAdmins          inputList           `json:"project_admins"`
	ConnectorAdmins        inputList           `json:"connector_admins"`
	StateViewers           inputList           `json:"state_viewers"`
	Confirm                []string            `json:"confirm"`
}

func (in input) check() error {
	if len(in.Agents) == 0 {
		return errors.New("agents: at least one agent is required, or the policy would admit nobody")
	}
	seen := map[string]bool{}
	for _, a := range in.Agents {
		switch {
		case !store.LabelRe.MatchString(a.ID):
			return fmt.Errorf("agents: %q is not an agent id (lower-case letters, digits and dashes)", a.ID)
		case a.ID == projects.DefaultRunAs:
			return fmt.Errorf("agents: %q is the name of the service principal projects run as", a.ID)
		case seen[a.ID]:
			return fmt.Errorf("agents: %q is listed twice", a.ID)
		}
		seen[a.ID] = true
	}
	return nil
}

func (in input) seed() access.SeedInput {
	out := access.SeedInput{
		Restricted:      in.RestrictedIntegrations,
		Open:            in.OpenIntegrations,
		Unattended:      in.UnattendedIntegrations,
		ProjectAdmins:   in.ProjectAdmins.seed(),
		ConnectorAdmins: in.ConnectorAdmins.seed(),
		StateViewers:    in.StateViewers.seed(),
		Confirm:         in.Confirm,
	}
	for _, a := range in.Agents {
		out.Agents = append(out.Agents, a.seed())
	}
	return out
}

type options struct {
	apply     bool
	dropChats bool
	indexed   bool
}

type connectorRule struct {
	integration string
	name        string
	subjects    []string
	services    []string
}

type migration struct {
	b   *store.Backend
	in  input
	opt options
	out io.Writer
	now time.Time

	notes     []string
	subjects  map[string][]string
	policy    access.Policy
	stored    *access.Policy
	installed bool
	rules     []connectorRule
	byHand    int
}

func (m *migration) say(format string, args ...any) {
	_, _ = fmt.Fprintf(m.out, "  "+format+"\n", args...)
}

func (m *migration) will(done, planned string) string {
	if m.opt.apply {
		return done
	}
	return planned
}

func union(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (m *migration) agentIDs() []string {
	ids := make([]string, 0, len(m.in.Agents))
	for _, a := range m.in.Agents {
		ids = append(ids, a.ID)
	}
	return ids
}

func (m *migration) subjectsOf(agents []string) (subjects, known, unknown []string) {
	for _, id := range agents {
		s, ok := m.subjects[strings.ToLower(strings.TrimSpace(id))]
		if !ok {
			unknown = append(unknown, id)
			continue
		}
		known = append(known, strings.ToLower(strings.TrimSpace(id)))
		subjects = append(subjects, s...)
	}
	return union(subjects), union(known), unknown
}

// Connector rules go into the policy before step 1 installs it, so the policy is written once and never edited afterwards.
func (m *migration) plan(ctx context.Context) error {
	m.policy, m.notes = access.Seed(m.in.seed())
	m.subjects = map[string][]string{}
	for _, a := range m.in.Agents {
		alone, _ := access.Seed(access.SeedInput{Agents: []access.SeedAgent{a.seed()}})
		m.subjects[a.ID] = alone.Use
	}

	reach := slices.Collect(maps.Keys(m.policy.Integrations))
	for _, svc := range m.policy.Services {
		reach = append(reach, svc.Read...)
	}
	reach = union(reach)
	runner := access.ServiceRule{Read: reach}
	for _, id := range projectWrites {
		if slices.Contains(reach, id) {
			runner.Write = append(runner.Write, id)
		}
	}

	connectors, err := mcp.New(ctx, m.b)
	if err != nil {
		return err
	}
	stored := map[string]bool{}
	for _, c := range connectors.List() {
		stored[c.ID] = true
		agents := c.LegacyAgents
		if len(agents) == 0 {
			agents = m.agentIDs()
		}
		subjects, known, unknown := m.subjectsOf(agents)
		if len(unknown) > 0 {
			m.notes = append(m.notes, fmt.Sprintf("connector %q (%s): agents %q are not in the input file and grant nothing", c.Name, c.ID, unknown))
		}
		rule := connectorRule{integration: commands.ConnectorPolicy(c.ID, false).Integration, name: c.Name, subjects: subjects, services: known}
		m.rules = append(m.rules, rule)
		m.policy.Integrations[rule.integration] = access.Rule{Read: subjects, Write: subjects}
		for _, name := range known {
			svc := m.policy.Services[name]
			svc.Read, svc.Write = union(svc.Read, []string{rule.integration}), union(svc.Write, []string{rule.integration})
			m.policy.Services[name] = svc
		}
	}

	objs, err := m.b.List(ctx, projects.Prefix)
	if err != nil {
		return err
	}
	for _, o := range objs {
		if !store.FlatKeyRe.MatchString(strings.TrimPrefix(o.Key, projects.Prefix)) {
			continue
		}
		p, _, err := store.GetJSON[projects.Project](ctx, m.b, o.Key)
		if err != nil {
			return err
		}
		if runAs := cmp.Or(p.RunAs, projects.DefaultRunAs); runAs != projects.DefaultRunAs {
			if _, declared := m.policy.Services[runAs]; !declared {
				m.notes = append(m.notes, fmt.Sprintf("project %q (%s): runs as %q, which is not an agent of the input file; it cannot start until the policy declares that service", p.Name, p.ID, runAs))
			}
			continue
		}
		// A project names its connectors, so its default principal has to reach them or their tools vanish from its sessions.
		for _, id := range p.Connectors {
			if integration := commands.ConnectorPolicy(id, false).Integration; stored[id] {
				runner.Read, runner.Write = union(runner.Read, []string{integration}), union(runner.Write, []string{integration})
			}
		}
	}
	m.policy.Services[projects.DefaultRunAs] = runner
	m.policy.Version, m.policy.UpdatedBy = 1, actor
	if err := access.Validate(m.policy); err != nil {
		return fmt.Errorf("the policy built from the input file is not valid: %w", err)
	}

	m.stored, _, err = store.GetJSON[access.Policy](ctx, m.b, access.PolicyKey)
	if errors.Is(err, store.ErrNotFound) {
		m.stored, err = nil, nil
	}
	return err
}

func (m *migration) installPolicy(ctx context.Context) (int, error) {
	for _, note := range m.notes {
		m.say("note: %s", note)
	}
	if m.stored != nil {
		m.say("a policy already exists (version %d, last saved by %s): left as it is", m.stored.Version, m.stored.UpdatedBy)
		return 0, nil
	}
	m.say("%s the first policy: %d subject(s) may use the assistant, %d integration rule(s), %d service principal(s) (%s), %d tool(s) to confirm",
		m.will("installing", "would install"), len(m.policy.Use), len(m.policy.Integrations), len(m.policy.Services),
		strings.Join(slices.Sorted(maps.Keys(m.policy.Services)), ", "), len(m.policy.Confirm))
	if !m.opt.apply {
		doc, err := json.MarshalIndent(m.policy, "  ", "  ")
		if err != nil {
			return 0, err
		}
		m.say("%s", doc)
		return 1, nil
	}
	if err := access.Install(ctx, m.b, m.policy); err != nil {
		return 0, err
	}
	m.installed = true
	return 1, nil
}

func (m *migration) openSkills(ctx context.Context) (int, error) {
	reg, err := skills.New(ctx, m.b)
	if err != nil {
		return 0, err
	}
	var errs []error
	stored, changed := 0, 0
	for _, s := range reg.List() {
		if s.Kind != skills.KindCustom {
			continue
		}
		stored++
		if len(s.LegacyAgents) == 0 || len(s.Audience) > 0 {
			continue
		}
		audience, _, unknown := m.subjectsOf(s.LegacyAgents)
		if len(unknown) > 0 {
			m.say("note: skill %q (%s): agents %q are not in the input file and add nobody", s.Name, s.ID, unknown)
		}
		if len(audience) == 0 {
			m.byHand++
			m.say("by hand: skill %q (%s) stays hidden, its agents %q were open to nobody known; set its audience in the console", s.Name, s.ID, s.LegacyAgents)
			continue
		}
		m.say("skill %q (%s): agents %q -> audience %q", s.Name, s.ID, s.LegacyAgents, audience)
		if m.opt.apply {
			if _, err := reg.Update(ctx, s.ID, skills.Patch{Audience: &audience}); err != nil {
				errs = append(errs, fmt.Errorf("skill %s: %w", s.ID, err))
				continue
			}
		}
		changed++
	}
	m.say("%d stored skill(s), %d %s an audience", stored, changed, m.will("given", "would get"))
	return changed, errors.Join(errs...)
}

func (m *migration) connectorRules(context.Context) (int, error) {
	if len(m.rules) == 0 {
		m.say("no stored connectors")
		return 0, nil
	}
	describe := func(r connectorRule) string {
		return fmt.Sprintf("%s (%q): read and write for %q, in the reach of service(s) %q", r.integration, r.name, r.subjects, r.services)
	}
	if m.stored == nil {
		if m.opt.apply && !m.installed {
			return 0, errors.New("the policy of step 1 was not installed, so no connector has a rule")
		}
		for _, r := range m.rules {
			m.say("%s", describe(r))
		}
		m.say("%d connector rule(s) %s the policy of step 1", len(m.rules), m.will("installed with", "would be installed with"))
		return len(m.rules), nil
	}
	missing := 0
	for _, r := range m.rules {
		var lacking []string
		for _, name := range r.services {
			if svc, ok := m.stored.Services[name]; !ok || !slices.Contains(svc.Write, r.integration) {
				lacking = append(lacking, name)
			}
		}
		_, ruled := m.stored.Integrations[r.integration]
		if ruled && len(lacking) == 0 {
			continue
		}
		missing++
		r.services = lacking
		if ruled {
			m.say("by hand: %s has a rule, but is missing from the reach of service(s) %q", r.integration, lacking)
		} else {
			m.say("by hand: add %s", describe(r))
		}
	}
	m.byHand += missing
	m.say("%d connector(s), %d not covered by the stored policy; that policy is not edited here", len(m.rules), missing)
	return 0, nil
}

func (m *migration) mergeMemory(ctx context.Context) (int, error) {
	for _, a := range m.in.Agents {
		if a.SharedMemory {
			m.say("note: agent %q shared memory between its users; memory is per person now and nothing is shared", a.ID)
		}
	}
	res, err := commands.MergeUserContext(ctx, m.b, m.opt.indexed, m.opt.apply)
	m.say("%d person(s) with %d per-agent document(s): %d turn(s) kept under %q, %d older turn(s) over the limits dropped",
		res.Users, res.Sources, res.Entries, commands.UserContextLabel, res.Dropped)
	if m.opt.apply {
		m.say("%d merged document(s) written, %d per-agent document(s) deleted", res.Written, res.Removed)
		return res.Removed, err
	}
	return res.Sources, err
}

func oldSession(key string) bool {
	id, _, _ := strings.Cut(strings.TrimPrefix(key, sessions.Prefix), "/")
	return !sessions.ValidID(strings.TrimSuffix(id, ".json"))
}

func (m *migration) dropLeftovers(ctx context.Context) (int, error) {
	groups := []struct {
		what, prefix string
		old          func(string) bool
		keep         bool
	}{
		{"thread session document(s) of the old chat loop", sessions.Prefix, oldSession, false},
		{"project session binding(s)", oldProjectSessions, nil, false},
		{"in-flight journal entr(ies) of the old runtime", journal.Prefix, nil, false},
		{"web chat transcript(s)", oldChatTranscripts, nil, !m.opt.dropChats},
	}
	var errs []error
	total := 0
	for _, g := range groups {
		objs, err := m.b.List(ctx, g.prefix)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var keys []string
		for _, o := range objs {
			if strings.HasPrefix(o.Key, g.prefix) && (g.old == nil || g.old(o.Key)) {
				keys = append(keys, o.Key)
			}
		}
		if g.keep {
			m.say("%s: %d %s kept (-drop-chats deletes them)", g.prefix, len(keys), g.what)
			continue
		}
		deleted := 0
		for _, key := range keys {
			if m.opt.apply {
				if err := m.b.Delete(ctx, key, ""); err != nil {
					errs = append(errs, err)
					continue
				}
			}
			deleted++
		}
		m.say("%s: %d %s, %d %s; %d other object(s) left alone", g.prefix, len(keys), g.what, deleted, m.will("deleted", "would be deleted"), len(objs)-len(keys))
		total += deleted
	}
	return total, errors.Join(errs...)
}

func (m *migration) requeueTasks(ctx context.Context) (int, error) {
	objs, err := m.b.List(ctx, projects.StatePrefix)
	if err != nil {
		return 0, err
	}
	var errs []error
	ledgers, total := 0, 0
	for _, o := range objs {
		id, name, _ := strings.Cut(strings.TrimPrefix(o.Key, projects.StatePrefix), "/")
		if name != "ledger.json" {
			continue
		}
		ledgers++
		led, tag, err := store.GetJSON[projects.Ledger](ctx, m.b, o.Key)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		n := led.ResetInFlight("the runner was replaced", m.now)
		if n == 0 {
			continue
		}
		if m.opt.apply {
			if _, err := store.PutJSON(ctx, m.b, o.Key, led, store.Condition{IfMatch: tag}); err != nil {
				errs = append(errs, fmt.Errorf("project %s: %w", id, err))
				continue
			}
		}
		m.say("project %s: %d task(s) or round(s) %s", id, n, m.will("requeued", "would be requeued"))
		total += n
	}
	m.say("%d ledger(s), %d mid-flight task(s) or round(s) %s without counting the attempt", ledgers, total, m.will("requeued", "would be requeued"))
	return total, errors.Join(errs...)
}

func run(ctx context.Context, b *store.Backend, in input, opt options, out io.Writer) error {
	if !opt.apply {
		b = b.ReadOnly()
	}
	m := &migration{b: b, in: in, opt: opt, out: out, now: time.Now().UTC()}
	_, _ = fmt.Fprintf(out, "%s\n", m.will("Applying the migration.", "Dry run: nothing is written. Pass -apply to perform it."))
	if err := m.plan(ctx); err != nil {
		return fmt.Errorf("reading the state: %w", err)
	}
	steps := []struct {
		name string
		do   func(context.Context) (int, error)
	}{
		{"Access policy", m.installPolicy},
		{"Skills", m.openSkills},
		{"MCP connectors", m.connectorRules},
		{"Memory", m.mergeMemory},
		{"Leftovers of the old runtime", m.dropLeftovers},
		{"Projects", m.requeueTasks},
	}
	var summary []string
	changes, failed := 0, 0
	for i, s := range steps {
		_, _ = fmt.Fprintf(out, "\n%d. %s\n", i+1, s.name)
		n, err := s.do(ctx)
		changes += n
		line := fmt.Sprintf("%d. %-29s %d change(s)", i+1, s.name, n)
		if err != nil {
			failed++
			m.say("FAILED: %v", err)
			line += ", FAILED"
		}
		summary = append(summary, line)
	}

	_, _ = fmt.Fprintf(out, "\nSummary\n")
	for _, line := range summary {
		m.say("%s", line)
	}
	switch {
	case changes == 0:
		m.say("Nothing to change: the state is already migrated.")
	case opt.apply:
		m.say("%d change(s) made.", changes)
	default:
		m.say("%d change(s) would be made; nothing was written.", changes)
	}
	if m.byHand > 0 {
		m.say("%d item(s) marked \"by hand\" above need a person.", m.byHand)
	}
	if opt.apply {
		audit := access.NewAudit(b)
		audit.Record(access.Entry{
			At: m.now, Kind: access.AuditPolicy, Principal: actor, Allowed: failed == 0,
			Detail: fmt.Sprintf("state migrated from the agent model: %d change(s), %d step(s) failed", changes, failed),
		})
		if err := audit.Flush(ctx); err != nil {
			failed++
			m.say("FAILED: audit entry: %v", err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d step(s) failed", failed)
	}
	return nil
}
