package sessions

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

// Every attachment is stored with this object tag, by which one lifecycle rule of the bucket expires them all.
const (
	AttachmentTag      = "arbetern-retention"
	AttachmentTagValue = "attachments"
)

const (
	// MaxAttachments is how many files one session may hand over.
	MaxAttachments = 20
	// DefaultAttachmentRetention is how long a handed-over file is kept where a deployment sets nothing.
	DefaultAttachmentRetention = 7 * 24 * time.Hour

	// StashRef is where git keeps the changes that were stashed last.
	StashRef = "refs/stash"
	// MaxUnpushedBytes is how large one patch of changes that were not pushed may be.
	MaxUnpushedBytes = 4 << 20

	maxAttachmentName = 120
	maxUnpushed       = 10
	binaryType        = "application/octet-stream"
	patchExt          = ".patch"
)

var (
	attachmentNameRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

	attachmentTypes = map[string]string{
		".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
		".webm": "video/webm", ".mp4": "video/mp4", ".mov": "video/quicktime",
		".pdf": "application/pdf", ".zip": "application/zip", ".gz": "application/gzip", ".tgz": "application/gzip", ".tar": "application/x-tar",
		".json": "application/json", ".har": "application/json", ".xml": "application/xml", ".html": "text/html",
		".csv": "text/csv", ".txt": "text/plain", ".log": "text/plain", ".md": "text/markdown", patchExt: "text/x-patch",
	}
)

// AttachRefused says, in words for the session, why a file it handed over was not taken.
type AttachRefused string

func (e AttachRefused) Error() string { return string(e) }

// Attachment is a file a session handed over; it is kept beside the session's record until ExpiresAt.
type Attachment struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	// Turn is the request the file was handed over in.
	Turn      string    `json:"turn,omitempty"`
	At        time.Time `json:"at"`
	ExpiresAt time.Time `json:"expires_at"`
	// PostedIn names the place the session answers in, once the file was posted there.
	PostedIn string `json:"posted_in,omitempty"`
	// Unpushed is set on a patch of changes the session had not pushed when it ended.
	Unpushed *Unpushed `json:"unpushed,omitempty"`
}

// Unpushed says which changes a kept patch holds.
type Unpushed struct {
	// Repo is owner/name, and Base the commit of it that the changes are on top of.
	Repo string `json:"repo"`
	Base string `json:"base"`
	// Branch is StashRef for changes that were stashed.
	Branch string `json:"branch,omitempty"`
	Files  int    `json:"files"`
	// LeftOut counts new files that are not in the patch: large ones, ones beyond a number, ones named like a secret.
	LeftOut int `json:"left_out,omitempty"`
	// Base64 is set when the patch holds text that is not UTF-8, which a session can only read encoded.
	Base64 bool `json:"base64,omitempty"`
}

// Kept reports whether the file is still held at now.
func (a Attachment) Kept(now time.Time) bool { return now.Before(a.ExpiresAt) }

// AttachmentPath is where the console API serves a session's file.
func AttachmentPath(id, name string) string { return "/api/sessions/" + id + "/attachments/" + name }

