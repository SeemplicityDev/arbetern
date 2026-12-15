package dashboards

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

// APIOps describes the dashboards API; writeRole is the console role its writes take.
func APIOps(writeRole string) []apidoc.Op {
	const tag = "Dashboards"
	const item = "/api/dashboards/{label}/{id}"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/dashboards", Tag: tag, Summary: "List the dashboards, without their data and Markdown",
			Notes: "Leaves out a dashboard whose viewers the caller is not one of.",
			Query: []apidoc.Param{{Name: "label", Doc: "Only the dashboards under this label."}}, Answer: []Dashboard{}},
		{Method: http.MethodGet, Path: item, Tag: tag, Summary: "Read a dashboard with its data",
			Notes: "A dashboard that names viewers answers 403 on every route to anyone else; state viewers see every dashboard.", Answer: Dashboard{}},
		{Method: http.MethodPatch, Path: item, Tag: tag, Summary: "Move a dashboard or change what it runs as",
			Notes: "PUT does the same. Sources, prompt and interval change through the assistant or git.",
			Role:  writeRole, Body: updateRequest{}, Answer: Dashboard{}},
		{Method: http.MethodDelete, Path: item, Tag: tag, Summary: "Delete a dashboard", Notes: "Not one managed from git.", Role: writeRole, Status: http.StatusNoContent},
		{Method: http.MethodPost, Path: item + "/render", Tag: tag, Summary: "Render a template into a report",
			Notes: "Also open to whoever the access policy lets start runs of the service it runs as. The render runs in a session; poll the report until its Markdown appears.",
			Role:  writeRole, Body: renderRequest{}, Status: http.StatusAccepted,
			Answer: apidoc.Fields(map[string]string{"accepted": "boolean", "label": "string", "id": "string", "view_url": "string", "message": "string"})},
		{Method: http.MethodPost, Path: item + "/refresh", Tag: tag, Summary: "Sync a dashboard now",
			Notes: "Also open to whoever the access policy lets start runs of the service it runs as. Runs its usual sync in the background and leaves its schedule as it is; 409 while a sync of it runs. Poll the dashboard until last_sync changes.",
			Role:  writeRole, Status: http.StatusAccepted,
			Answer: apidoc.Fields(map[string]string{"accepted": "boolean", "label": "string", "id": "string", "message": "string"})},
	}
}
