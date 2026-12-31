package supervisor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const (
	keepTime = 40 * time.Second
	// A pod that is being taken away has half a minute for all it still has to do.
	keepTimeCut = 8 * time.Second
)

func (s *supervisor) keepUnpushed(limit time.Duration) {
	if !s.keepsWork {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	env := append(baseEnv(s.cfg.Home), gitEnv(s.cfg, s.cfg.Token)...)
	unkept := func(what string, err error) {
		s.log.Warn("changes that were not pushed could not be kept", logs.PathAttr(what), logs.ErrAttr(err))
		s.note("", fmt.Sprintf("changes in %s that were not pushed could not be kept: %v", what, err))
	}
	type same struct {
		sessions.Unpushed
		patch [sha256.Size]byte
	}
	// Worktrees of one repository share its branches.
	kept := map[same]bool{}
	for _, dir := range checkouts(s.cfg.Workspace) {
		changes, err := unpushedIn(ctx, dir, env)
		if err != nil {
			unkept(filepath.Base(dir), err)
		}
		for _, c := range changes {
			it := same{c.Unpushed, sha256.Sum256(c.patch)}
			if kept[it] {
				continue
			}
			if err := s.gw.keepUnpushed(ctx, c, s.cfg.tune.retry); err != nil {
				unkept(c.Repo, err)
				continue
			}
			kept[it] = true
			s.note("", c.kept())
		}
	}
}

func (c change) kept() string {
	said := "changes to " + c.Repo
	if c.Branch != "" {
		said += " on " + c.Branch
	}
	said += " that were not pushed are kept with this session"
	if c.LeftOut > 0 {
		said += fmt.Sprintf(", without some new files that are large, too many or named like a secret: %d", c.LeftOut)
	}
	return said
}

func (g *gateway) keepUnpushed(ctx context.Context, c change, pause time.Duration) error {
	for {
		final, err := g.putUnpushed(ctx, c)
		if err == nil || final || !sleep(ctx, pause) {
			return err
		}
	}
}

func (g *gateway) putUnpushed(ctx context.Context, c change) (final bool, err error) {
	q := url.Values{"base": {c.Base}, "branch": {c.Branch}, "files": {strconv.Itoa(c.Files)}, "left_out": {strconv.Itoa(c.LeftOut)}, "base64": {strconv.FormatBool(c.Base64)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, g.base+sessions.PathUnpushed+"/"+c.Repo+"?"+q.Encode(), bytes.NewReader(c.patch))
	if err != nil {
		return true, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "text/x-patch")
	resp, err := g.http.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 {
		return true, nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	final = resp.StatusCode/100 == 4 && resp.StatusCode != http.StatusTooManyRequests
	return final, errors.New(orDefault(refusalIn(raw), resp.Status))
}
