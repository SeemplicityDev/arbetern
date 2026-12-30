package api

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/sessions"
)

const (
	// attachmentSendTimeout replaces the listener's write timeout, which a large file over a slow link would not fit in.
	attachmentSendTimeout = 30 * time.Minute

	downloadPolicy = "sandbox; default-src 'none'"
	// A browser draws a picture or a video with a viewer of its own, which styles itself and reads the file again;
	// in a sandbox that second read arrives without the person's sign-in.
	shownPolicy = "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'"
)

// Any other kind is answered as a download, so a file a session made never runs as a page of the console.
var shownInPlace = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "video/webm": true, "video/mp4": true,
}

func (a *API) handleAttachment(w http.ResponseWriter, r *http.Request) {
	_, s, ok := a.session(w, r)
	if !ok {
		return
	}
	file, body, err := a.ctrl.OpenAttachment(r.Context(), s, r.PathValue("name"), r.Header.Get("Range"))
	switch {
	case errors.Is(err, sessions.ErrNotFound):
		apiError(w, http.StatusNotFound, "this session keeps no such file: the files a session hands over are kept for a limited time")
		return
	case errors.Is(err, store.ErrRange):
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", file.Size))
		apiError(w, http.StatusRequestedRangeNotSatisfiable, "the file has no such range")
		return
	case err != nil:
		logger.Error("a session's file could not be read", logs.SessionAttr(s.ID), logs.NameAttr(file.Name), logs.ErrAttr(err))
		apiError(w, http.StatusBadGateway, "could not read the file")
		return
	}
	defer func() { _ = body.Body.Close() }()
	disposition, policy := "attachment", downloadPolicy
	if shownInPlace[file.ContentType] {
		disposition, policy = "inline", shownPolicy
	}
	h := w.Header()
	h.Set("Content-Type", file.ContentType)
	h.Set("Content-Length", strconv.FormatInt(body.Size, 10))
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": file.Name}))
	h.Set("ETag", `"`+body.ETag+`"`)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", policy)
	status := http.StatusOK
	if body.ContentRange != "" {
		h.Set("Content-Range", body.ContentRange)
		status = http.StatusPartialContent
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(attachmentSendTimeout))
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, body.Body); err != nil {
		if r.Context().Err() == nil {
			logger.Warn("a session's file was not sent whole", logs.SessionAttr(s.ID), logs.NameAttr(file.Name), logs.ErrAttr(err))
		}
		// Returning would end the answer in good order, and a compressed one would then pass for the whole file.
		panic(http.ErrAbortHandler)
	}
}
