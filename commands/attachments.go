package commands

import (
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	maxToolAttachments = 10
	attachmentsIntro   = `"attachments":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"OPTIONAL. Files this session handed over with arbetern-session attach, by the names it printed. `
	keptUntilLayout    = "2 Jan 2006"
)

// SessionFile is a file the session handed over.
type SessionFile struct {
	Name        string
	Size        int64
	ContentType string
	ExpiresAt   time.Time
	// URL opens the file in the console; empty where the console's address is not known.
	URL string
	// Posted is set when the file reached the place the session answers in, as it was handed over.
	Posted bool
}

// SessionFiles reads the files a session handed over, for the tools that take them to where they write.
type SessionFiles interface {
	List(ctx context.Context) ([]SessionFile, error)
	Open(ctx context.Context, name string) (io.ReadCloser, error)
}

func attachmentsParam(placed string) string {
	return attachmentsIntro + placed + `"}`
}

func (h *GeneralHandler) pickFiles(ctx context.Context, names []string) ([]SessionFile, string) {
	var wanted []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(wanted, n) {
			wanted = append(wanted, n)
		}
	}
	switch {
	case len(wanted) == 0:
		return nil, ""
	case len(wanted) > maxToolAttachments:
		return nil, fmt.Sprintf("Error: 'attachments' names %d files, and one call takes %d at most. Nothing was written.", len(wanted), maxToolAttachments)
	case h.files == nil:
		return nil, "Error: 'attachments' names files a session handed over, and this call belongs to no session that keeps any. Nothing was written."
	}
	kept, err := h.files.List(ctx)
	if err != nil {
		return nil, fmt.Sprintf("Error reading the files this session handed over: %v. Nothing was written.", err)
	}
	var out []SessionFile
	for _, name := range wanted {
		i := slices.IndexFunc(kept, func(f SessionFile) bool { return f.Name == name || f.Name == path.Base(name) })
		if i < 0 {
			have := "it has handed over none"
			if len(kept) > 0 {
				have = "it handed over " + fileNames(kept)
			}
			return nil, fmt.Sprintf("Error: this session handed over no file named %q (%s). Hand the file over from the shell first with `arbetern-session attach <file>`, then pass the name that prints. Nothing was written.", name, have)
		}
		if !slices.ContainsFunc(out, func(f SessionFile) bool { return f.Name == kept[i].Name }) {
			out = append(out, kept[i])
		}
	}
	return out, ""
}

// A public repository gets no link into the console, as its writes carry none; an unreadable visibility counts as public.
func (h *GeneralHandler) repoAttachments(ctx context.Context, owner, repo string, names []string) (block, errMsg string) {
	files, errMsg := h.pickFiles(ctx, names)
	if errMsg != "" || len(files) == 0 {
		return "", errMsg
	}
	if slices.ContainsFunc(files, func(f SessionFile) bool { return f.URL == "" }) {
		return "", "Error: this deployment has no console address, so a handed-over file cannot be linked from GitHub. Nothing was written."
	}
	if public, err := h.ghClient.IsPublic(ctx, owner, repo); public || err != nil {
		return "", fmt.Sprintf("Error: %s/%s is public, or its visibility could not be read, and a handed-over file is linked from arbetern's console, which only signed-in people open: leave 'attachments' out. Nothing was written.", owner, repo)
	}
	return "\n\n" + attachmentLinks(files), ""
}

func (h *GeneralHandler) sendFiles(ctx context.Context, files []SessionFile, send func([]httpx.File) error) error {
	out, release := h.outgoing(ctx, files)
	defer release()
	return send(out)
}

func fileNames(files []SessionFile) string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	return strings.Join(names, ", ")
}

func fileSummary(files []SessionFile) string {
	return quotedFiles(files, "")
}

// The quote keeps a text that reads Markdown from taking an underscore in a name as formatting.
func quotedFiles(files []SessionFile, quote string) string {
	parts := make([]string, len(files))
	for i, f := range files {
		parts[i] = fmt.Sprintf("%s%s%s (%s)", quote, f.Name, quote, text.Bytes(f.Size))
	}
	return strings.Join(parts, ", ")
}

func totalSize(files []SessionFile) (n int64) {
	for _, f := range files {
		n += f.Size
	}
	return n
}

// lazyFile opens a file when its first byte is asked for, so one queued behind a slow upload holds no connection open.
type lazyFile struct {
	open func() (io.ReadCloser, error)

	// A server may refuse an upload before it has read it, and the client then goes on reading while release runs.
	mu     sync.Mutex
	body   io.ReadCloser
	closed bool
}

func (l *lazyFile) Read(p []byte) (int, error) {
	l.mu.Lock()
	body, closed := l.body, l.closed
	l.mu.Unlock()
	if body == nil && !closed {
		opened, err := l.open()
		if err != nil {
			return 0, err
		}
		body, closed = opened, !l.keep(opened)
	}
	if closed {
		return 0, io.EOF
	}
	n, err := body.Read(p)
	if err != nil {
		l.release()
	}
	return n, err
}

func (l *lazyFile) keep(body io.ReadCloser) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		_ = body.Close()
		return false
	}
	l.body = body
	return true
}

func (l *lazyFile) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.body != nil {
		_ = l.body.Close()
	}
	l.body, l.closed = nil, true
}

func (h *GeneralHandler) outgoing(ctx context.Context, files []SessionFile) (out []httpx.File, release func()) {
	var opened []*lazyFile
	for _, f := range files {
		body := &lazyFile{open: func() (io.ReadCloser, error) { return h.files.Open(ctx, f.Name) }}
		opened = append(opened, body)
		out = append(out, httpx.File{Name: f.Name, ContentType: f.ContentType, Size: f.Size, Body: body})
	}
	return out, func() {
		for _, body := range opened {
			body.release()
		}
	}
}

func attachmentLinks(files []SessionFile) string {
	var b strings.Builder
	b.WriteString("**Attachments**, open for people signed in to arbetern:\n")
	for _, f := range files {
		fmt.Fprintf(&b, "- [%s](%s), %s, kept until %s\n", f.Name, f.URL, text.Bytes(f.Size), f.ExpiresAt.UTC().Format(keptUntilLayout))
	}
	return strings.TrimRight(b.String(), "\n")
}
