package access

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/store"
)

// PolicyKey is the state key of the org guardrail document.
const PolicyKey = "policy/guardrail.json"

const (
	RoleAccessAdmin     = "access_admin"
	RoleProjectAdmin    = "project_admin"
	RoleConnectorAdmin  = "connector_admin"
	RoleStateViewer     = "state_viewer"
	RoleAutomationAdmin = "automation_admin"
)

const (
	DerivedOff     = "off"
	DerivedShadow  = "shadow"
	DerivedEnforce = "enforce"
)

// SubjectAll names every full member of the workspace, never an external principal.
const SubjectAll = "*"

const (
	groupPrefix  = "group:"
	userPrefix   = "user:"
	emailPrefix  = "email:"
	domainPrefix = "domain:"
)

// Policy is the org guardrail: anything it does not list is denied.
type Policy struct {
	Version      int                    `json:"version"`
	UpdatedAt    time.Time              `json:"updated_at,omitzero"`
	UpdatedBy    string                 `json:"updated_by,omitempty"`
	Use          []string               `json:"use,omitempty"`
	Integrations map[string]Rule        `json:"integrations,omitempty"`
	Confirm      []string               `json:"confirm,omitempty"`
	Roles        map[string][]string    `json:"roles,omitempty"`
	Services     map[string]ServiceRule `json:"services,omitempty"`
	Derived      map[string]string      `json:"derived,omitempty"`
}

// Rule lists the subjects that may read or write one integration.
type Rule struct {
	Read  []string `json:"read,omitempty"`
	Write []string `json:"write,omitempty"`
}

// ServiceRule declares what a service principal may reach and who may trigger it.
type ServiceRule struct {
	Read    []string `json:"read,omitempty"`
	Write   []string `json:"write,omitempty"`
	Trigger []string `json:"trigger,omitempty"`
	Owner   string   `json:"owner,omitempty"`
}

