package mcpgateway

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("mcp-gateway")

func clientAttr(c Client) slog.Attr { return slog.String("mcp_client", c.String()) }
