package supervisor

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/sessions"
)

const (
	maxScriptShown  = 256 << 10
	maxScriptFlush  = 32 << 10
	maxScriptTail   = 8 << 10
	scriptStopGrace = 5 * time.Second
	defaultShell    = "/bin/bash"
)

var (
	inputNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	envNameRe   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	unsafeKeyRe = regexp.MustCompile(`[^A-Za-z0-9_-]`)
)

type script struct {
	cmd     *exec.Cmd
	timeout time.Duration
	out     *scriptOutput
	once    sync.Once
}

type scriptEnd struct {
	run      *script
	err      error
	timedOut bool
}

type scriptOutput struct {
	mu     sync.Mutex
	unsent []byte
	shown  int
	hidden int
	tail   []byte
}

func (o *scriptOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := min(len(p), max(maxScriptShown-o.shown, 0))
	o.unsent = append(o.unsent, p[:n]...)
	o.shown += n
	o.hidden += len(p) - n
	o.tail = append(o.tail, p...)
	if extra := len(o.tail) - maxScriptTail; extra > 0 {
		o.tail = o.tail[extra:]
	}
	return len(p), nil
}

func (o *scriptOutput) take() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := min(len(o.unsent), maxScriptFlush)
	for n < len(o.unsent) && n > 0 && !utf8.RuneStart(o.unsent[n]) {
		n--
	}
	chunk := string(o.unsent[:n])
	o.unsent = o.unsent[n:]
	return chunk
}

func (o *scriptOutput) ending() (tail string, hidden int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.ToValidUTF8(string(o.tail), ""), o.hidden
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// The interpreter is invoked directly, so the script file needs no exec bit.
func command(path, body string) []string {
	line, _, _ := strings.Cut(body, "\n")
	if rest, ok := strings.CutPrefix(line, "#!"); ok {
		if interp, arg, _ := strings.Cut(strings.TrimSpace(rest), " "); interp != "" {
			if arg = strings.TrimSpace(arg); arg != "" {
				return []string{interp, arg, path}
			}
			return []string{interp, path}
		}
	}
	return []string{defaultShell, "--noprofile", "--norc", "-eo", "pipefail", path}
}

func (s *supervisor) scriptEnv(sc *sessions.Script) []string {
	env := append(slices.Clone(s.env), "ARBETERN_GATEWAY_URL="+s.cfg.Gateway)
	if p := strings.Join(strings.Fields(sc.Previous), " "); p != "" {
		env = append(env, "ARBETERN_PREVIOUS_FAILURE="+p)
	}
	for _, name := range slices.Sorted(maps.Keys(sc.Inputs)) {
		if inputNameRe.MatchString(name) {
			env = append(env, "INPUT_"+strings.ToUpper(name)+"="+sc.Inputs[name])
		}
	}
	return env
}

func (s *supervisor) startScript(t *turn, sc *sessions.Script) {
	run, err := s.launchScript(t.key, sc)
	if err != nil {
		s.note(t.key, "the script did not start: "+err.Error())
		s.closeTurn(sessions.OutcomeFailed)
		return
	}
	t.script = run
}

func (s *supervisor) launchScript(key string, sc *sessions.Script) (*script, error) {
	dir := filepath.Join(s.cfg.Home, ".arbetern", "scripts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, unsafeKeyRe.ReplaceAllString(key, "_"))
	if err := os.WriteFile(path, []byte(sc.Body), 0o600); err != nil {
		return nil, err
	}
	argv := command(path, sc.Body)
	cmd := exec.Command(argv[0], argv[1:]...)
	out := &scriptOutput{}
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = s.cfg.Workspace, s.scriptEnv(sc), out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = scriptStopGrace
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	run := &script{cmd: cmd, timeout: time.Duration(sc.TimeoutSeconds) * time.Second, out: out}
	go func() {
		var timedOut atomic.Bool
		if run.timeout > 0 {
			timer := time.AfterFunc(run.timeout, func() { timedOut.Store(true); run.stop() })
			defer timer.Stop()
		}
		err := cmd.Wait()
		s.scriptEnds <- scriptEnd{run: run, err: err, timedOut: timedOut.Load()}
	}()
	return run, nil
}

func (r *script) stop() {
	r.once.Do(func() {
		pid := r.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		time.AfterFunc(scriptStopGrace, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	})
}

func (s *supervisor) scriptEnded(end scriptEnd) {
	t := s.turn
	if !s.running() || t.script != end.run {
		return
	}
	for s.flushText() {
	}
	tail, _ := end.run.out.ending()
	var exit *exec.ExitError
	outcome := sessions.OutcomeSucceeded
	switch {
	case t.cause != "":
		outcome = t.interruptedOutcome()
	case end.timedOut:
		s.note(t.key, fmt.Sprintf("the script ran past its timeout of %s and was stopped", end.run.timeout))
		outcome = sessions.OutcomeFailed
	case errors.As(end.err, &exit):
		s.note(t.key, strings.TrimSuffix(fmt.Sprintf("the script exited with status %d: %s", exit.ExitCode(), lastLine(tail)), ": "))
		outcome = sessions.OutcomeFailed
	case end.err != nil:
		s.note(t.key, "the script failed: "+end.err.Error())
		outcome = sessions.OutcomeFailed
	}
	s.closeTurn(outcome)
}

func (t *turn) scriptText() string {
	tail, hidden := t.script.out.ending()
	if hidden > 0 {
		return fmt.Sprintf("%s\n(%d bytes of output were not shown)", tail, hidden)
	}
	return tail
}

func imageEnv(path string) (env, notes []string) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			notes = append(notes, "the session image's environment was not read: "+err.Error())
		}
		return nil, notes
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		name, _, ok := strings.Cut(line, "=")
		switch {
		case strings.TrimSpace(line) == "":
		case !ok || !envNameRe.MatchString(name):
			notes = append(notes, fmt.Sprintf("the session image's environment has a line that is not NAME=value: %q", clip(line, 80)))
		default:
			env = append(env, line)
		}
	}
	return env, notes
}
