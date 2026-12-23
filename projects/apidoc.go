package projects

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

// APIOps describes the projects API; adminRole is the console role its writes take.
func APIOps(adminRole string) []apidoc.Op {
	const tag = "Projects"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/projects", Tag: tag, Summary: "List the projects", Answer: []Project{}},
		{Method: http.MethodPost, Path: "/api/projects", Tag: tag, Summary: "Create a project", Role: adminRole, Body: createRequest{}, Answer: Project{}, Status: http.StatusCreated},
		{Method: http.MethodGet, Path: "/api/projects/{id}", Tag: tag, Summary: "Read a project with its tasks, backlog and notes", Answer: projectView{}},
		{Method: http.MethodPatch, Path: "/api/projects/{id}", Tag: tag, Summary: "Change a project", Notes: "Send only the fields to change; null and unknown fields are refused. A project managed via GitOps takes only enabled.", Role: adminRole, Body: createRequest{}, Answer: Project{}},
		{Method: http.MethodDelete, Path: "/api/projects/{id}", Tag: tag, Summary: "Delete a project and its state", Notes: "Answers 409 while a run is in progress, and 403 for a project managed via GitOps.", Role: adminRole, Status: http.StatusNoContent},
		{Method: http.MethodPost, Path: "/api/projects/{id}/run", Tag: tag, Summary: "Run a project now", Notes: "Answers 409 while the project is paused.", Role: adminRole, Answer: apidoc.Fields(map[string]string{"accepted": "boolean"}), Status: http.StatusAccepted},
		{Method: http.MethodPost, Path: "/api/projects/{id}/memory", Tag: tag, Summary: "Add an admin note to every work order", Role: adminRole, Body: noteRequest{}, Answer: Note{}, Status: http.StatusCreated},
		{Method: http.MethodDelete, Path: "/api/projects/{id}/memory/{note}", Tag: tag, Summary: "Delete a note", Role: adminRole, Status: http.StatusNoContent},
	}
}
