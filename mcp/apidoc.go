package mcp

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

// APIOps describes the connectors API; writeRole is the console role its writes take.
func APIOps(writeRole string) []apidoc.Op {
	const tag = "Connectors"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/mcp", Tag: tag, Summary: "List the MCP connectors", Notes: "Header values and OAuth secrets are masked.", Answer: []Connector{}},
		{Method: http.MethodPost, Path: "/api/mcp", Tag: tag, Summary: "Add a connector", Role: writeRole, Body: createRequest{}, Answer: Connector{}, Status: http.StatusCreated},
		{Method: http.MethodGet, Path: "/api/mcp/{id}", Tag: tag, Summary: "Read one connector", Answer: Connector{}},
		{Method: http.MethodPatch, Path: "/api/mcp/{id}", Tag: tag, Summary: "Change a connector", Notes: "PUT does the same. Pointing it at another server drops the stored header values and lists them in cleared_headers.", Role: writeRole, Body: Patch{}, Answer: Connector{}},
		{Method: http.MethodDelete, Path: "/api/mcp/{id}", Tag: tag, Summary: "Delete a connector", Role: writeRole, Status: http.StatusNoContent},
		{Method: http.MethodPost, Path: "/api/mcp/{id}/test", Tag: tag, Summary: "Connect, list the server's tools and store what was found", Role: writeRole, Answer: Connector{}},
	}
}
