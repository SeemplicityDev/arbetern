package httpx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

const maxTaggedBody = 4 << 20

// Conditional tags 200 answers to GET with an ETag of their body and answers 304 when If-None-Match names it.
func Conditional(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		tw := &taggingWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(tw, r)
		tw.finish(r.Header.Get("If-None-Match"))
	})
}

type taggingWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	passthrough bool
	buf         bytes.Buffer
}

func (t *taggingWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

func (t *taggingWriter) WriteHeader(code int) {
	if t.wroteHeader {
		return
	}
	t.wroteHeader = true
	t.status = code
	if code != http.StatusOK || t.Header().Get("ETag") != "" || strings.HasPrefix(t.Header().Get("Content-Type"), "text/event-stream") {
		t.passthrough = true
		t.ResponseWriter.WriteHeader(code)
	}
}

func (t *taggingWriter) Write(p []byte) (int, error) {
	if !t.wroteHeader {
		t.WriteHeader(http.StatusOK)
	}
	if t.passthrough {
		return t.ResponseWriter.Write(p)
	}
	if t.buf.Len()+len(p) <= maxTaggedBody {
		return t.buf.Write(p)
	}
	t.passthrough = true
	t.ResponseWriter.WriteHeader(t.status)
	if _, err := t.ResponseWriter.Write(t.buf.Bytes()); err != nil {
		return 0, err
	}
	t.buf = bytes.Buffer{}
	return t.ResponseWriter.Write(p)
}

func (t *taggingWriter) finish(ifNoneMatch string) {
	if t.passthrough || !t.wroteHeader {
		return
	}
	sum := sha256.Sum256(t.buf.Bytes())
	tag := `"` + hex.EncodeToString(sum[:16]) + `"`
	t.Header().Set("ETag", tag)
	if etagListed(ifNoneMatch, tag) {
		t.ResponseWriter.WriteHeader(http.StatusNotModified)
		return
	}
	t.ResponseWriter.WriteHeader(t.status)
	_, _ = t.ResponseWriter.Write(t.buf.Bytes())
}

func etagListed(header, tag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == tag {
			return true
		}
	}
	return false
}
