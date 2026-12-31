package supervisor

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/sessions"
)

const (
	checkoutDepth = 3
	maxCheckouts  = 20
	maxHeads      = 10
	askRemoteTime = 6 * time.Second
	maxListing    = 32 << 20

	maxNewFiles = 2000
	maxNewFile  = 512 << 10
	maxNewBytes = 2 << 20
)

var (
	remoteRepoRe = regexp.MustCompile(`[/:]([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9._-]{1,100}?)(?:\.git)?/?$`)
	commitIDRe   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

	secretNameRe  = regexp.MustCompile(`(?i)^(?:\.env(?:\..+)?|\.netrc|\.npmrc|\.pypirc|\.git-credentials|credentials(?:\.json)?|id_(?:rsa|dsa|ecdsa|ed25519)|.+\.(?:pem|key|p12|pfx|jks|keystore))$`)
	exampleNameRe = regexp.MustCompile(`(?i)\.(?:example|sample|template|dist)$`)

	errTooLarge = errors.New("the changes are larger than what is kept")
)

type change struct {
	sessions.Unpushed
	patch []byte
}

func checkouts(workspace string) []string {
	var out []string
	_ = filepath.WalkDir(workspace, func(dir string, d fs.DirEntry, err error) error {
		switch {
		case err != nil || !d.IsDir():
			return nil
		case len(out) == maxCheckouts:
			return fs.SkipAll
		case d.Name() == ".git" || d.Name() == "node_modules":
			return fs.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			out = append(out, dir)
		}
		if rel, err := filepath.Rel(workspace, dir); err != nil || strings.Count(rel, string(filepath.Separator)) >= checkoutDepth-1 {
			return fs.SkipDir
		}
		return nil
	})
	return out
}

func secretFile(name string) bool {
	base := path.Base(name)
	return secretNameRe.MatchString(base) && !exampleNameRe.MatchString(base)
}

type checkout struct {
	dir string
	env []string
}

func unpushedIn(ctx context.Context, dir string, env []string) ([]change, error) {
	// A blob the clone left out cannot be fetched any more by now, and asking for it would only take time.
	g := checkout{dir: dir, env: append(slices.Clone(env), "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0")}
	m := remoteRepoRe.FindStringSubmatch(g.line(ctx, "config", "--get", "remote.origin.url"))
	if m == nil || m[2] == "." || m[2] == ".." {
		return nil, nil
	}
	known := g.known(ctx)
	var out []change
	var errs []error
	take := func(c change, err error) {
		switch {
		case err != nil:
			errs = append(errs, err)
		case len(c.patch) > 0:
			c.Repo, c.Base64 = m[1]+"/"+m[2], !utf8.Valid(c.patch)
			c.Files = bytes.Count(append([]byte("\n"), c.patch...), []byte("\ndiff --git "))
			out = append(out, c)
		}
	}
	take(g.checkedOut(ctx, known))
	for _, ref := range g.heads(ctx, known) {
		c, err := g.commits(ctx, ref, known)
		if err != nil {
			err = fmt.Errorf("%s: %w", strings.TrimPrefix(ref, "refs/heads/"), err)
		}
		take(c, err)
	}
	// An error is about the rest: what was found is good beside it.
	return out, errors.Join(errs...)
}

