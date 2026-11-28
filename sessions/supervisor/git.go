package supervisor

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/sessions"
)

const (
	upstreamHost   = "https://github.com/"
	defaultGitName = "arbetern"
	defaultGitMail = "arbetern@users.noreply.github.com"
)

var repoPartRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)

// gitEnv makes git reach the upstream host only through the gateway, which holds the real credential.
func gitEnv(cfg Config, token string) []string {
	gw := strings.TrimRight(cfg.Gateway, "/")
	settings := [][2]string{
		{"http." + gw + "/.extraHeader", "Authorization: Bearer " + token},
		{"url." + gw + sessions.PathGit + "/.insteadOf", upstreamHost},
		{"credential.helper", ""},
		{"user.name", orDefault(cfg.GitName, defaultGitName)},
		{"user.email", orDefault(cfg.GitEmail, defaultGitMail)},
	}
	env := []string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_COUNT=" + strconv.Itoa(len(settings))}
	for i, kv := range settings {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return env
}

func cloneRepo(ctx context.Context, cfg Config, env []string, r sessions.Repo) error {
	if !repoPartRe.MatchString(r.Owner) || !repoPartRe.MatchString(r.Name) || strings.HasPrefix(r.Name, ".") {
		return fmt.Errorf("%q is not a repository name", clip(r.Owner+"/"+r.Name, 120))
	}
	ref := orDefault(r.Branch, r.Base)
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("%q is not a branch name", clip(ref, 120))
	}
	dest := filepath.Join(cfg.Workspace, r.Name)
	if _, err := os.Stat(filepath.Join(dest, ".git")); err == nil {
		return nil
	}
	args := []string{"clone", "--quiet", "--no-tags", "--filter=blob:none"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, upstreamHost+r.Owner+"/"+r.Name+".git", dest)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = env
	cmd.Dir = cfg.Workspace
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, clip(strings.TrimSpace(stderr.String()), 300))
	}
	return nil
}