// AttachmentName turns the name a pod gave a file into the one it is stored under.
func AttachmentName(raw string) (string, bool) {
	name := path.Base(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"))
	name = strings.Trim(attachmentNameRe.ReplaceAllString(name, "-"), ".-")
	return name, name != "" && len(name) <= maxAttachmentName
}

func attachmentType(name string) string {
	if t, ok := attachmentTypes[strings.ToLower(path.Ext(name))]; ok {
		return t
	}
	return binaryType
}

func attachmentKey(id, name string) string { return Prefix + id + "/attachments/" + name }

// Attaches reports whether the session may hand files over: that takes a workspace to make them in, on a deployment that keeps them.
func (c *Controller) Attaches(s *Session) bool {
	return c.cfg.MaxAttachmentBytes > 0 && s.Harness != nil && s.Harness.Size == SizeCode
}

func nameTaken(name string) AttachRefused {
	return AttachRefused(fmt.Sprintf("This session already handed over a file named %s, and a file that was handed over is never replaced. Hand this one over under another name.", name))
}

func (c *Controller) attachRefusal(s *Session, name string) error {
	switch {
	case !c.Attaches(s):
		return AttachRefused("This session cannot hand files over.")
	case s.Withholds():
		return AttachRefused("This session has read data marked sensitive, so it hands no files over: a file could carry that data into storage.")
	case s.attached(name):
		return nameTaken(name)
	case len(s.Attachments) >= MaxAttachments:
		return AttachRefused(fmt.Sprintf("This session has handed over %d files, as many as one session may.", MaxAttachments))
	}
	return nil
}

// Attach stores a file the session hands over and lists it on the session's record; a refusal is an AttachRefused.
func (c *Controller) Attach(ctx context.Context, s *Session, rawName string, body io.Reader) (*Session, Attachment, error) {
	name, ok := AttachmentName(rawName)
	if !ok {
		return nil, Attachment{}, AttachRefused(fmt.Sprintf("Name the file in letters, digits, dots, hyphens and underscores, at most %d characters.", maxAttachmentName))
	}
	a := Attachment{Name: name}
	if s.Turn != nil {
		a.Turn = s.Turn.Key
	}
	return c.attach(ctx, s, a, body, func(cur *Session) error {
		switch refusal := c.attachRefusal(cur, name); {
		case refusal != nil:
			return refusal
		case a.Turn != "" && (cur.Turn == nil || cur.Turn.Key != a.Turn):
			return AttachRefused("The request this file was made for is over, so the file was not taken.")
		}
		return nil
	})
}

// KeepsUnpushed reports whether what the session has not pushed is kept when it ends.
func (c *Controller) KeepsUnpushed(s *Session) bool {
	return c.Attaches(s) && c.Hooks(s.Kind).KeepUnpushed
}

// KeepUnpushed stores a patch of what an ending session had not pushed; a refusal is an AttachRefused.
func (c *Controller) KeepUnpushed(ctx context.Context, s *Session, u Unpushed, patch io.Reader) (*Session, Attachment, error) {
	a := Attachment{Unpushed: &u, Name: u.fileName(1)}
	for n := 2; s.attached(a.Name); n++ {
		a.Name = u.fileName(n)
	}
	return c.attach(ctx, s, a, patch, func(cur *Session) error {
		kept := 0
		for _, other := range cur.Attachments {
			if other.Unpushed != nil {
				kept++
			}
		}
		switch {
		case !c.KeepsUnpushed(cur):
			return AttachRefused("The changes of this session are not kept.")
		case cur.Withholds():
			return AttachRefused("This session has read data marked sensitive, so its changes are not kept: they could carry that data into storage.")
		case cur.attached(a.Name):
			return nameTaken(a.Name)
		case kept >= maxUnpushed:
			return AttachRefused(fmt.Sprintf("%d patches are kept already, as many as are kept of one session.", maxUnpushed))
		}
		return nil
	})
}

func (u Unpushed) fileName(n int) string {
	_, repo, _ := strings.Cut(u.Repo, "/")
	name := "unpushed-" + repo
	if branch := attachmentNameRe.ReplaceAllString(strings.TrimPrefix(u.Branch, "refs/"), "-"); branch != "" {
		name += "-" + branch
	}
	if n > 1 {
		name = fmt.Sprintf("%s-%d", name[:min(len(name), maxAttachmentName/2)], n)
	}
	return name[:min(len(name), maxAttachmentName-len(patchExt))] + patchExt
}

// Unpushed lists the patches of what the session had not pushed when it ended, as far as they are still held at now.
func (s *Session) Unpushed(now time.Time) []Attachment {
	return slices.DeleteFunc(slices.Clone(s.Attachments), func(a Attachment) bool { return a.Unpushed == nil || !a.Kept(now) })
}

func (s *Session) attached(name string) bool {
	return slices.ContainsFunc(s.Attachments, func(a Attachment) bool { return a.Name == name })
}

func (c *Controller) attach(ctx context.Context, s *Session, a Attachment, body io.Reader, refuse func(cur *Session) error) (*Session, Attachment, error) {
	if err := refuse(s); err != nil {
		return nil, Attachment{}, err
	}
	name := a.Name
	a.ContentType = attachmentType(name)
	in := bufio.NewReader(body)
	if _, err := in.Peek(1); errors.Is(err, io.EOF) {
		return nil, Attachment{}, AttachRefused("The file is empty, so it was not taken.")
	}
	// Written only where nothing is stored yet, so whatever is removed below is this hand-over's own object.
	size, err := c.b.PutStream(ctx, attachmentKey(s.ID, name), in, a.ContentType, map[string]string{AttachmentTag: AttachmentTagValue}, store.Condition{IfNoneMatch: true})
	switch {
	case errors.Is(err, store.ErrConflict):
		return nil, Attachment{}, nameTaken(name)
	case err != nil:
		return nil, Attachment{}, err
	}
	a.Size = size
	var refusal error
	cur, err := c.update(ctx, s.ID, func(cur *Session) bool {
		// Checked again on the record as it stands now: the session may have read sensitive data, or ended, while the file came in.
		refusal = refuse(cur)
		if refusal == nil && !cur.State.Open() {
			refusal = AttachRefused("The session has ended, so the file was not taken.")
		}
		if refusal != nil {
			return false
		}
		a.At = c.now().UTC()
		a.ExpiresAt = a.At.Add(c.cfg.AttachmentRetention)
		cur.Attachments = append(cur.Attachments, a)
		return true
	})
	if err == nil {
		err = refusal
	}
	if err != nil {
		c.dropAttachment(ctx, s.ID, name)
		return nil, Attachment{}, err
	}
	c.wake(s.ID)
	return cur, a, nil
}

// NotePosted records where a handed-over file was posted.
func (c *Controller) NotePosted(ctx context.Context, id, name, where string) error {
	_, err := c.update(ctx, id, func(s *Session) bool {
		i := slices.IndexFunc(s.Attachments, func(a Attachment) bool { return a.Name == name })
		if i < 0 || s.Attachments[i].PostedIn == where {
			return false
		}
		s.Attachments[i].PostedIn = where
		return true
	})
	return err
}

func (c *Controller) dropAttachment(ctx context.Context, id, name string) {
	if err := c.b.Delete(context.WithoutCancel(ctx), attachmentKey(id, name), ""); err != nil {
		logger.Warn("a file that was not taken could not be removed", logs.SessionAttr(id), logs.NameAttr(name), logs.ErrAttr(err))
	}
}

// OpenAttachment reads a file the session handed over, or ErrNotFound once it is no longer kept.
func (c *Controller) OpenAttachment(ctx context.Context, s *Session, name, byteRange string) (Attachment, *store.Blob, error) {
	i := slices.IndexFunc(s.Attachments, func(a Attachment) bool { return a.Name == name })
	if i < 0 || !s.Attachments[i].Kept(c.now()) {
		return Attachment{}, nil, ErrNotFound
	}
	blob, err := c.b.Open(ctx, attachmentKey(s.ID, name), byteRange)
	if errors.Is(err, store.ErrNotFound) {
		return Attachment{}, nil, ErrNotFound
	}
	return s.Attachments[i], blob, err
}
