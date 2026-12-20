package httpx

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const minCompressBytes = 1 << 10

var gzipWriters = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
	return w
}}

// Compress gzips text answers of at least 1 KiB to GET requests whose client accepts gzip; event streams, ranges and
// other methods pass through untouched.
func Compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		if !acceptsGzip(r.Header.Values("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressWriter{ResponseWriter: w}
		next.ServeHTTP(cw, r)
		cw.close()
	})
}

func acceptsGzip(values []string) bool {
	gzipQ, anyQ := -1.0, -1.0
	for _, v := range values {
		for part := range strings.SplitSeq(v, ",") {
			coding, params, _ := strings.Cut(part, ";")
			q := 1.0
			if name, val, ok := strings.Cut(params, "="); ok && strings.EqualFold(strings.TrimSpace(name), "q") {
				if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
					q = f
				}
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip", "x-gzip":
				gzipQ = q
			case "*":
				anyQ = q
			}
		}
	}
	if gzipQ >= 0 {
		return gzipQ > 0
	}
	return anyQ > 0
}

func compressible(code int, h http.Header) bool {
	if code != http.StatusOK || h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" {
		return false
	}
	if n, err := strconv.Atoi(h.Get("Content-Length")); err == nil && n < minCompressBytes {
		return false
	}
	media, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	switch {
	case media == "text/event-stream":
		return false
	case strings.HasPrefix(media, "text/"), strings.HasSuffix(media, "+json"), strings.HasSuffix(media, "+xml"):
		return true
	}
	switch media {
	case "application/json", "application/javascript", "application/xml":
		return true
	}
	return false
}

type compressMode byte

const (
	undecided compressMode = iota
	buffering
	plain
	gzipped
)

type compressWriter struct {
	http.ResponseWriter
	mode   compressMode
	status int
	buf    []byte
	gz     *gzip.Writer
}

func (c *compressWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *compressWriter) WriteHeader(code int) {
	if c.mode != undecided {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		c.ResponseWriter.WriteHeader(code)
		return
	}
	c.status = code
	if compressible(code, c.Header()) {
		c.mode = buffering
		return
	}
	c.mode = plain
	c.ResponseWriter.WriteHeader(code)
}

func (c *compressWriter) Write(p []byte) (int, error) {
	if c.mode == undecided {
		if _, set := c.Header()["Content-Type"]; !set {
			c.Header().Set("Content-Type", http.DetectContentType(p))
		}
		c.WriteHeader(http.StatusOK)
	}
	switch c.mode {
	case gzipped:
		return c.gz.Write(p)
	case buffering:
		c.buf = append(c.buf, p...)
		if len(c.buf) < minCompressBytes {
			return len(p), nil
		}
		if err := c.startGzip(); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	return c.ResponseWriter.Write(p)
}

func (c *compressWriter) startGzip() error {
	h := c.Header()
	h.Del("Content-Length")
	h.Del("Accept-Ranges")
	h.Set("Content-Encoding", "gzip")
	// The compressed body is another representation of the same content, so its validator is a weak one.
	if tag := h.Get("ETag"); tag != "" && !strings.HasPrefix(tag, "W/") {
		h.Set("ETag", "W/"+tag)
	}
	c.ResponseWriter.WriteHeader(c.status)
	c.gz = gzipWriters.Get().(*gzip.Writer)
	c.gz.Reset(c.ResponseWriter)
	c.mode = gzipped
	buffered := c.buf
	c.buf = nil
	_, err := c.gz.Write(buffered)
	return err
}

func (c *compressWriter) Flush() {
	if c.mode == undecided {
		c.WriteHeader(http.StatusOK)
	}
	if c.mode == buffering && c.startGzip() != nil {
		return
	}
	if c.mode == gzipped && c.gz.Flush() != nil {
		return
	}
	_ = http.NewResponseController(c.ResponseWriter).Flush()
}

func (c *compressWriter) close() {
	switch c.mode {
	case buffering:
		c.ResponseWriter.WriteHeader(c.status)
		_, _ = c.ResponseWriter.Write(c.buf)
	case gzipped:
		_ = c.gz.Close()
		c.gz.Reset(io.Discard)
		gzipWriters.Put(c.gz)
	}
}
