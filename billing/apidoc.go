package billing

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

// APIOps describes the usage API.
func APIOps() []apidoc.Op {
	return []apidoc.Op{{Method: http.MethodGet, Path: "/api/billing/summary", Tag: "Usage", Summary: "Estimated model spend by label, source, user, model and workflow",
		Query:  []apidoc.Param{{Name: "days", Type: "integer", Doc: "The window in days, 30 when left out; 0 is the whole history."}},
		Answer: Summary{}}}
}
