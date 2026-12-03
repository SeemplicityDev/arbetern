package workflows

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

// updateFields are the keys an edit may send; handleAPIUpdate leaves a key that is not sent unchanged.
type updateFields struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Cron        string   `json:"cron"`
	Prompt      string   `json:"prompt"`
	Tasks       []Task   `json:"tasks"`
	Trigger     Trigger  `json:"trigger"`
	Enabled     bool     `json:"enabled"`
	RunAs       string   `json:"run_as"`
	Skills      []string `json:"skills"`
	Label       string   `json:"label"`
}

// APIOps describes the workflows API; writeRole is the console role its writes take.
func APIOps(writeRole string) []apidoc.Op {
	const tag = "Workflows"
	const item = "/api/workflows/{label}/{id}"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/workflows", Tag: tag, Summary: "List the workflows, without their run history",
			Query: []apidoc.Param{{Name: "label", Doc: "Only the workflows under this label."}}, Answer: []Workflow{}},
		{Method: http.MethodGet, Path: item, Tag: tag, Summary: "Read a workflow with its run history", Answer: Workflow{}},
		{Method: http.MethodPatch, Path: item, Tag: tag, Summary: "Change a workflow",
			Notes: "Send only the keys to change; a new label moves it. PUT does the same. A workflow managed from git takes only enabled.",
			Role:  writeRole, Body: updateFields{}, Answer: Workflow{}},
		{Method: http.MethodDelete, Path: item, Tag: tag, Summary: "Delete a workflow", Notes: "Not one managed from git.", Role: writeRole, Status: http.StatusNoContent},
		{Method: http.MethodPost, Path: item + "/run", Tag: tag, Summary: "Run a workflow now",
			Notes: "Also open to whoever the access policy lets start runs of the service it runs as. Inputs must be ones the workflow declares; the run appears in its history.",
			Role:  writeRole, Body: runRequest{}, Status: http.StatusAccepted,
			Answer: apidoc.Fields(map[string]string{"accepted": "boolean", "label": "string", "id": "string", "message": "string"})},
	}
}
