package orchestrator

import (
	"context"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/mcpgateway"
)

func (rt *Runtime) openMCPGateway(ctx context.Context, d Deps) (*mcpgateway.Gateway, error) {
	if !d.Config.Runtime.GatewayEnabled {
		return nil, nil
	}
	g, err := mcpgateway.New(ctx, mcpgateway.Config{
		State: d.State, Access: rt.Access, Audit: rt.Audit, Toolbox: rt.catalog.box, Sensitive: d.Sensitive,
		Skills: rt.catalog.Skills, Memory: d.Memory, History: rt.history.ofPerson,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("people may connect their own MCP clients", logs.CountAttr(g.Count()))
	return g, nil
}
