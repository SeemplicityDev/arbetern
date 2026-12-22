package llm

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// APIs a provider serves a model through.
const (
	APIMessages = "messages"
	APIChat     = "chat"
)

// Kinds of work a request needs.
const (
	WorkCode  = "code"
	WorkOther = "other"
)

// How hard a request is; a model's level is the hardest request it is picked for.
const (
	LevelQuick = iota + 1
	LevelStandard
	LevelHard
)

const (
	effortHigh = "high"
	effortMax  = "max"
)

var (
	efforts   = []string{"low", "medium", effortHigh, "xhigh", effortMax}
	modelIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,99}$`)
)

// ValidModelID reports whether id has the form of a model ID.
func ValidModelID(id string) bool { return modelIDRe.MatchString(id) }

// Model is one model a deployment offers to sessions.
type Model struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// API is empty for the Messages API of a Claude model and the Chat Completions API of any other.
	API string `json:"api,omitempty"`
	// Level is zero for a model that runs only when a person or a pin names it.
	Level int `json:"level,omitempty"`
	// Work is empty for a model picked for every kind of work.
	Work []string `json:"work,omitempty"`
	// Effort is the strongest reasoning effort the model accepts.
	Effort string `json:"effort,omitempty"`
}

func (m Model) takes(work string) bool {
	return m.Level > 0 && (len(m.Work) == 0 || slices.Contains(m.Work, work))
}

// Lineup is the models a deployment offers, in order of preference.
type Lineup []Model

// DefaultLineup is the lineup of a deployment that configures none.
func DefaultLineup(provider string) Lineup {
	haikuEffort := effortMax
	if provider == ProviderDatabricks {
		haikuEffort = effortHigh
	}
	lineup := Lineup{
		{ID: modelIDs[ModelHaiku], Level: LevelQuick, Work: []string{WorkOther}, Effort: haikuEffort},
		{ID: modelIDs[ModelSonnet], Level: LevelStandard, Effort: effortMax},
		{ID: modelIDs[ModelOpus], Level: LevelHard, Effort: effortMax},
		{ID: modelIDs[ModelFable], Effort: effortMax},
	}
	for i := range lineup {
		lineup[i].API, lineup[i].Name = APIMessages, claudeName(lineup[i].ID)
	}
	return lineup
}

// ParseLineup reads a lineup from its JSON form; empty input gives the provider's default.
func ParseLineup(raw, provider string) (Lineup, error) {
	defaults := DefaultLineup(provider)
	if strings.TrimSpace(raw) == "" {
		return defaults, nil
	}
	var lineup Lineup
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&lineup); err != nil {
		return nil, fmt.Errorf("not a JSON list of models: %w", err)
	}
	for i := range lineup {
		m, err := lineup[i].normalized(defaults)
		if err != nil {
			return nil, err
		}
		if _, dup := lineup[:i].Find(m.ID); dup {
			return nil, fmt.Errorf("model %q is listed twice", m.ID)
		}
		lineup[i] = m
	}
	for _, work := range []string{WorkCode, WorkOther} {
		if !slices.ContainsFunc(lineup, func(m Model) bool { return m.takes(work) }) {
			return nil, fmt.Errorf("no model with a level takes %s work", work)
		}
	}
	return lineup, nil
}

func (m Model) normalized(defaults Lineup) (Model, error) {
	m.ID, m.Name, m.API, m.Effort = strings.TrimSpace(m.ID), strings.TrimSpace(m.Name), strings.TrimSpace(m.API), strings.TrimSpace(m.Effort)
	claude := KnownModel(m.ID)
	if claude {
		m.ID = AnthropicModel(m.ID)
	}
	if !ValidModelID(m.ID) {
		return m, fmt.Errorf("%q is not a model ID", m.ID)
	}
	known, _ := defaults.Find(m.ID)
	switch {
	case m.API == "" && claude:
		m.API = APIMessages
	case m.API == "":
		m.API = APIChat
	case m.API != APIMessages && m.API != APIChat:
		return m, fmt.Errorf("model %q: api must be %s or %s", m.ID, APIMessages, APIChat)
	}
	if m.Level < 0 || m.Level > LevelHard {
		return m, fmt.Errorf("model %q: level must be %d (quick), %d (standard) or %d (hard), or left out", m.ID, LevelQuick, LevelStandard, LevelHard)
	}
	for _, w := range m.Work {
		if w != WorkCode && w != WorkOther {
			return m, fmt.Errorf("model %q: work must be %s or %s", m.ID, WorkCode, WorkOther)
		}
	}
	switch {
	case m.Effort == "" && claude:
		m.Effort = cmp.Or(known.Effort, effortMax)
	case m.Effort != "" && !slices.Contains(efforts, m.Effort):
		return m, fmt.Errorf("model %q: effort must be one of %s", m.ID, strings.Join(efforts, ", "))
	case !claude && m.API == APIMessages && slices.Index(efforts, m.Effort) > slices.Index(efforts, effortHigh):
		return m, fmt.Errorf("model %q: the %s API takes at most %s effort for a model that is not a Claude model", m.ID, APIMessages, effortHigh)
	}
	if m.Name == "" {
		m.Name = cmp.Or(known.Name, claudeName(m.ID), m.ID)
	}
	return m, nil
}

// Served reports the first model whose API the provider does not serve.
func (l Lineup) Served(p Provider) error {
	for _, m := range l {
		if p.URL(m.API) == nil {
			return fmt.Errorf("model %q needs the %s API, which the %s provider does not serve", m.ID, m.API, p.Name())
		}
	}
	return nil
}

// Find returns the lineup's model with the ID.
func (l Lineup) Find(id string) (Model, bool) {
	i := slices.IndexFunc(l, func(m Model) bool { return m.ID == id })
	if i < 0 {
		return Model{}, false
	}
	return l[i], true
}

// Resolve returns the model a label or an ID names: one of the lineup, or any Claude model.
func (l Lineup) Resolve(name string) (Model, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Model{}, false
	}
	claude := KnownModel(name)
	id := name
	if claude {
		id = AnthropicModel(name)
	}
	if m, ok := l.Find(id); ok {
		return m, true
	}
	if !claude || !ValidModelID(id) {
		return Model{}, false
	}
	return Model{ID: id, Name: cmp.Or(claudeName(id), id), API: APIMessages}, true
}

// Pick returns the cheapest model that takes the work at the level, or the strongest when none reaches it; a nil cost prices none.
func (l Lineup) Pick(work string, level int, cost func(id string) (float64, bool)) Model {
	top := 0
	for _, m := range l {
		if m.takes(work) {
			top = max(top, m.Level)
		}
	}
	level = min(max(level, LevelQuick), top)
	var best Model
	var bestCost float64
	var bestPriced bool
	for _, m := range l {
		if !m.takes(work) || m.Level < level {
			continue
		}
		var c float64
		var priced bool
		if cost != nil {
			c, priced = cost(m.ID)
		}
		switch {
		case best.ID == "":
		case priced && bestPriced && c != bestCost:
			if c > bestCost {
				continue
			}
		case priced != bestPriced:
			if bestPriced {
				continue
			}
		case m.Level >= best.Level:
			continue
		}
		best, bestCost, bestPriced = m, c, priced
	}
	return best
}

func claudeName(id string) string {
	family, version, ok := familyVersion(id)
	if !ok {
		return ""
	}
	name := "Claude " + strings.ToUpper(string(family[:1])) + string(family[1:]) + " " + fmt.Sprint(version/100)
	if minor := version % 100; minor > 0 {
		name += "." + fmt.Sprint(minor)
	}
	return name
}
