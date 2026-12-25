package workflows

import (
	"fmt"
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

// APIOps describes the workflows API; writeRole is the console role its writes take.
func APIOps(writeRole string) []apidoc.Op {
	const tag = "Workflows"
	const item = "/api/workflows/{label}/{id}"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/workflows", Tag: tag, Summary: "List the workflows, each with how its newest runs ended",
			Notes: fmt.Sprintf("recent tells whether each of the newest %d runs ended done or failed, newest first. The run history itself comes with a single workflow.", RecentRuns),
			Query: []apidoc.Param{{Name: "label", Doc: "Only the workflows under this label."}}, Answer: []Workflow{}},
		{Method: http.MethodPost, Path: "/api/workflows", Tag: tag, Summary: "Create a workflow",
			Notes: "Needs label, name and either prompt or tasks, and cron unless the trigger is another one than schedule. It is enabled unless enabled is false, and creating it starts no run.",
			Role:  writeRole, Body: createRequest{}, Answer: Workflow{}, Status: http.StatusCreated},
		{Method: http.MethodGet, Path: item, Tag: tag, Summary: "Read a workflow with its run history", Answer: Workflow{}},
		{Method: http.MethodPatch, Path: item, Tag: tag, Summary: "Change a workflow",
			Notes: "Send only the keys to change; a new label moves it. PUT does the same. A workflow managed from git takes only enabled.",
			Role:  writeRole, Body: createRequest{}, Answer: Workflow{}},
		{Method: http.MethodDelete, Path: item, Tag: tag, Summary: "Delete a workflow", Notes: "Not one managed from git.", Role: writeRole, Status: http.StatusNoContent},
		{Method: http.MethodPost, Path: item + "/run", Tag: tag, Summary: "Run a workflow now",
			Notes: "Also open to whoever the access policy lets start runs of the service it runs as. Inputs must be ones the workflow declares; the run appears in its history.",
			Role:  writeRole, Body: runRequest{}, Status: http.StatusAccepted,
			Answer: apidoc.Fields(map[string]string{"accepted": "boolean", "label": "string", "id": "string", "message": "string"})},
	}
}
