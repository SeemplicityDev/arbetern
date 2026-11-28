package supervisor

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/justmike1/arbetern/sessions"
)

// LocalConfig places local sessions: each gets its own home, config directory and workspace under Root.
type LocalConfig struct {
	Gateway string
	Engine  []string
	Root    string
	Logf    func(string, ...any)

	launch launchFunc
	tune   tuning
}

type localRun struct {
	dir    string
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// LocalRunner runs sessions as supervisors inside this process, for development and tests.
type LocalRunner struct {
	cfg  LocalConfig
	mu   sync.Mutex
	runs map[string]*localRun
}

var _ sessions.Runner = (*LocalRunner)(nil)

// NewLocalRunner returns a runner that keeps every session under cfg.Root.
func NewLocalRunner(cfg LocalConfig) *LocalRunner {
	if cfg.Logf == nil {
		cfg.Logf = func(format string, a ...any) { log.Printf("[supervisor] "+format, a...) }
	}
	return &LocalRunner{cfg: cfg, runs: map[string]*localRun{}}
}

func localName(id string) string { return "local-" + id }

// Start runs a supervisor for the session; starting a session that already runs changes nothing.
func (r *LocalRunner) Start(_ context.Context, s *sessions.Session, token string) (string, error) {
	if !sessions.ValidID(s.ID) {
		return "", fmt.Errorf("supervisor: %q is not a session id", s.ID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.runs[s.ID]; ok {
		return localName(s.ID), nil
	}
	dir := filepath.Join(r.cfg.Root, s.ID)
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", fmt.Errorf("supervisor: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &localRun{dir: dir, cancel: cancel, done: make(chan struct{})}
	r.runs[s.ID] = run
	id, logf := s.ID, r.cfg.Logf
	cfg := Config{
		Gateway:   r.cfg.Gateway,
		Token:     token,
		Engine:    r.cfg.Engine,
		Home:      home,
		ConfigDir: filepath.Join(home, ".config", "opencode"),
		Workspace: filepath.Join(dir, "workspace"),
		Logf:      func(format string, a ...any) { logf(id+": "+format, a...) },
		launch:    r.cfg.launch,
		tune:      r.cfg.tune,
	}
	go func() {
		defer close(run.done)
		defer cancel()
		run.err = Run(ctx, cfg)
	}()
	return localName(s.ID), nil
}

// Stop ends the session's supervisor and removes its directories.
func (r *LocalRunner) Stop(ctx context.Context, s *sessions.Session) error {
	r.mu.Lock()
	run, ok := r.runs[s.ID]
	delete(r.runs, s.ID)
	r.mu.Unlock()
	if !ok {
		return nil
	}
	run.cancel()
	select {
	case <-run.done:
	case <-ctx.Done():
		go func() {
			<-run.done
			_ = removeTree(run.dir)
		}()
		return ctx.Err()
	}
	return removeTree(run.dir)
}

// Status reports whether the session's supervisor runs, and how it ended.
func (r *LocalRunner) Status(_ context.Context, s *sessions.Session) (sessions.RunnerStatus, error) {
	r.mu.Lock()
	run, ok := r.runs[s.ID]
	r.mu.Unlock()
	if !ok {
		return sessions.RunnerStatus{}, nil
	}
	select {
	case <-run.done:
	default:
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseRunning}, nil
	}
	if run.err != nil && !errors.Is(run.err, context.Canceled) {
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseFailed, Detail: clip(run.err.Error(), 300)}, nil
	}
	return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseSucceeded}, nil
}

// Close stops every session this runner started.
func (r *LocalRunner) Close() {
	r.mu.Lock()
	runs := r.runs
	r.runs = map[string]*localRun{}
	r.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
	for _, run := range runs {
		<-run.done
		_ = removeTree(run.dir)
	}
}