var (
	groupIDRe     = regexp.MustCompile(`^S[A-Z0-9]{2,}$`)
	userIDRe      = regexp.MustCompile(`^[UW][A-Z0-9]{2,}$`)
	domainRe      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	localPartRe   = regexp.MustCompile(`^[^\s@*]+$`)
	integrationRe = regexp.MustCompile(`^(mcp:)?[a-z0-9][a-z0-9_-]{0,62}$`)
	serviceRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,126}$`)
	toolRe        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)
)

var roleNames = []string{RoleAccessAdmin, RoleProjectAdmin, RoleConnectorAdmin, RoleStateViewer, RoleAutomationAdmin}

func asciiLower(s string) string {
	// strings.ToLower folds U+212A and U+0130 onto ASCII letters, which would make two different addresses equal.
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

func validEmail(addr string) bool {
	local, domain, ok := strings.Cut(asciiLower(addr), "@")
	return ok && localPartRe.MatchString(local) && domainRe.MatchString(domain)
}

func validSubject(s string) bool {
	if s == SubjectAll {
		return true
	}
	kind, value, ok := strings.Cut(s, ":")
	if !ok {
		return false
	}
	switch kind + ":" {
	case groupPrefix:
		return groupIDRe.MatchString(value)
	case userPrefix:
		return userIDRe.MatchString(value)
	case emailPrefix:
		return validEmail(value)
	case domainPrefix:
		return domainRe.MatchString(asciiLower(value))
	}
	return false
}

func checkSubjects(where string, subjects []string) error {
	for _, s := range subjects {
		if !validSubject(s) {
			return fmt.Errorf("%s: %q is not a subject (use *, group:<id>, user:<id>, email:<address> or domain:<domain>)", where, s)
		}
	}
	return nil
}

func checkIntegrations(where string, ids []string) error {
	for _, id := range ids {
		if !integrationRe.MatchString(id) {
			return fmt.Errorf("%s: %q is not an integration id", where, id)
		}
	}
	return nil
}

// Validate reports the first reason the policy cannot be stored.
func Validate(p Policy) error {
	if p.Version < 0 {
		return errors.New("version: must not be negative")
	}
	if err := checkSubjects("use", p.Use); err != nil {
		return err
	}
	for id, rule := range p.Integrations {
		if !integrationRe.MatchString(id) {
			return fmt.Errorf("integrations: %q is not an integration id", id)
		}
		if err := checkSubjects("integrations."+id+".read", rule.Read); err != nil {
			return err
		}
		if err := checkSubjects("integrations."+id+".write", rule.Write); err != nil {
			return err
		}
	}
	for _, tool := range p.Confirm {
		if !toolRe.MatchString(tool) {
			return fmt.Errorf("confirm: %q is not a tool name", tool)
		}
	}
	for role, subjects := range p.Roles {
		if role == RoleAccessAdmin {
			return fmt.Errorf("roles: %s comes from the deployment's bootstrap setting only and cannot be set in the policy", role)
		}
		if !slices.Contains(roleNames, role) {
			return fmt.Errorf("roles: %q is not a role", role)
		}
		if err := checkSubjects("roles."+role, subjects); err != nil {
			return err
		}
	}
	for name, rule := range p.Services {
		if strings.HasPrefix(name, ServicePrefix) || !serviceRe.MatchString(name) {
			return fmt.Errorf("services: %q is not a service name", name)
		}
		if err := checkIntegrations("services."+name+".read", rule.Read); err != nil {
			return err
		}
		if err := checkIntegrations("services."+name+".write", rule.Write); err != nil {
			return err
		}
		if err := checkSubjects("services."+name+".trigger", rule.Trigger); err != nil {
			return err
		}
	}
	for id, mode := range p.Derived {
		if !integrationRe.MatchString(id) {
			return fmt.Errorf("derived: %q is not an integration id", id)
		}
		if mode != DerivedOff && mode != DerivedShadow && mode != DerivedEnforce {
			return fmt.Errorf("derived.%s: %q is not a mode (use off, shadow or enforce)", id, mode)
		}
	}
	return nil
}

func (p Policy) clone() Policy {
	out := p
	out.Use = slices.Clone(p.Use)
	out.Confirm = slices.Clone(p.Confirm)
	if p.Integrations != nil {
		out.Integrations = make(map[string]Rule, len(p.Integrations))
		for id, r := range p.Integrations {
			out.Integrations[id] = Rule{Read: slices.Clone(r.Read), Write: slices.Clone(r.Write)}
		}
	}
	if p.Roles != nil {
		out.Roles = make(map[string][]string, len(p.Roles))
		for role, subjects := range p.Roles {
			out.Roles[role] = slices.Clone(subjects)
		}
	}
	if p.Services != nil {
		out.Services = make(map[string]ServiceRule, len(p.Services))
		for name, r := range p.Services {
			out.Services[name] = ServiceRule{Read: slices.Clone(r.Read), Write: slices.Clone(r.Write), Trigger: slices.Clone(r.Trigger), Owner: r.Owner}
		}
	}
	if p.Derived != nil {
		out.Derived = make(map[string]string, len(p.Derived))
		for id, mode := range p.Derived {
			out.Derived[id] = mode
		}
	}
	return out
}

func (p Policy) groups(extra []string) []string {
	seen := map[string]bool{}
	add := func(subjects []string) {
		for _, s := range subjects {
			if id, ok := strings.CutPrefix(s, groupPrefix); ok {
				seen[id] = true
			}
		}
	}
	add(extra)
	add(p.Use)
	for _, r := range p.Integrations {
		add(r.Read)
		add(r.Write)
	}
	for _, subjects := range p.Roles {
		add(subjects)
	}
	for _, r := range p.Services {
		add(r.Trigger)
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// SeedAgent is one agent-era allow-list; Emails only gated the web chat and is reported, not carried over.
type SeedAgent struct {
	ID     string
	Teams  []string
	Emails []string
}

// SeedList is one agent-era admin list.
type SeedList struct {
	Teams  []string
	Emails []string
}

// SeedInput carries the agent-era settings the first policy is built from.
type SeedInput struct {
	Agents          []SeedAgent
	Restricted      map[string][]string
	Open            []string
	Unattended      []string
	ProjectAdmins   SeedList
	ConnectorAdmins SeedList
	StateViewers    SeedList
	Confirm         []string
}

func listSubjects(teams, emails []string) (subjects, dropped []string) {
	for _, t := range teams {
		if groupIDRe.MatchString(t) {
			subjects = append(subjects, groupPrefix+t)
		} else {
			dropped = append(dropped, t)
		}
	}
	for _, raw := range emails {
		e := asciiLower(strings.TrimSpace(strings.TrimPrefix(raw, "@")))
		switch {
		case strings.HasPrefix(e, "@"):
			dropped = append(dropped, raw)
		case strings.Contains(e, "@"):
			if validEmail(e) {
				subjects = append(subjects, emailPrefix+e)
			} else {
				dropped = append(dropped, raw)
			}
		case domainRe.MatchString(e):
			subjects = append(subjects, domainPrefix+e)
		default:
			dropped = append(dropped, raw)
		}
	}
	return subjects, dropped
}

func common(a, b []string) []string {
	switch {
	case slices.Contains(a, SubjectAll):
		return b
	case slices.Contains(b, SubjectAll):
		return a
	}
	var out []string
	for _, s := range a {
		if slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}

// Seed builds the first policy from the agent-era Slack rules, never wider than they were, and notes what it left out.
func Seed(in SeedInput) (Policy, []string) {
	var notes []string
	note := func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }

	byAgent := map[string][]string{}
	var everyone []string
	for _, a := range in.Agents {
		subjects := []string{SubjectAll}
		if len(a.Teams) > 0 {
			var dropped []string
			if subjects, dropped = listSubjects(a.Teams, nil); len(dropped) > 0 {
				note("agent %q: team entries %q are not Slack group ids and were dropped", a.ID, dropped)
			}
		}
		switch {
		case len(a.Emails) == 0:
		case len(a.Teams) > 0:
			note("agent %q: email entries %q were not carried over: that list only gated the web chat, and in Slack the agent followed its teams; add email: or domain: subjects by hand for anyone who still needs access", a.ID, a.Emails)
		default:
			note("agent %q: email entries %q were not carried over: that list only gated the web chat, and in Slack the agent had no team restriction, so it stays open to every workspace member; narrow the policy by hand if that is too wide", a.ID, a.Emails)
		}
		byAgent[a.ID] = append(byAgent[a.ID], subjects...)
		everyone = append(everyone, subjects...)
	}

	role := func(name string, l SeedList) []string {
		subjects, dropped := listSubjects(l.Teams, l.Emails)
		if len(dropped) > 0 {
			note("role %s: entries %q name no group, address or domain and were dropped", name, dropped)
		}
		if len(subjects) == 0 {
			note("role %s: nobody is listed, so only bootstrap access admins hold it", name)
		}
		return normalize(subjects)
	}
	p := Policy{
		Use:          normalize(everyone),
		Integrations: map[string]Rule{},
		Roles: map[string][]string{
			RoleProjectAdmin:   role(RoleProjectAdmin, in.ProjectAdmins),
			RoleConnectorAdmin: role(RoleConnectorAdmin, in.ConnectorAdmins),
			RoleStateViewer:    role(RoleStateViewer, in.StateViewers),
		},
	}
	for _, raw := range in.Open {
		id := strings.ToLower(strings.TrimSpace(raw))
		if !integrationRe.MatchString(id) {
			note("integration %q: not an integration id, dropped", raw)
			continue
		}
		p.Integrations[id] = Rule{Read: p.Use, Write: p.Use}
	}
	restricted := map[string][]string{}
	for _, raw := range slices.Sorted(maps.Keys(in.Restricted)) {
		id := strings.ToLower(strings.TrimSpace(raw))
		if !integrationRe.MatchString(id) {
			note("integration %q: not an integration id, dropped", raw)
			continue
		}
		var subjects []string
		for _, agent := range in.Restricted[raw] {
			if _, ok := byAgent[agent]; !ok {
				note("integration %q: agent %q is not defined and grants nothing", raw, agent)
			}
			subjects = append(subjects, byAgent[agent]...)
		}
		subjects = normalize(subjects)
		if prev, ok := restricted[id]; ok {
			subjects = common(prev, subjects)
			note("integration %q: more than one restricted entry has this id; only subjects that every entry allows were kept", id)
		}
		restricted[id] = subjects
		p.Integrations[id] = Rule{Read: subjects, Write: subjects}
	}
	p.Services = seedServices(in, p, byAgent, note)
	for _, raw := range in.Confirm {
		tool := strings.TrimSpace(raw)
		if !toolRe.MatchString(tool) {
			note("confirm %q: not a tool name, dropped", raw)
			continue
		}
		p.Confirm = append(p.Confirm, tool)
	}
	p.Confirm = normalize(p.Confirm)
	return p.clone(), notes
}

func seedServices(in SeedInput, p Policy, byAgent map[string][]string, note func(string, ...any)) map[string]ServiceRule {
	everyAgent := map[string]bool{}
	for _, list := range [][]string{in.Open, in.Unattended} {
		for _, raw := range list {
			if id := strings.ToLower(strings.TrimSpace(raw)); integrationRe.MatchString(id) {
				everyAgent[id] = true
			}
		}
	}
	out := map[string]ServiceRule{}
	for _, a := range in.Agents {
		id := strings.ToLower(strings.TrimSpace(a.ID))
		if !serviceRe.MatchString(id) {
			note("agent %q: not usable as a service name, so its scheduled work has no principal to run as", a.ID)
			continue
		}
		reach := slices.Collect(maps.Keys(everyAgent))
		for raw, agents := range in.Restricted {
			if integration := strings.ToLower(strings.TrimSpace(raw)); slices.Contains(agents, a.ID) && integrationRe.MatchString(integration) {
				reach = append(reach, integration)
			}
		}
		reach = normalize(reach)
		out[id] = ServiceRule{Read: reach, Write: reach, Trigger: normalize(byAgent[a.ID])}
	}
	return out
}

// Install writes the first policy; it fails with ErrConflict when a document already exists.
func Install(ctx context.Context, b *store.Backend, p Policy) error {
	if b == nil {
		return errNoBackend
	}
	if err := Validate(p); err != nil {
		return fmt.Errorf("install policy: %w", err)
	}
	p.Version = 1
	p.UpdatedAt = time.Now().UTC()
	if p.UpdatedBy == "" {
		p.UpdatedBy = "seed"
	}
	if _, err := store.PutJSON(ctx, b, PolicyKey, p, store.Condition{IfNoneMatch: true}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("install policy: %w", ErrConflict)
		}
		return fmt.Errorf("install policy: %w", err)
	}
	return nil
}
