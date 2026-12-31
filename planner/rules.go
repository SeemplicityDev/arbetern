package planner

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/justmike1/arbetern/llm"
)

// Every rule makes the instructions longer that a planner reads anew after each restart.
const (
	maxRules        = 10
	maxRuleExamples = 3
	ruleTextMax     = 160

	noRule = "none"
)

// Rule routes the requests it describes the way a deployment wants; what it leaves out follows from the route.
type Rule struct {
	When     string   `json:"when"`
	Examples []string `json:"examples,omitempty"`
	Level    int      `json:"level,omitempty"`
	Model    string   `json:"model,omitempty"`
	Effort   string   `json:"effort,omitempty"`
}

// ParseRules reads rules from their JSON form; empty input gives none.
func ParseRules(raw string) ([]Rule, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var rules []Rule
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rules); err != nil {
		return nil, fmt.Errorf("not a JSON list of rules: %w", err)
	}
	if len(rules) > maxRules {
		return nil, fmt.Errorf("%d rules, at most %d are read", len(rules), maxRules)
	}
	for i := range rules {
		if err := rules[i].normalize(); err != nil {
			return nil, fmt.Errorf("rule %d: %w", i+1, err)
		}
	}
	return rules, nil
}

func (r *Rule) normalize() error {
	r.Model, r.Effort = strings.TrimSpace(r.Model), strings.TrimSpace(r.Effort)
	if len(r.Examples) > maxRuleExamples {
		return fmt.Errorf("%d examples, at most %d are read", len(r.Examples), maxRuleExamples)
	}
	texts := []*string{&r.When}
	for i := range r.Examples {
		texts = append(texts, &r.Examples[i])
	}
	for _, t := range texts {
		*t = strings.Join(strings.Fields(clean(*t)), " ")
		if *t == "" || len(*t) > ruleTextMax {
			return fmt.Errorf("when and each example must have 1 to %d characters", ruleTextMax)
		}
	}
	r.When = strings.TrimRight(r.When, ".")
	switch {
	case r.Level < 0 || r.Level > llm.LevelHard:
		return fmt.Errorf("level must be %d (quick), %d (standard) or %d (hard), or left out", llm.LevelQuick, llm.LevelStandard, llm.LevelHard)
	case r.Effort != "" && !llm.ValidEffort(r.Effort):
		return fmt.Errorf("%q is not an effort", r.Effort)
	case r.Level == 0 && r.Model == "" && r.Effort == "":
		return errors.New("needs a level, a model or an effort")
	}
	return nil
}

func ruleNames(rules []Rule) []string {
	out := []string{noRule}
	for i := range rules {
		out = append(out, strconv.Itoa(i+1))
	}
	return out
}

func (r Route) under(rules []Rule, name string) (Route, error) {
	if name == noRule {
		return r, nil
	}
	n, err := strconv.Atoi(name)
	if err != nil || n < 1 || n > len(rules) {
		return Route{}, fmt.Errorf("%w: unknown case", ErrInvalid)
	}
	rule := rules[n-1]
	r.Level, r.Model, r.Effort = cmp.Or(rule.Level, r.Level), rule.Model, rule.Effort
	r.Leaned = r.Leaned && rule.Level == 0 && rule.Effort == ""
	return r, nil
}
