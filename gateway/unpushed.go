package gateway

import (
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	keepUnpushedTool = "keep_unpushed"
	maxUnpushedRef   = 200
)

func unpushedOf(req *http.Request) (u sessions.Unpushed, ok bool) {
	owner, repo, q := req.PathValue("owner"), req.PathValue("repo"), req.URL.Query()
	u = sessions.Unpushed{Repo: owner + "/" + repo, Base: q.Get("base"), Branch: text.OneLine(q.Get("branch"), maxUnpushedRef), Base64: q.Get("base64") == "true"}
	var badFiles, badLeft error
	u.Files, badFiles = strconv.Atoi(q.Get("files"))
	u.LeftOut, badLeft = strconv.Atoi(q.Get("left_out"))
	return u, badFiles == nil && badLeft == nil && min(u.Files, u.LeftOut) >= 0 && validRepo(owner, repo) && objectIDRe.MatchString(u.Base)
}

func (g *gateway) handleUnpushed(w http.ResponseWriter, req *http.Request) {
	// A session is closing by the time it calls this, so whether it still serves is not asked.
	s := callerFrom(req).s
	u, ok := unpushedOf(req)
	if !ok {
		writeError(w, http.StatusBadRequest, "name the repository, the commit the changes are on top of, and how many files are in and left out")
		return
	}
	entry := access.Entry{Session: s.ID, Principal: s.Speaker().ID, Tool: keepUnpushedTool, Args: u.Repo}
	if s.Withholds() {
		entry.Args = fmt.Sprintf("<%d bytes withheld>", len(u.Repo))
	}
	_, a, ok := g.takeFile(w, req, entry, sessions.MaxUnpushedBytes, func(body io.Reader) (*sessions.Session, sessions.Attachment, error) {
		return g.c.KeepUnpushed(req.Context(), s, u, body)
	})
	if !ok {
		return
	}
	logger.Info("what a session had not pushed is kept with it", logs.SessionAttr(s.ID), logs.NameAttr(a.Name), logs.BytesAttr(a.Size))
	w.WriteHeader(http.StatusNoContent)
}
