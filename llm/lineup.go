package llm

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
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
	effortMedium = "medium"
	effortHigh   = "high"
	effortMax    = "max"
)

// priceSlack is the share of the larger price by which two prices may differ and still be one price: list prices
// converted from a provider's billing units differ in their last digits, which must not decide between two models.
const priceSlack = 0.01

var (
	efforts   = []string{"low", effortMedium, effortHigh, "xhigh", effortMax}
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
	// Context and Output are the model's token limits; zero leaves them to the provider's list, the price table or the session engine.
	Context int `json:"context,omitempty"`
	Output  int `json:"output,omitempty"`
}

func (m Model) takes(work string) bool {
	return m.Level > 0 && (len(m.Work) == 0 || slices.Contains(m.Work, work))
}

// EffortFor returns the effort for a request of a level: the model's strongest for a hard one, medium at most below that.
func (m Model) EffortFor(level int) string {
	if level < LevelHard && slices.Index(efforts, m.Effort) > slices.Index(efforts, effortMedium) {
		return effortMedium
	}
	return m.Effort
}

// floats reports whether the entry names a family, which runs on the newest release the provider serves.
func (m Model) floats() bool { return readName(m.ID).floats() }

// on returns a family's entry running on one of its releases.
func (m Model) on(l Listing) Model {
	m.ID = l.ID
	m.Name = cmp.Or(m.Name, l.Name, displayName(l.ID), l.ID)
	if m.Context == 0 {
		m.Context, m.Output = l.Context, l.Output
	}
	return m
}

// Lineup is the models a deployment offers, in order of preference.
type Lineup []Model

// DefaultLineup is the lineup of a deployment that configures none.
func DefaultLineup(provider string) Lineup {
	haikuEffort := effortMax
	if provider == ProviderDatabricks {
		haikuEffort = effortHigh
	}
	return Lineup{
		{ID: "claude-haiku", API: APIMessages, Level: LevelQuick, Work: []string{WorkOther}, Effort: haikuEffort},
		{ID: "claude-sonnet", API: APIMessages, Level: LevelStandard, Effort: effortMax},
		{ID: "claude-opus", API: APIMessages, Level: LevelHard, Effort: effortMax},
		{ID: "claude-fable", API: APIMessages, Effort: effortMax},
	}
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
		if slices.ContainsFunc(lineup[:i], func(o Model) bool { return sameModel(o.ID, m.ID) }) {
			return nil, fmt.Errorf("model %q is listed twice", m.ID)
		}
		lineup[i] = m
	}
	return lineup, lineup.covers()
}

func (l Lineup) covers() error {
	for _, work := range []string{WorkCode, WorkOther} {
		if !slices.ContainsFunc(l, func(m Model) bool { return m.takes(work) }) {
			return fmt.Errorf("no model with a level takes %s work", work)
		}
	}
	return nil
}

func (m Model) normalized(defaults Lineup) (Model, error) {
	m.ID, m.Name, m.API, m.Effort = strings.TrimSpace(m.ID), strings.TrimSpace(m.Name), strings.TrimSpace(m.API), strings.TrimSpace(m.Effort)
	if !ValidModelID(m.ID) {
		return m, fmt.Errorf("%q is not a model ID", m.ID)
	}
	name := readName(m.ID)
	if name.floats() {
		m.ID = name.family
	}
	claude := name.claude()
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
	if (m.Context != 0 || m.Output != 0) && (m.Output <= 0 || m.Output >= m.Context) {
		return m, fmt.Errorf("model %q: context and output go together, in tokens, with output the smaller", m.ID)
	}
	if m.Name == "" && !name.floats() {
		m.Name = cmp.Or(displayName(m.ID), m.ID)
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

// Find returns the lineup's model a name selects: the model itself, else the first of the name's family.
func (l Lineup) Find(name string) (Model, bool) {
	if strings.TrimSpace(name) == "" {
		return Model{}, false
	}
	i := slices.IndexFunc(l, func(m Model) bool { return sameModel(m.ID, name) })
	if family := Family(name); i < 0 && family != "" {
		i = slices.IndexFunc(l, func(m Model) bool { return Family(m.ID) == family })
	}
	if i < 0 {
		return Model{}, false
	}
	return l[i], true
}

// Resolve returns the model a descriptor names: the lineup's model of that family, or a Claude release the lineup does not have yet.
func (l Lineup) Resolve(name string) (Model, bool) {
	name = strings.TrimSpace(name)
	named := readName(name)
	m, listed := l.Find(name)
	switch {
	case listed && (sameModel(m.ID, name) || named.compare(readName(m.ID)) <= 0):
		return m, true
	case named.floats() || !named.claude() || !ValidModelID(name):
		return Model{}, false
	}
	return Model{ID: name, Name: cmp.Or(displayName(name), name), API: APIMessages}, true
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
		case priced && bestPriced && !samePrice(c, bestCost):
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

func samePrice(a, b float64) bool { return math.Abs(a-b) <= priceSlack*max(a, b) }
