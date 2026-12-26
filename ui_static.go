package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/typestrip"
)

const (
	consoleCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: https:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	// consoleRoot is where the console's files are served, in the browser and in the desktop app alike.
	consoleRoot   = "/ui"
	immutableFile = "private, max-age=31536000, immutable"
)

var shellAssetRe = regexp.MustCompile(`(src|href)="/ui(/[^"?#]+)"`)

func consoleHeaders(w http.ResponseWriter) { setConsoleHeaders(w, consoleCSP) }

func setConsoleHeaders(w http.ResponseWriter, csp string) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
}

// Embedded files have no modification time, so each is served with an ETag; without one a browser downloads every
// module again on every page load. The shell addresses every file by a URL that carries its content hash, which the
// browser keeps without asking again until a deploy changes the file.
type consoleAssets struct {
	files http.Handler
	// built is what the server made of the console's TypeScript: each module as JavaScript, and its source map.
	built    map[string][]byte
	versions map[string]string
	shell    []byte
	shellCSP string
}

// The console is written in TypeScript and has no build step: its types are removed here, once, and a browser is
// served the JavaScript under the module's name with .js. The TypeScript itself is not served.
func newConsoleAssets(root fs.FS) (*consoleAssets, error) {
	a := &consoleAssets{files: http.FileServer(http.FS(root)), built: map[string][]byte{}, versions: map[string]string{}}
	var failed []error
	_ = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		body, err := fs.ReadFile(root, p)
		if err != nil {
			return nil
		}
		switch {
		case strings.HasSuffix(p, ".d.ts"):
		case strings.HasSuffix(p, ".ts"):
			js := strings.TrimSuffix(p, ".ts") + ".js"
			module, err := typestrip.Strip(path.Base(p), path.Base(js)+".map", body)
			if err != nil {
				failed = append(failed, fmt.Errorf("%s: %w", p, err))
				return nil
			}
			a.add("/"+js, module.Code)
			a.add("/"+js+".map", module.Map)
		default:
			a.version("/"+p, body)
		}
		return nil
	})
	for file := range a.built {
		if _, err := fs.Stat(root, strings.TrimPrefix(file, "/")); err == nil {
			failed = append(failed, fmt.Errorf("%s exists beside the TypeScript module it is made from", file))
		}
	}
	if len(failed) > 0 {
		return nil, errors.Join(failed...)
	}
	if index, err := fs.ReadFile(root, "index.html"); err == nil {
		a.shell, a.shellCSP = a.versionedShell(index)
	}
	return a, nil
}

// serveDesign serves the console's files without the API, which is all the two guides need. In a checkout it reads
// them from the ui folder, so a changed stylesheet shows on the next load.
func serveDesign(args []string) error {
	addr := "127.0.0.1:8790"
	if len(args) > 0 {
		addr = args[0]
	}
	root, err := fs.Sub(uiFS, "ui")
	if info, statErr := os.Stat("ui/design"); statErr == nil && info.IsDir() {
		root, err = os.DirFS("ui"), nil
	}
	if err != nil {
		return err
	}
	assets, err := newConsoleAssets(root)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle(consoleRoot+"/", http.StripPrefix(consoleRoot+"/", assets))
	fmt.Printf("The design guide is at http://%s%s/design/\n", addr, consoleRoot)
	fmt.Printf("The architecture guide is at http://%s%s/architecture/\n", addr, consoleRoot)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return srv.ListenAndServe()
}

func (a *consoleAssets) version(file string, body []byte) {
	sum := sha256.Sum256(body)
	a.versions[file] = hex.EncodeToString(sum[:12])
}

func (a *consoleAssets) add(file string, body []byte) {
	a.built[file] = body
	a.version(file, body)
}

func (a *consoleAssets) url(p string) string { return consoleRoot + p + "?v=" + a.versions[p] }

// versionedShell points the shell's own tags at versioned URLs and maps every module import to one, with the CSP hash
// that lets the browser read the inline import map.
func (a *consoleAssets) versionedShell(index []byte) ([]byte, string) {
	imports := map[string]string{}
	for p := range a.versions {
		if strings.HasPrefix(p, "/js/") && path.Ext(p) == ".js" {
			imports[consoleRoot+p] = a.url(p)
		}
	}
	importMap, err := json.Marshal(map[string]map[string]string{"imports": imports})
	page := shellAssetRe.ReplaceAllFunc(index, func(attr []byte) []byte {
		m := shellAssetRe.FindSubmatch(attr)
		p := string(m[2])
		if _, ok := a.versions[p]; !ok {
			return attr
		}
		return []byte(string(m[1]) + `="` + a.url(p) + `"`)
	})
	at := bytes.Index(page, []byte("<script"))
	if err != nil || at < 0 {
		return page, consoleCSP
	}
	sum := sha256.Sum256(importMap)
	csp := strings.Replace(consoleCSP, "script-src 'self'", "script-src 'self' 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'", 1)
	var shell bytes.Buffer
	shell.Write(page[:at])
	shell.WriteString(`<script type="importmap">`)
	shell.Write(importMap)
	shell.WriteString("</script>\n  ")
	shell.Write(page[at:])
	return shell.Bytes(), csp
}

func (a *consoleAssets) serveShell(w http.ResponseWriter) {
	setConsoleHeaders(w, a.shellCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(a.shell)
}

func (a *consoleAssets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	file := "/" + strings.TrimPrefix(r.URL.Path, "/")
	if file == "/" && a.shell != nil {
		a.serveShell(w)
		return
	}
	consoleHeaders(w)
	if version := a.versions[file]; version != "" {
		w.Header().Set("ETag", `"`+version+`"`)
		// Only the file a version names is kept for good: during a rollout an older replica answers no-cache instead.
		if r.URL.Query().Get("v") == version {
			w.Header().Set("Cache-Control", immutableFile)
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
	}
	if body, ok := a.built[file]; ok {
		contentType := "text/javascript; charset=utf-8"
		if path.Ext(file) == ".map" {
			contentType = "application/json"
		}
		w.Header().Set("Content-Type", contentType)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
		return
	}
	if strings.HasSuffix(file, ".ts") {
		http.NotFound(w, r)
		return
	}
	a.files.ServeHTTP(w, r)
}
