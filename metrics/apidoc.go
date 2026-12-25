package metrics

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
	"github.com/justmike1/arbetern/internal/window"
)

// APIOps describes the performance API; summary is Summary with Queue and Deps typed as the store's two lookups fill them.
func APIOps(summary any) []apidoc.Op {
	return []apidoc.Op{{Method: http.MethodGet, Path: "/api/metrics/summary", Tag: "Usage", Summary: "Response times, outcomes, tool and model call latency",
		Notes:  "The runtime, queue and dependency figures are those of the replica that answered.",
		Query:  []apidoc.Param{window.Param},
		Answer: summary}}
}
