package skills

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

// APIOps describes the skills API; writeRole is the console role its writes take.
func APIOps(writeRole string) []apidoc.Op {
	const tag = "Skills"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/skills", Tag: tag, Summary: "List the built-in and stored skills", Answer: []Skill{}},
		{Method: http.MethodPost, Path: "/api/skills", Tag: tag, Summary: "Create a stored skill", Role: writeRole, Body: createRequest{}, Answer: Skill{}, Status: http.StatusCreated},
		{Method: http.MethodGet, Path: "/api/skills/{id}", Tag: tag, Summary: "Read one skill", Answer: Skill{}},
		{Method: http.MethodPatch, Path: "/api/skills/{id}", Tag: tag, Summary: "Change a stored skill", Notes: "PUT does the same. Built-in skills cannot be changed, and a skill managed via GitOps takes only enabled.", Role: writeRole, Body: Patch{}, Answer: Skill{}},
		{Method: http.MethodDelete, Path: "/api/skills/{id}", Tag: tag, Summary: "Delete a stored skill", Notes: "Answers 403 for a built-in skill and for one managed via GitOps.", Role: writeRole, Status: http.StatusNoContent},
	}
}
