package pullstats

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
	"github.com/justmike1/arbetern/internal/window"
)

// APIOps describes the pull request figures.
func APIOps() []apidoc.Op {
	return []apidoc.Op{{Method: http.MethodGet, Path: "/api/pulls/summary", Tag: "Activity", Summary: "Pull requests arbetern opened, and how many were merged or closed, by person, automation and repository",
		Notes:  "Answered from a ledger synced from GitHub; sync says how fresh it is.",
		Query:  []apidoc.Param{window.Param},
		Answer: Summary{}}}
}
