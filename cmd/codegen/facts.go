package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/internal/dbpolicy"
	"github.com/justmike1/arbetern/orchestrator"
	"github.com/justmike1/arbetern/planner"
	"github.com/justmike1/arbetern/projects"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/workflows"
)

type guideDefault struct {
	name  string
	value int
}

type guidePart struct {
	key   string
	paths []string
}

type guideDoc struct {
	key  string
	file string
}

// A name that ends in / must be a folder; * stands for any run of characters.
var guidePaths = []guidePart{
	{"server", []string{"main.go", "orchestrator/", "api/", "entry/", "gateway/", "harness/", "access/", "sessions/", "helm/"}},
	{"planner", []string{"planner/", "helm-planner/"}},
	{"pods", []string{"cmd/arbetern-session/", "sessions/supervisor/", "sessions/kuberun/", "runner/", "helm-sessions/"}},
	{"subscriptions", []string{"subscriptions/"}},
	{"gateway", []string{"mcpgateway/"}},
	{"instructions", []string{"instructions/blocks/", "skills/", "deployment/", "guides/"}},
	{"models", []string{"llm/"}},
	{"integrations", []string{"integrations/", "commands/", "mcp/"}},
	{"code", []string{"browser/", "downloads/"}},
	{"unattended", []string{"workflows/", "dashboards/", "projects/"}},
	{"usage", []string{"billing/", "metrics/", "pullstats/"}},
	{"state", []string{"internal/store/", "internal/queue/", "internal/journal/", "backend/"}},
	{"console", []string{"ui/", "console/"}},
	{"desktop", []string{"desktop/", "Casks/"}},
}

var guideDocs = []guideDoc{
	{"readme", "README.md"},
	{"setup", "docs/SETUP.md"},
	{"configuration", "docs/CONFIGURATION.md"},
	{"sessions", "docs/SESSIONS.md"},
	{"slack", "docs/SLACK_BOT.md"},
	{"access", "docs/ACCESS.md"},
	{"sensitive", "docs/SENSITIVE.md"},
	{"databases", "docs/DATABASES.md"},
	{"connectors", "docs/MCP.md"},
	{"browser", "docs/BROWSER.md"},
	{"downloads", "docs/DOWNLOADS.md"},
	{"containers", "docs/CONTAINERS.md"},
	{"subscriptions", "docs/SUBSCRIPTIONS.md"},
	{"gateway", "docs/GATEWAY.md"},
	{"planner", "docs/PLANNER.md"},
	{"workflows", "docs/WORKFLOWS.md"},
	{"projects", "docs/PROJECTS.md"},
	{"gitops", "docs/GITOPS.md"},
	{"state", "docs/STATE.md"},
	{"logging", "docs/LOGGING.md"},
	{"design", "docs/DESIGN.md"},
	{"desktop", "docs/DESKTOP.md"},
	{"architecture", "docs/ARCHITECTURE.md"},
}

func guideFacts(root string) ([]byte, error) {
	seconds := func(d time.Duration) int { return int(d / time.Second) }
	defaults := []struct {
		name   string
		values []guideDefault
	}{
		{"sessions", []guideDefault{
			{"maxOpen", config.DefaultSessionsMaxOpen},
			{"maxPerPerson", config.DefaultSessionsMaxPerPerson},
			{"idleSeconds", seconds(config.DefaultSessionsIdleTimeout)},
			{"lifetimeSeconds", seconds(config.DefaultSessionsMaxLifetime)},
			{"startDeadlineSeconds", seconds(config.DefaultSessionsStartDeadline)},
			{"startGraceSeconds", seconds(config.DefaultSessionsStartGrace)},
			{"maxSteps", config.DefaultSessionsMaxSteps},
			{"maxTokens", config.DefaultSessionsMaxTokens},
			{"wrapUpTokens", config.DefaultSessionsMaxTokens / sessions.WrapUpShare},
			{"maxContext", config.DefaultSessionsMaxContext},
			{"maxToolTokens", config.DefaultSessionsMaxToolTokens},
			{"maxSubagents", config.DefaultSessionsMaxSubagents},
			{"attachmentMaxMB", config.DefaultSessionsAttachmentMaxMB},
			{"attachmentDays", config.DefaultSessionsAttachmentDays},
			{"maxAttachments", sessions.MaxAttachments},
		}},
		{"unattended", []guideDefault{
			{"idleSeconds", seconds(orchestrator.UnattendedIdle)},
			{"lifetimeSeconds", seconds(orchestrator.UnattendedLifetime)},
		}},
		{"planner", []guideDefault{
			{"routeTimeoutSeconds", seconds(config.DefaultPlannerRouteTimeout)},
			{"planTimeoutSeconds", seconds(config.DefaultPlannerPlanTimeout)},
			{"slots", config.DefaultPlannerSlots},
			{"profilesPerHour", config.DefaultPlannerProfilesPerHour},
		}},
		{"memory", []guideDefault{
			{"requestsRecalled", planner.MaxRecent},
			{"silentDays", int(commands.UserContextTTL / (24 * time.Hour))},
			{"organizationText", commands.OrganizationAboutMax},
		}},
		{"workflows", []guideDefault{
			{"failuresBeforeOff", workflows.MaxConsecutiveFailures},
		}},
		{"projects", []guideDefault{
			{"failuresBeforePause", projects.MaxConsecutiveFailures},
		}},
		{"databases", []guideDefault{
			{"rowsPerHour", dbpolicy.DefaultRowsPerHour},
		}},
		{"audit", []guideDefault{
			{"flushSeconds", seconds(orchestrator.AuditFlush)},
		}},
	}
	var named []string
	for _, part := range guidePaths {
		named = append(named, part.paths...)
	}
	for _, doc := range guideDocs {
		named = append(named, doc.file)
	}
	for _, name := range named {
		if !inRepository(root, name) {
			return nil, fmt.Errorf("cmd/codegen/facts.go names %s, which is not in the repository", name)
		}
	}

	var b bytes.Buffer
	b.WriteString("// Code generated by \"go generate .\" from cmd/codegen/facts.go; DO NOT EDIT.\n")
	b.WriteString("// What the architecture guide quotes from the code and the repository.\n\n")
	b.WriteString("/** What a deployment gets where it sets nothing. */\n")
	b.WriteString("export const DEFAULTS = {\n")
	for _, g := range defaults {
		fmt.Fprintf(&b, "  %s: {\n", g.name)
		for _, v := range g.values {
			fmt.Fprintf(&b, "    %s: %d,\n", v.name, v.value)
		}
		b.WriteString("  },\n")
	}
	b.WriteString("} as const;\n\n")
	b.WriteString("/** Where each part lives in the repository. */\n")
	b.WriteString("export const PATHS = {\n")
	for _, part := range guidePaths {
		fmt.Fprintf(&b, "  %s: ['%s'],\n", part.key, strings.Join(part.paths, "', '"))
	}
	b.WriteString("} as const;\n\n")
	b.WriteString("/** The document that has the whole of each topic. */\n")
	b.WriteString("export const DOCS = {\n")
	for _, doc := range guideDocs {
		fmt.Fprintf(&b, "  %s: '%s',\n", doc.key, doc.file)
	}
	b.WriteString("} as const;\n")
	return b.Bytes(), nil
}

func inRepository(root, name string) bool {
	if dir, ok := strings.CutSuffix(name, "/"); ok {
		info, err := os.Stat(filepath.Join(root, dir))
		return err == nil && info.IsDir()
	}
	found, err := filepath.Glob(filepath.Join(root, name))
	return err == nil && len(found) > 0
}
