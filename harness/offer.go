package harness

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/justmike1/arbetern/sessions"
)

// A session's tool definitions travel with each of its model calls, so they are given a share of its conversation at most.
const (
	contextShare = 2
	// JSON takes more tokens than prose: about two for every five bytes of a definition.
	definitionTokens, definitionBytes = 2, 5
)

const codeHost = "github"

var alwaysOffered = []string{"arbetern", "slack"}

type toolGroup struct {
	integration string
	names       []string
	bytes       int
}

func (g toolGroup) tokens() int { return g.bytes * definitionTokens / definitionBytes }

func toolGroups(tools []Tool) []toolGroup {
	var out []toolGroup
	for _, t := range tools {
		i := slices.IndexFunc(out, func(g toolGroup) bool { return g.integration == t.Integration })
		if i < 0 {
			i, out = len(out), append(out, toolGroup{integration: t.Integration})
		}
		out[i].names = append(out[i].names, t.Name)
		out[i].bytes += t.Size
	}
	return out
}

// choice is what is known of the tools a session needs: the integrations, the surest first, and whether the rest is left on request for that.
type choice struct {
	needs  []string
	narrow bool
}

func offers(tools []Tool, integrations []string) bool {
	return slices.ContainsFunc(tools, func(t Tool) bool { return slices.Contains(integrations, t.Integration) })
}

func (c *Compiler) toolRoom(conversation int) int {
	if conversation <= 0 {
		return c.toolTokens
	}
	return min(c.toolTokens, conversation/contextShare)
}

// offer lists what is needed first and then the small integrations, as long as there is room; the tools of one stay together.
func (c *Compiler) offer(tools []Tool, chosen choice, conversation int) (listed, onRequest []Tool) {
	groups := toolGroups(tools)
	room, limited := c.toolRoom(conversation), c.toolTokens > 0
	taken := map[string]bool{}
	take := func(g toolGroup, always bool) {
		if taken[g.integration] || (limited && !always && g.tokens() > room) {
			return
		}
		taken[g.integration] = true
		room -= g.tokens()
	}
	takeAll := func(ids []string, always bool) {
		for _, id := range ids {
			if i := slices.IndexFunc(groups, func(g toolGroup) bool { return g.integration == id }); i >= 0 {
				take(groups[i], always)
			}
		}
	}
	takeAll(alwaysOffered, true)
	takeAll(chosen.needs, false)
	if !chosen.narrow {
		rest := slices.Clone(groups)
		slices.SortStableFunc(rest, func(a, b toolGroup) int { return cmp.Compare(a.bytes, b.bytes) })
		for _, g := range rest {
			take(g, false)
		}
	}
	for _, t := range tools {
		if taken[t.Integration] {
			listed = append(listed, t)
		} else {
			onRequest = append(onRequest, t)
		}
	}
	return listed, onRequest
}

// named lists the integrations whose tools a text calls by their names, as the prompts of unattended runs do. A name without an underscore could be any word.
func named(text string, tools []Tool) []string {
	said := map[string]bool{}
	// A connector's tool may carry hyphens in its name.
	for _, word := range strings.FieldsFunc(text, func(r rune) bool { return r != '_' && r != '-' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		said[strings.TrimPrefix(strings.Trim(word, "-"), sessions.GatewayToolPrefix)] = true
	}
	var out []string
	for _, t := range tools {
		if said[t.Name] && strings.Contains(t.Name, "_") && !slices.Contains(out, t.Integration) {
			out = append(out, t.Integration)
		}
	}
	return out
}

func integrationsOf(skills []Skill) []string {
	var out []string
	for _, s := range skills {
		out = append(out, s.Integrations...)
	}
	return out
}
