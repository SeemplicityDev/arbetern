package backend

import (
	"net/http"

	"github.com/justmike1/arbetern/internal/apidoc"
)

var pageQuery = []apidoc.Param{
	{Name: "prefix", Doc: "A folder's key, or that followed by the start of a name in it; the top level when left out."},
	{Name: "after", Doc: "The next of the page before; the first page when left out."},
}

// APIOps describes the state view; role is the console role it takes.
func APIOps(role string) []apidoc.Op {
	const tag = "State"
	return []apidoc.Op{
		{Method: http.MethodGet, Path: "/api/backend", Tag: tag, Summary: "Where state is kept", Role: role, Answer: Summary{}},
		{Method: http.MethodGet, Path: "/api/backend/objects", Tag: tag, Summary: "The folders and objects directly under a prefix",
			Notes: "A page holds up to 500 of them, in key order.", Role: role, Query: pageQuery, Answer: Listing{}},
		{Method: http.MethodGet, Path: "/api/backend/totals", Tag: tag, Summary: "How much the folders on such a page hold",
			Notes: "Folders are counted in the background: ask again while counting is true. What was counted is kept for ten minutes.",
			Role:  role, Query: pageQuery, Answer: Totals{}},
		{Method: http.MethodGet, Path: "/api/backend/object", Tag: tag, Summary: "One stored object, secrets masked",
			Notes: "Objects over 1 MiB come back without content.", Role: role,
			Query: []apidoc.Param{{Name: "key", Doc: "The object's key, as listed.", Required: true}}, Answer: File{}},
		{Method: http.MethodGet, Path: "/api/backend/vectors", Tag: tag, Summary: "A sample of the vector index", Role: role, Answer: Vectors{}},
	}
}
