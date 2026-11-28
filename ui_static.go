package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

const consoleCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: https:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func consoleHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", consoleCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
}

// Embedded files have no modification time, so each is served with an ETag; without one a browser downloads every module again on every page load.
type consoleAssets struct {
	files http.Handler
	tags  map[string]string
}

func newConsoleAssets(root fs.FS) *consoleAssets {
	a := &consoleAssets{files: http.FileServer(http.FS(root)), tags: map[string]string{}}
	_ = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if body, err := fs.ReadFile(root, p); err == nil {
			sum := sha256.Sum256(body)
			a.tags["/"+p] = `"` + hex.EncodeToString(sum[:12]) + `"`
		}
		return nil
	})
	return a
}

func (a *consoleAssets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	consoleHeaders(w)
	if tag := a.tags["/"+strings.TrimPrefix(r.URL.Path, "/")]; tag != "" {
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "no-cache")
	}
	a.files.ServeHTTP(w, r)
}
