package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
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
	files    http.Handler
	versions map[string]string
	shell    []byte
	shellCSP string
}

func newConsoleAssets(root fs.FS) *consoleAssets {
	a := &consoleAssets{files: http.FileServer(http.FS(root)), versions: map[string]string{}}
	_ = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if body, err := fs.ReadFile(root, p); err == nil {
			sum := sha256.Sum256(body)
			a.versions["/"+p] = hex.EncodeToString(sum[:12])
		}
		return nil
	})
	if index, err := fs.ReadFile(root, "index.html"); err == nil {
		a.shell, a.shellCSP = a.versionedShell(index)
	}
	return a
}

func (a *consoleAssets) url(p string) string { return consoleRoot + p + "?v=" + a.versions[p] }

// versionedShell points the shell's own tags at versioned URLs and maps every module import to one, with the CSP hash
// that lets the browser read the inline import map.
func (a *consoleAssets) versionedShell(index []byte) ([]byte, string) {
	imports := map[string]string{}
	for p := range a.versions {
		if path.Ext(p) == ".js" {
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
	a.files.ServeHTTP(w, r)
}
