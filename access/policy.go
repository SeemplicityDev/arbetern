package access

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// PolicyKey is the state key of the org guardrail document.
const PolicyKey = "policy/guardrail.json"

const (
	RoleAccessAdmin    = "access_admin"
	RoleProjectAdmin   = "project_admin"
	RoleConnectorAdmin = "connector_admin"
	RoleStateViewer    = "state_viewer"
	RoleWorkflowAdmin  = "workflow_admin"
	RoleDashboardAdmin = "dashboard_admin"
	RoleSkillAdmin     = "skill_admin"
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
	Read  []string `json:"read,omitempty"`
	Write []string `json:"write,omitempty"`
	// Channels, when set, are the only Slack channels the service may write to.
	Channels []string `json:"channels,omitempty"`
	Trigger  []string `json:"trigger,omitempty"`
	Owner    string   `json:"owner,omitempty"`
}

var (
	groupIDRe     = regexp.MustCompile(`^S[A-Z0-9]{2,}$`)
	userIDRe      = regexp.MustCompile(`^[UW][A-Z0-9]{2,}$`)
	channelIDRe   = regexp.MustCompile(`^[CGD][A-Z0-9]{2,}$`)
	domainRe      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	localPartRe   = regexp.MustCompile(`^[^\s@*]+$`)
	integrationRe = regexp.MustCompile(`^(mcp:)?[a-z0-9][a-z0-9_-]{0,62}$`)
	serviceRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,126}$`)
	toolRe        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)
)

var roleNames = []string{RoleAccessAdmin, RoleProjectAdmin, RoleConnectorAdmin, RoleStateViewer, RoleWorkflowAdmin, RoleDashboardAdmin, RoleSkillAdmin}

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

func checkChannels(where string, ids []string) error {
	for _, id := range ids {
		if !channelIDRe.MatchString(id) {
			return fmt.Errorf("%s: %q is not a Slack channel id (C…, G… or D…, upper case)", where, id)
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
		if err := checkChannels("services."+name+".channels", rule.Channels); err != nil {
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
			out.Services[name] = ServiceRule{Read: slices.Clone(r.Read), Write: slices.Clone(r.Write), Channels: slices.Clone(r.Channels), Trigger: slices.Clone(r.Trigger), Owner: r.Owner}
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
