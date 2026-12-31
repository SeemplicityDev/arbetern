// Package console serves the console's own files: its pages, the modules made from its TypeScript, and the two guides.
package console

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"time"

	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/sessions"
)

// pages are the client-routed pages served from the SPA shell at /ui/<page>.
var pages = map[string]bool{
	"overview":      true,
	"sessions":      true,
	"integrations":  true,
	"mcp":           true,
	"skills":        true,
	"workflows":     true,
	"dashboards":    true,
	"pulls":         true,
	"tickets":       true,
	"backend":       true,
	"changelog":     true,
	"billing":       true,
	"performance":   true,
	"git":           true,
	"context":       true,
	"profile":       true,
	"subscriptions": true,
	"access":        true,
	"api":           true,
}

// The ids a channel's page and a person's profile are opened by: a Slack channel id, and a key a person's memory is stored under.
var (
	channelIDRe = regexp.MustCompile(`^[A-Z0-9]{2,24}$`)
	personIDRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
)

// New serves the console from files, the ui folder: its pages, its modules and its icon. withProjects adds the pages of projects.
func New(files fs.FS, withProjects bool) (http.Handler, error) {
	console, err := newAssets(files)
	if err != nil {
		return nil, err
	}
	static := http.StripPrefix("/ui/", console)
	mux := http.NewServeMux()
	if console.shell != nil {
		serveShell := console.serveShell
		// One handler for every two-segment page: the mux would refuse two wildcard patterns of the same shape as ambiguous.
		mux.HandleFunc("/ui/{first}/{second}", func(w http.ResponseWriter, r *http.Request) {
			first, second := r.PathValue("first"), r.PathValue("second")
			switch {
			case first == "project" && withProjects && store.IDRe.MatchString(second),
				first == "skill" && store.IDRe.MatchString(second),
				first == "session" && sessions.ValidID(second),
				first == "channel" && channelIDRe.MatchString(second),
				first == "profile" && personIDRe.MatchString(second),
				first == "subscriptions" && second == "all",
				first == "desktop" && second == "link":
				serveShell(w)
			default:
				static.ServeHTTP(w, r)
			}
		})
		detailPage := func(w http.ResponseWriter, r *http.Request) {
			if !store.IDRe.MatchString(r.PathValue("label")) || !store.IDRe.MatchString(r.PathValue("id")) {
				http.NotFound(w, r)
				return
			}
			serveShell(w)
		}
		mux.HandleFunc("/ui/{label}/workflow/{id}", detailPage)
		mux.HandleFunc("/ui/{label}/dashboard/{id}", detailPage)
		mux.HandleFunc("/ui/{page}", func(w http.ResponseWriter, r *http.Request) {
			if page := r.PathValue("page"); pages[page] || page == "projects" && withProjects {
				serveShell(w)
				return
			}
			static.ServeHTTP(w, r)
		})
	}
	mux.Handle("/ui/", static)
	mux.HandleFunc("/favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		b, err := fs.ReadFile(files, "favicon.svg")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(b)
	})
	return mux, nil
}

// ServeDesign serves the console's files without the API, which is all the two guides need. In a checkout it reads
// them from the ui folder, so a changed stylesheet shows on the next load.
func ServeDesign(files fs.FS, args []string) error {
	addr := "127.0.0.1:8790"
	if len(args) > 0 {
		addr = args[0]
	}
	if info, err := os.Stat("ui/design"); err == nil && info.IsDir() {
		files = os.DirFS("ui")
	}
	static, err := newAssets(files)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle(consoleRoot+"/", http.StripPrefix(consoleRoot+"/", static))
	fmt.Printf("The design guide is at http://%s%s/design/\n", addr, consoleRoot)
	fmt.Printf("The architecture guide is at http://%s%s/architecture/\n", addr, consoleRoot)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return srv.ListenAndServe()
}