func (g checkout) known(ctx context.Context) []string {
	tracked, _ := g.run(ctx, "", maxListing, "for-each-ref", "--format=%(objectname)", "refs/remotes")
	soon, cancel := context.WithTimeout(ctx, askRemoteTime)
	defer cancel()
	// Git keeps no record of a branch pushed from a shallow or a single-branch clone, so the remote itself is asked, in the
	// first version of the protocol: it answers in one request, the only one a session may still make once it is closing.
	listed, _ := g.run(soon, "", maxListing, "-c", "protocol.version=0", "ls-remote", "--quiet", "origin")
	fetched, _ := os.ReadFile(g.path(ctx, "FETCH_HEAD"))
	var out []string
	for line := range strings.Lines(string(tracked) + string(listed) + string(fetched)) {
		if id, _, _ := strings.Cut(strings.TrimSpace(line), "\t"); commitIDRe.MatchString(id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (g checkout) heads(ctx context.Context, known []string) []string {
	var out []string
	for line := range strings.Lines(g.line(ctx, "for-each-ref", "--sort=-committerdate", "--format=%(objectname) %(refname) %(worktreepath)", "refs/heads", sessions.StashRef)) {
		id, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		// To git a branch whose rebase was left halfway is checked out nowhere.
		ref, at, _ := strings.Cut(rest, " ")
		if _, pushed := slices.BinarySearch(known, id); !pushed && at == "" && len(out) < maxHeads {
			out = append(out, ref)
		}
	}
	return out
}

func (g checkout) base(ctx context.Context, ref string, known []string) (string, error) {
	if len(known) == 0 {
		return "", errors.New("nothing is known of what its remote has")
	}
	out, err := g.run(ctx, ref+"\n^"+strings.Join(known, "\n^")+"\n", maxListing, "rev-list", "--boundary", "--ignore-missing", "--stdin")
	if err != nil {
		return "", err
	}
	args := []string{"merge-base", ref}
	for line := range strings.Lines(string(out)) {
		if commit, shared := strings.CutPrefix(strings.TrimSpace(line), "-"); shared {
			args = append(args, commit)
		}
	}
	switch {
	case len(bytes.TrimSpace(out)) == 0: // all of it was pushed
		args = []string{"rev-parse", ref + "^{commit}"}
	case len(args) == 2:
		return "", errors.New("its history has nothing in common with the remote's")
	}
	if base := g.line(ctx, args...); base != "" {
		return base, nil
	}
	return "", errors.New("the commit its changes are on top of was not found")
}

func (g checkout) commits(ctx context.Context, ref string, known []string) (c change, err error) {
	if c.Base, err = g.base(ctx, ref, known); err != nil || c.Base == g.line(ctx, "rev-parse", ref+"^{commit}") {
		return c, err
	}
	c.Branch = strings.TrimPrefix(ref, "refs/heads/")
	c.patch, c.LeftOut, err = g.diff(ctx, c.Base, ref)
	return c, err
}

func (g checkout) checkedOut(ctx context.Context, known []string) (c change, err error) {
	raw, err := os.ReadFile(g.path(ctx, "index"))
	if errors.Is(err, fs.ErrNotExist) {
		// A clone whose files were never checked out: to git they would all count as deleted.
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if c.Base, err = g.base(ctx, "HEAD", known); err != nil {
		return c, err
	}
	c.Branch = g.line(ctx, "symbolic-ref", "--short", "-q", "HEAD")
	tmp, err := os.MkdirTemp("", "arbetern-unpushed-")
	if err != nil {
		return c, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	index := filepath.Join(tmp, "index")
	if err := os.WriteFile(index, raw, 0o600); err != nil {
		return c, err
	}
	g.env = append(slices.Clone(g.env), "GIT_INDEX_FILE="+index)
	// Files git cannot read are left out, and the exit status that tells of them does not matter here.
	_, _ = g.run(ctx, "", maxListing, "add", "--update", "--ignore-errors")
	c.patch, c.LeftOut, err = g.diff(ctx, "--cached", c.Base)
	fresh, left := g.newFiles(ctx)
	if c.LeftOut += left; len(fresh) == 0 {
		return c, err
	}
	literal := checkout{dir: g.dir, env: append(slices.Clone(g.env), "GIT_LITERAL_PATHSPECS=1")}
	_, _ = literal.run(ctx, strings.Join(fresh, "\x00"), maxListing, "add", "--ignore-errors", "--pathspec-from-file=-", "--pathspec-file-nul")
	if patch, secrets, all := g.diff(ctx, "--cached", c.Base); all == nil {
		c.patch, c.LeftOut, err = patch, secrets+left, nil
	} else {
		c.LeftOut += len(fresh)
	}
	return c, err
}

func (g checkout) newFiles(ctx context.Context) (take []string, left int) {
	out, err := g.run(ctx, "", maxListing, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, 0
	}
	names := strings.Split(string(out), "\x00")
	// What a tool left behind is mostly deep down, so the files near the top come first.
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")) })
	room := int64(maxNewBytes)
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(g.dir, name))
		switch {
		case err != nil || info.IsDir(): // a checkout inside this one is listed as a folder
		case secretFile(name), info.Size() > min(room, maxNewFile), len(take) == maxNewFiles:
			left++
		default:
			take, room = append(take, name), room-info.Size()
		}
	}
	return take, left
}

func (g checkout) diff(ctx context.Context, between ...string) (patch []byte, secrets int, err error) {
	// Submodules are checkouts of their own.
	added, err := g.run(ctx, "", maxListing, slices.Concat([]string{"diff", "--name-only", "--no-renames", "--diff-filter=A", "--ignore-submodules=all", "-z"}, between)...)
	if err != nil {
		return nil, 0, err
	}
	args := slices.Concat([]string{"diff", "--binary", "--full-index", "--no-color", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"}, between, []string{"--", "."})
	for name := range strings.SplitSeq(string(added), "\x00") {
		if secretFile(name) {
			args = append(args, ":(exclude,literal)"+name)
			secrets++
		}
	}
	patch, err = g.run(ctx, "", sessions.MaxUnpushedBytes, args...)
	return patch, secrets, err
}

func (g checkout) path(ctx context.Context, name string) string {
	at := g.line(ctx, "rev-parse", "--git-path", name)
	if filepath.IsAbs(at) {
		return at
	}
	return filepath.Join(g.dir, at)
}

func (g checkout) line(ctx context.Context, args ...string) string {
	out, err := g.run(ctx, "", maxListing, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

type capped struct {
	// Not embedded: its ReadFrom would take the output past Write.
	buf   bytes.Buffer
	limit int
	over  bool
	stop  context.CancelFunc
}

func (c *capped) Write(b []byte) (int, error) {
	if c.over = c.over || c.buf.Len()+len(b) > c.limit; c.over {
		c.stop()
		return 0, errTooLarge
	}
	return c.buf.Write(b)
}

func (g checkout) run(ctx context.Context, in string, limit int, args ...string) ([]byte, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	out, stderr := capped{limit: limit, stop: stop}, bytes.Buffer{}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = g.dir, g.env, strings.NewReader(in), &out, &stderr
	// A filter git started can outlive it and hold its output open.
	cmd.WaitDelay = time.Second
	switch err := cmd.Run(); {
	case out.over:
		return nil, errTooLarge
	case err != nil:
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, clip(strings.TrimSpace(stderr.String()), 200))
	}
	return out.buf.Bytes(), nil
}
