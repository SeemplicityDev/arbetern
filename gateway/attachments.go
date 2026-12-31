package gateway

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	attachTool           = "attach"
	attachDeliverTimeout = 5 * time.Minute
	attachNoTurnText     = "No request is in progress in this session, so no file can be handed over."
	attachBusyText       = "arbetern is taking in as many files as it can hold at once. Try again in a moment."
	attachFailedText     = "The file could not be stored, so it was not taken. Try again in a moment."
)

func (g *gateway) attachmentsFor(s *sessions.Session) *sessions.Attachments {
	if g.o.AttachmentsNote == "" || !g.c.Attaches(s) {
		return nil
	}
	return &sessions.Attachments{Note: g.o.AttachmentsNote}
}

func tooLargeText(limit int64) string {
	return "The file is larger than " + text.Bytes(limit) + ", the most one file may be, so it was not taken."
}

func (g *gateway) refuseFile(w http.ResponseWriter, entry access.Entry, status int, reason string) {
	entry.Kind, entry.Reason = access.AuditDeny, reason
	g.audit(entry)
	writeError(w, status, reason)
}

func (g *gateway) takeFile(w http.ResponseWriter, req *http.Request, entry access.Entry, limit int64, keep func(body io.Reader) (*sessions.Session, sessions.Attachment, error)) (*sessions.Session, sessions.Attachment, bool) {
	refuse := func(status int, reason string) (*sessions.Session, sessions.Attachment, bool) {
		g.refuseFile(w, entry, status, reason)
		return nil, sessions.Attachment{}, false
	}
	if limit > 0 && req.ContentLength > limit {
		return refuse(http.StatusRequestEntityTooLarge, tooLargeText(limit))
	}
	give, ok := g.bodies.take(store.PartSize)
	if !ok {
		w.Header().Set("Retry-After", "5")
		return refuse(http.StatusServiceUnavailable, attachBusyText)
	}
	start := time.Now()
	s, a, err := func() (*sessions.Session, sessions.Attachment, error) {
		defer give()
		return keep(http.MaxBytesReader(w, req.Body, limit))
	}()
	var (
		refused sessions.AttachRefused
		tooBig  *http.MaxBytesError
	)
	switch {
	case errors.As(err, &refused):
		return refuse(http.StatusForbidden, string(refused))
	case errors.As(err, &tooBig):
		return refuse(http.StatusRequestEntityTooLarge, tooLargeText(limit))
	case err != nil:
		logger.Error("a session's file was not stored", logs.SessionAttr(entry.Session), logs.ErrAttr(err))
		entry.Kind, entry.Allowed, entry.Detail, entry.TookMS = access.AuditTool, true, "failed", time.Since(start).Milliseconds()
		g.audit(entry)
		writeError(w, http.StatusServiceUnavailable, attachFailedText)
		return nil, sessions.Attachment{}, false
	}
	entry.Kind, entry.Allowed, entry.Args, entry.TookMS = access.AuditTool, true, a.Name, time.Since(start).Milliseconds()
	entry.Detail = fmt.Sprintf("%d bytes", a.Size)
	g.audit(entry)
	return s, a, true
}

func (g *gateway) handleAttach(w http.ResponseWriter, req *http.Request) {
	s := callerFrom(req).s
	entry := access.Entry{Session: s.ID, Principal: s.Speaker().ID, Tool: attachTool, Args: text.OneLine(req.PathValue("name"), maxEventField)}
	if s.Withholds() {
		// A name given after a sensitive read can carry what was read, like any other argument.
		entry.Args = fmt.Sprintf("<%d bytes withheld>", len(req.PathValue("name")))
	}
	if req.ContentLength >= 0 {
		entry.Detail = fmt.Sprintf("%d bytes", req.ContentLength)
	}
	switch {
	case !s.Serving(time.Now()):
		g.refuseFile(w, entry, http.StatusForbidden, sessionClosedText)
		return
	case s.Turn == nil:
		g.refuseFile(w, entry, http.StatusForbidden, attachNoTurnText)
		return
	}
	s, a, ok := g.takeFile(w, req, entry, g.c.Config().MaxAttachmentBytes, func(body io.Reader) (*sessions.Session, sessions.Attachment, error) {
		return g.c.Attach(req.Context(), s, req.PathValue("name"), body)
	})
	if !ok {
		return
	}
	logger.Info("session handed a file over", logs.SessionAttr(s.ID), logs.NameAttr(a.Name), logs.BytesAttr(a.Size))

	out := sessions.AttachResponse{Attachment: a}
	if base := g.o.ConsoleURL; base != "" {
		out.URL, out.Page = base+sessions.AttachmentPath(s.ID, a.Name), base+sessions.PagePath(s.ID)
	}
	if deliver := g.c.Hooks(s.Kind).Attached; deliver != nil {
		// The file is stored by now, so taking it on does not stop with a pod that hung up.
		ctx, done := detached(req.Context(), attachDeliverTimeout)
		defer done()
		var err error
		if out.Posted, err = deliver(ctx, s, a); err != nil {
			logger.Warn("a handed-over file was stored but not taken on", logs.SessionAttr(s.ID), logs.NameAttr(a.Name), logs.ErrAttr(err))
			out.Posted, out.NotPosted = "", "It could not be posted where this session answers."
		}
		if out.Posted != "" {
			if err := g.c.NotePosted(ctx, s.ID, a.Name, out.Posted); err != nil {
				logger.Warn("where a handed-over file was posted could not be noted", logs.SessionAttr(s.ID), logs.NameAttr(a.Name), logs.ErrAttr(err))
			}
		}
	}
	// The route's deadline counts from the first byte, and a long upload followed by a slow post can outlast it.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(requestTimeout))
	writeJSON(w, out)
}
