package orchestrator

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/projects"
)

var connectorIntegrationPrefix = commands.ConnectorPolicy("", false).Integration

// Projects prepares the sessions projects start.
func (rt *Runtime) Projects() projects.Launcher { return projectLauncher{rt} }

type projectLauncher struct{ rt *Runtime }

var _ projects.Launcher = projectLauncher{}

func (l projectLauncher) Prepare(ctx context.Context, in projects.LaunchInput) (projects.LaunchPlan, error) {
	rt := l.rt
	principal, ok := rt.Access.Service(in.Service)
	if !ok {
		return projects.LaunchPlan{}, fmt.Errorf("no service principal %q in the access policy: add it under services, or set run_as to one that exists", in.Service)
	}
	grant := rt.Access.Grant(ctx, principal)
	needs := []string{in.Integration}
	for _, id := range in.Connectors {
		needs = append(needs, connectorIntegrationPrefix+id)
	}
	h, _ := rt.compiler.Static(harness.Request{
		Dest: origin.Project, Grant: grant, Text: in.Prompt, Now: time.Now(), Organization: rt.organization(ctx), Deployment: rt.deployment,
		Instructions: rt.catalog.Instructions(origin.Project), Tools: namedConnectorTools(rt.catalog.Tools(), in.Connectors), Skills: rt.catalog.Skills(),
		Pin: &harness.Pin{Skills: in.Skills, Model: in.Model, Size: harness.Code}, Needs: needs,
	})
	return projects.LaunchPlan{Principal: principal, Ceiling: grant, Harness: entry.SessionHarness(h)}, nil
}

func namedConnectorTools(tools []harness.Tool, connectors []string) []harness.Tool {
	out := make([]harness.Tool, 0, len(tools))
	for _, t := range tools {
		// A project names its connectors; the grant alone would offer every connector it covers.
		if id, ok := strings.CutPrefix(t.Integration, connectorIntegrationPrefix); ok && !slices.Contains(connectors, id) {
			continue
		}
		out = append(out, t)
	}
	return out
}
