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
		{Method: http.MethodGet, Path: "/api/projects/{id}", Tag: tag, Summary: "Read a project with its tasks, backlog and notes",
			Notes:  "A task holds its work in its first repository itself: repo, branch, pr and review. A fix that spans repositories lists the others under more, each with the same four.",
			Answer: projectView{}},
		{Method: http.MethodGet, Path: "/api/projects/{id}/sessions", Tag: tag, Summary: "Every session of a project: the first run and each follow-up round of its open and finished tasks",
			Notes: "In the order of the tasks, the newest first. Round 0 is a task's first session, and its status is the task's. Each names its task, with the task's status, ticket and pull request; more_prs holds the pull requests of a fix in further repositories. " +
				"A session itself is read through /api/sessions/{id}, by whoever may see it. Finished tasks stay in the list for as long as the project keeps them: its limit task_retention_days, and the 200 newest tasks at most.",
			Answer: sessionsAnswer{}},
		{Method: http.MethodPatch, Path: "/api/projects/{id}", Tag: tag, Summary: "Change a project", Notes: "Send only the fields to change; null and unknown fields are refused. A project managed via GitOps takes only enabled.", Role: adminRole, Body: createRequest{}, Answer: Project{}},
		{Method: http.MethodDelete, Path: "/api/projects/{id}", Tag: tag, Summary: "Delete a project and its state", Notes: "Answers 409 while a run is in progress, and 403 for a project managed via GitOps.", Role: adminRole, Status: http.StatusNoContent},
		{Method: http.MethodPost, Path: "/api/projects/{id}/run", Tag: tag, Summary: "Run a project now", Notes: "Answers 409 while the project is paused.", Role: adminRole, Answer: apidoc.Fields(map[string]string{"accepted": "boolean"}), Status: http.StatusAccepted},
		{Method: http.MethodPost, Path: "/api/projects/{id}/memory", Tag: tag, Summary: "Add an admin note to every work order", Role: adminRole, Body: noteRequest{}, Answer: Note{}, Status: http.StatusCreated},
		{Method: http.MethodDelete, Path: "/api/projects/{id}/memory/{note}", Tag: tag, Summary: "Delete a note", Role: adminRole, Status: http.StatusNoContent},
	}
}
