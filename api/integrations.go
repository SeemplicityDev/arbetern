package api

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/sensitive"
	"github.com/justmike1/arbetern/llm"
)

type permission struct {
	Scope       string `json:"scope"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
	Granted     *bool  `json:"granted,omitempty"` // nil = unknown, true/false = checked
	Extra       bool   `json:"extra,omitempty"`   // true = scope exists on token but not needed by arbetern
}

type integration struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Configured   bool              `json:"configured"`
	AuthMode     string            `json:"auth_mode,omitempty"`
	ActiveModels map[string]string `json:"active_models,omitempty"`
	Permissions  []permission      `json:"permissions"`
	Tools        []string          `json:"tools,omitempty"`
}

// integrationTool is one row of an integration's Tools tab.
type integrationTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// integrationView is the /api/integrations shape: the cached integration with
// its tool names joined to the descriptions sessions are offered.
type integrationView struct {
	integration
	Tools     []integrationTool `json:"tools,omitempty"`
	Sensitive bool              `json:"sensitive,omitempty"`
}

// modelsCard is the id of the model provider's entry on the integrations page.
const modelsCard = "anthropic"

// Integrations is what the deployment is connected to, as the Integrations page shows it.
type Integrations struct {
	mu    sync.RWMutex
	cards []integration

	toolsMu        sync.RWMutex
	descriptions   map[string]string
	sensitiveTools map[string]bool
}

// WatchIntegrations reads every integration's permissions now and then again every hour.
func WatchIntegrations(cfg *config.Config, slackClient *slack.Client, clients commands.Clients) *Integrations {
	in := &Integrations{}
	in.refresh(cfg, slackClient, clients)

	safego.Go("integrations: refresh loop", func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			// Guarded per tick so one bad refresh cannot end the loop.
			safego.Run("integrations: refresh", func() {
				in.refresh(cfg, slackClient, clients)
			})
		}
	})
	return in
}

// DescribeTools takes the descriptions sessions are offered, and which tools read sensitive data.
func (in *Integrations) DescribeTools(box *commands.Toolbox, c sensitive.Classifier) {
	m := make(map[string]string)
	marked := make(map[string]bool)
	for _, t := range box.Catalog() {
		if t.Description != "" {
			m[t.Name] = t.Description
		}
		if c.Sensitive(t.Policy.Integration) {
			marked[t.Name] = true
		}
	}
	in.toolsMu.Lock()
	in.descriptions, in.sensitiveTools = m, marked
	in.toolsMu.Unlock()
}

func (a *API) handleIntegrations(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, a.o.Integrations.views(a.models.Lineup()))
}

func (in *Integrations) views(lineup llm.Lineup) []integrationView {
	in.mu.RLock()
	list := withModels(in.cards, lineup)
	in.mu.RUnlock()
	in.toolsMu.RLock()
	defer in.toolsMu.RUnlock()
	out := make([]integrationView, 0, len(list))
	for _, ig := range list {
		v := integrationView{integration: ig}
		for _, name := range ig.Tools {
			v.Tools = append(v.Tools, integrationTool{Name: name, Description: in.descriptions[name]})
			v.Sensitive = v.Sensitive || in.sensitiveTools[name]
		}
		out = append(out, v)
	}
	return out
}

// integrationToolNames returns the sorted tool names exposed by the integration
// with the given UI id, for the home page "Tools" tab. Every connector's list
// comes from the single-source commands.ToolsForIntegration (backed by the
// toolIntegration catalogue in commands/tools.go), including the open
// connectors (github/slack/azure). The only special case is the shared
// Atlassian client, whose tools are split across the "jira" and "confluence"
// cards by name.
func integrationToolNames(id string) []string {
	if id == "jira" || id == "confluence" {
		var names []string
		for _, t := range commands.ToolsForIntegration("atlassian") {
			if strings.Contains(t, "confluence") == (id == "confluence") {
				names = append(names, t)
			}
		}
		return names
	}
	return commands.ToolsForIntegration(id)
}

// withModels adds the models sessions run on now to the model provider's card, which is built before they are known.
func withModels(cards []integration, lineup llm.Lineup) []integration {
	out := slices.Clone(cards)
	for i := range out {
		if out[i].ID != modelsCard {
			continue
		}
		active := map[string]string{}
		maps.Copy(active, out[i].ActiveModels)
		for _, m := range lineup {
			active[m.Name] = m.ID
		}
		out[i].ActiveModels = active
	}
	return out
}
