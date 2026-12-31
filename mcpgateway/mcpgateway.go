// Package mcpgateway lets a person's own MCP client, such as Claude Code, read through arbetern: its integrations, its
// skills, what it remembers and its sessions, each as far as that person may. Nothing it offers changes anything.
package mcpgateway

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/internal/sensitive"
	"github.com/justmike1/arbetern/internal/store"
)

// Toolbox lists arbetern's tools and runs them for a person.
type Toolbox interface {
	Catalog() []commands.ToolInfo
	Call(ctx context.Context, cc commands.CallContext, name, args string) (result string, failed bool)
}

// Config is what a Gateway is made of.
type Config struct {
	State   *store.Backend
	Access  *access.Engine
	Audit   *access.Audit
	Toolbox Toolbox
	// Sensitive marks the integrations no client gets, since what a client reads goes to a model provider of the person's own.
	Sensitive sensitive.Classifier
	Skills    func() []harness.Skill
	Memory    *commands.UserContextStore
	// History reads sessions as far as the person may open them in the console.
	History func(access.Principal) commands.SessionHistory
}

// Gateway answers the MCP clients people connected.
type Gateway struct {
	c      Config
	own    []tool
	ledger *ledger
	turns  *turns
	// leftOut are the tools the protocol library does not take, each logged once.
	leftOut sync.Map
	http    http.Handler
}

// New returns a gateway with what the state bucket holds of the clients people connected.
func New(ctx context.Context, c Config) (*Gateway, error) {
	l, err := openLedger(ctx, c.State)
	if err != nil {
		return nil, err
	}
	g := &Gateway{c: c, ledger: l, turns: newTurns()}
	g.own = []tool{g.contextTool(), g.skillTool()}
	g.http = mcp.NewStreamableHTTPHandler(g.server, &mcp.StreamableHTTPOptions{
		Stateless: true,
		// The console has already checked who asks and from where.
		DisableLocalhostProtection: true,
	})
	return g, nil
}

// Count is how many people connected a client.
func (g *Gateway) Count() int { return g.ledger.docs.Len() }

// Integration is an integration a client reads, with how many tools.
type Integration struct {
	ID    string `json:"id"`
	Tools int    `json:"tools"`
}

// Offer is what a person's client can read.
type Offer struct {
	Integrations []Integration `json:"integrations"`
	// Withheld are the integrations the person may read and no client gets, because their data is marked sensitive.
	Withheld []string `json:"withheld"`
	Skills   int      `json:"skills"`
}

// Offered says what a client of the person can read right now.
func (g *Gateway) Offered(ctx context.Context, p access.Principal) Offer {
	grant := g.c.Access.Grant(ctx, p)
	tools, withheld := g.readable(grant)
	count := map[string]int{}
	for _, t := range tools {
		count[t.Policy.Integration]++
	}
	o := Offer{Integrations: []Integration{}, Withheld: append([]string{}, withheld...), Skills: len(g.skillsFor(p, grant))}
	for id, n := range count {
		o.Integrations = append(o.Integrations, Integration{ID: id, Tools: n})
	}
	slices.SortFunc(o.Integrations, func(a, b Integration) int { return cmp.Or(cmp.Compare(b.Tools, a.Tools), cmp.Compare(a.ID, b.ID)) })
	slices.Sort(o.Withheld)
	return o
}
