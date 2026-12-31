// Package supervisor runs inside a session pod: it takes prompts from the gateway, drives opencode with them and reports what happened.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions"
)

const supervisorName = "arbetern-session"

// InSession reports whether this process was started by a session's engine or one of its scripts.
func InSession() bool { return os.Getenv(insideEnv) != "" }

// Config is what one supervisor run needs; only Gateway and Token are required.
type Config struct {
	Gateway   string
	Token     string
	Engine    []string
	ConfigDir string
	Home      string
	Workspace string
	Port      int
	GitName   string
	GitEmail  string
	// SessionEnvFile holds the NAME=value lines the session image sets for every command of a session.
	SessionEnvFile string
	// CgroupDir is the control group of the session's container; empty when the supervisor has no container to itself.
	CgroupDir string
	// ContainersDir is shared with the container engine beside the session; empty when the pod has none.
	ContainersDir string
	// Session is the session's id where the caller knows it; a pod learns it when it checks in.
	Session string
	// Logger writes the supervisor's log; nil is the package's own.
	Logger *slog.Logger

	launch launchFunc
	kill   func(pid int, signal syscall.Signal) error
	proc   string
	tune   tuning
}

type tuning struct {
	checkInLimit time.Duration
	gatewayGrace time.Duration
	retry        time.Duration
	flush        time.Duration
	quiet        time.Duration
	readyLimit   time.Duration
	exitWait     time.Duration
	drainLimit   time.Duration
	signInRetry  time.Duration
	engineLimit  time.Duration
	memoryCheck  time.Duration
	memorySettle time.Duration
	engineStop   time.Duration
	// wakeUp is how soon after a command's end the engine starts the model again, at the latest.
	wakeUp   time.Duration
	askLimit time.Duration
	// serverQuiet is how long a command that listens does next to nothing before it counts as a server, where the model did not say.
	serverQuiet time.Duration
	// leftoverLimit is how long a turn waits for the commands it left running.
	leftoverLimit time.Duration
}

func (t tuning) withDefaults() tuning {
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&t.checkInLimit, 3*time.Minute)
	def(&t.gatewayGrace, 5*time.Minute)
	def(&t.retry, time.Second)
	def(&t.flush, time.Second)
	def(&t.quiet, 30*time.Second)
	def(&t.readyLimit, time.Minute)
	def(&t.exitWait, 15*time.Second)
	def(&t.drainLimit, 10*time.Second)
	def(&t.signInRetry, time.Minute)
	def(&t.engineLimit, 45*time.Second)
	def(&t.memoryCheck, 25*time.Millisecond)
	def(&t.memorySettle, time.Second)
	def(&t.engineStop, 10*time.Second)
	def(&t.wakeUp, 10*time.Second)
	def(&t.askLimit, 2*time.Minute)
	def(&t.serverQuiet, 30*time.Second)
	def(&t.leftoverLimit, 30*time.Minute)
	return t
}

func (c Config) withDefaults() (Config, error) {
	c.Gateway = strings.TrimRight(strings.TrimSpace(c.Gateway), "/")
	if c.Gateway == "" {
		return c, errors.New("supervisor: no gateway URL")
	}
	if c.Token == "" {
		return c, errors.New("supervisor: no session token")
	}
	if len(c.Engine) == 0 {
		c.Engine = []string{"opencode"}
	}
	if c.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return c, fmt.Errorf("supervisor: no home directory: %w", err)
		}
		c.Home = home
	}
	if c.ConfigDir == "" {
		c.ConfigDir = filepath.Join(c.Home, ".config", "opencode")
	}
	if c.Workspace == "" {
		c.Workspace = filepath.Join(c.Home, "workspace")
	}
	if c.Logger == nil {
		c.Logger = logger
	}
	c.Logger = slog.New(logs.Replacing(c.Logger.Handler(), c.withoutToken))
	if c.Session != "" {
		c.Logger = c.Logger.With(logs.SessionAttr(c.Session))
	}
	if c.launch == nil {
		c.launch = launchEngine
	}
	if c.kill == nil {
		c.kill = syscall.Kill
	}
	if c.proc == "" {
		c.proc = "/proc"
	}
	c.tune = c.tune.withDefaults()
	return c, nil
}

func (c Config) withoutToken(text string) string {
	return strings.ReplaceAll(text, c.Token, "[session token]")
}

type supervisor struct {
	cfg        Config
	log        *slog.Logger
	gw         *gateway
	up         *uploader
	poll       *poller
	api        *engineAPI
	proc       process
	events     chan engineEvent
	fatal      chan error
	stopPoll   context.CancelFunc
	stopFeed   context.CancelFunc
	session    string
	maxSteps   int
	keepsWork  bool
	turn       *turn
	lastDone   string
	browser    *browser
	downloads  *downloadProxy
	subagents  *subagents
	env        []string
	scriptEnds chan scriptEnd
	memStops   chan string
}

// Run serves one session until the gateway ends it, the engine dies or ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return err
	}
	s := &supervisor{
		cfg:        cfg,
		log:        cfg.Logger,
		gw:         newGateway(cfg.Gateway, cfg.Token, cfg.tune.gatewayGrace),
		events:     make(chan engineEvent, 1024),
		fatal:      make(chan error, 2),
		scriptEnds: make(chan scriptEnd, 1),
		memStops:   make(chan string, 8),
	}
	in, err := s.checkIn(ctx)
	if err != nil {
		return err
	}
	if cfg.Session == "" {
		s.log = s.log.With(logs.SessionAttr(in.Session))
	}
	s.log.Info("session checked in")
	s.maxSteps, s.keepsWork = in.MaxSteps, in.KeepUnpushed

	// Reports must still go out after ctx is cancelled, so the helpers live on their own context.
	bg, stop := context.WithCancel(context.Background())
	defer stop()
	s.up = newUploader(s.gw, cfg.tune.retry)
	go s.up.run(bg, s.fail)

	if err := s.start(ctx, bg, in); err != nil {
		if ctx.Err() != nil {
			return s.end(sessions.ReasonTerminated, "", ctx.Err())
		}
		s.log.Error("session start failed", logs.ErrAttr(err))
		return s.end(sessions.ReasonError, clip(err.Error(), 300), err)
	}
	return s.loop(ctx)
}

func (s *supervisor) fail(err error) {
	select {
	case s.fatal <- err:
	default:
	}
}

func (s *supervisor) checkIn(ctx context.Context) (*sessions.CheckInResponse, error) {
	limit := s.cfg.tune.checkInLimit
	deadline := time.Now().Add(limit)
	backoff := s.cfg.tune.retry
	for {
		var res sessions.CheckInResponse
		in := sessions.CheckInRequest{Supervisor: supervisorName, Engine: "opencode", Containers: s.cfg.ContainersDir != ""}
		err := s.gw.post(ctx, sessions.PathCheckIn, 15*time.Second, in, &res)
		pause := s.cfg.tune.retry
		switch {
		case errors.Is(err, errGone):
			return nil, fmt.Errorf("check in: %w", err)
		case err != nil:
			s.log.Warn("check-in failed, trying again", logs.ErrAttr(err))
			pause = backoff
			backoff = min(backoff*2, 10*s.cfg.tune.retry)
		case res.Ready && res.Harness != nil:
			return &res, nil
		case res.RetryAfter > 0:
			pause = time.Duration(min(res.RetryAfter, 15)) * time.Second
		}
		if time.Now().Add(pause).After(deadline) {
			return nil, fmt.Errorf("check in: the session was not ready after %s", limit)
		}
		if !sleep(ctx, pause) {
			return nil, ctx.Err()
		}
	}
}

func (s *supervisor) start(ctx, bg context.Context, in *sessions.CheckInResponse) error {
	if s.cfg.GitName == "" && s.cfg.GitEmail == "" {
		s.cfg.GitName, s.cfg.GitEmail = in.GitName, in.GitEmail
	}
	cfg := s.cfg
	var notes, sections []string
	if in.Browser != nil {
		b, err := setUpBrowser(cfg, in.Browser)
		if err != nil {
			notes = append(notes, "the browser was left out: "+err.Error())
		} else {
			sections = append(sections, b.note)
		}
		s.browser = b
	}
	if in.Downloads != nil {
		p, err := setUpDownloads(cfg, in.Downloads)
		if err != nil {
			notes = append(notes, "downloads were left out: "+err.Error())
		} else {
			sections = append(sections, p.note)
		}
		s.downloads = p
	}
	if in.Attachments != nil {
		sections = append(sections, in.Attachments.Note)
	}
	if in.Harness.Subagents {
		a, err := setUpSubagents(s, in.Harness)
		if err != nil {
			notes = append(notes, "subagents were left out: "+err.Error())
		}
		s.subagents = a
	}
	engine := s.startContainers(ctx)
	if err := os.MkdirAll(cfg.Workspace, 0o755); err != nil {
		return fmt.Errorf("create the workspace: %w", err)
	}
	gitOnly := append(baseEnv(cfg.Home), gitEnv(cfg, cfg.Token)...)
	for _, r := range in.Repos {
		if err := cloneRepo(ctx, cfg, gitOnly, r); err != nil {
			notes = append(notes, fmt.Sprintf("%s/%s could not be cloned: %v", r.Owner, r.Name, err))
		}
	}
	containers := false
	if engine != nil {
		if err := <-engine; err != nil {
			notes = append(notes, "the container engine was left out: "+err.Error())
		} else {
			containers = true
			if in.Containers != nil {
				sections = append(sections, in.Containers.Note)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	outside := []string{toolOutputDir(cfg)}
	if in.Shell {
		outside = append(outside, scratchDirs(cfg)...)
	}
	engineNotes, err := engineFiles{
		dir: cfg.ConfigDir, gateway: cfg.Gateway, harness: in.Harness, shell: in.Shell, browser: s.browser, subagents: s.subagents,
		sections: sections, outside: outside, maxContext: in.MaxContext,
	}.write()
	if err != nil {
		return fmt.Errorf("write the engine config: %w", err)
	}
	notes = append(notes, engineNotes...)
	env, err := engineEnv(cfg, cfg.Token, in.Shell)
	if err != nil {
		return fmt.Errorf("prepare the engine's directories: %w", err)
	}
	image, envNotes := imageEnv(cfg.SessionEnvFile)
	notes = append(notes, envNotes...)
	env = append(image, env...)
	if s.browser != nil {
		env = append(env, "ARBETERN_BROWSER_PROXY="+cfg.Gateway, "ARBETERN_BROWSER_STATE="+s.browser.state)
	}
	if s.downloads != nil {
		env = append(env, s.downloads.env()...)
	}
	if containers {
		env = append(env, "DOCKER_HOST=unix://"+filepath.Join(cfg.ContainersDir, engineSocket))
	}
	s.env = env

	base, password, proc, err := cfg.launch(cfg, env)
	if err != nil {
		return err
	}
	s.proc, s.api = proc, newEngineAPI(base, password)
	s.guardMemory(bg)
	if err := s.api.waitReady(ctx, proc, cfg.tune.readyLimit); err != nil {
		return err
	}
	feed, stopFeed := context.WithCancel(bg)
	s.stopFeed = stopFeed
	go s.api.stream(feed, s.events, s.log)
	if err := s.awaitStream(ctx); err != nil {
		return err
	}
	provider, _ := engineProvider(cfg.Gateway, in.Harness)
	if s.session, err = s.api.createSession(ctx, provider, modelID(in.Harness)); err != nil {
		return fmt.Errorf("create the engine session: %w", err)
	}
	for _, n := range notes {
		s.note("", n)
	}

	wait := time.Duration(in.PollSeconds) * time.Second
	if wait <= 0 {
		wait = 25 * time.Second
	}
	s.poll = newPoller(s.gw, wait+15*time.Second, cfg.tune.retry)
	pctx, cancel := context.WithCancel(bg)
	s.stopPoll = cancel
	go s.poll.run(pctx, s.fail)
	return nil
}

func (s *supervisor) awaitStream(ctx context.Context) error {
	limit := time.NewTimer(s.cfg.tune.readyLimit)
	defer limit.Stop()
	for {
		select {
		case e := <-s.events:
			if e.Type == streamConnected {
				return nil
			}
		case <-s.proc.Done():
			return fmt.Errorf("the engine exited before its event stream opened: %v", s.proc.Err())
		case <-limit.C:
			return errors.New("the engine's event stream did not open")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *supervisor) loop(ctx context.Context) error {
	tick := time.NewTicker(s.cfg.tune.flush)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.interrupt(causeExit)
			return s.end(sessions.ReasonTerminated, "", ctx.Err())
		case <-s.proc.Done():
			return s.engineDied()
		case err := <-s.fatal:
			return s.abandon(err)
		case <-s.gw.lost:
			return s.abandon(errLost)
		case res := <-s.poll.out:
			switch {
			case res.Control == sessions.ControlExit:
				return s.exit()
			case res.Control == sessions.ControlInterrupt:
				s.interrupt(causeInterrupt)
			case res.Prompt != nil:
				s.begin(*res.Prompt)
			}
		case e := <-s.events:
			s.handle(e)
		case end := <-s.scriptEnds:
			s.scriptEnded(end)
		case n := <-s.asked():
			s.turn.learnNeed(n)
			s.answered(s.turn)
		case stop := <-s.memStops:
			s.noteStop(stop)
		case <-s.up.moved:
			s.release()
		case <-tick.C:
			s.flushText()
			s.release()
			s.watch()
			s.renewSignIn()
		}
	}
}

func (s *supervisor) exit() error {
	cut := s.running()
	if cut {
		s.interrupt(causeExit)
		s.awaitTurnEnd(s.cfg.tune.exitWait)
	}
	if cut {
		return s.end(sessions.ReasonStopped, "", nil)
	}
	return s.end(sessions.ReasonCompleted, "", nil)
}

func (s *supervisor) awaitTurnEnd(limit time.Duration) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for s.running() {
		select {
		case e := <-s.events:
			s.handle(e)
		case end := <-s.scriptEnds:
			s.scriptEnded(end)
		case stop := <-s.memStops:
			s.noteStop(stop)
		case <-s.proc.Done():
			return
		case <-timer.C:
			return
		}
	}
}

func (s *supervisor) engineDied() error {
	detail := "the engine exited"
	if err := s.proc.Err(); err != nil {
		detail += ": " + err.Error()
	}
	if s.running() {
		s.note(s.turn.key, detail)
	}
	return s.end(sessions.ReasonError, detail, errors.New(detail))
}

func (s *supervisor) abandon(err error) error {
	s.log.Error("giving up on the session", logs.ErrAttr(err))
	s.halt(2 * time.Second)
	return err
}

func (s *supervisor) halt(grace time.Duration) {
	if t := s.turn; t != nil && t.script != nil {
		t.script.stop()
	}
	if s.stopPoll != nil {
		s.stopPoll()
	}
	if s.stopFeed != nil {
		s.stopFeed()
	}
	if s.proc != nil {
		s.proc.Stop(grace)
	}
	if s.downloads != nil {
		s.downloads.close()
	}
	s.subagents.shutDown()
}

func (s *supervisor) end(reason, detail string, cause error) error {
	if s.running() {
		outcome := sessions.OutcomeInterrupted
		if reason == sessions.ReasonError {
			outcome = sessions.OutcomeFailed
		}
		s.closeTurn(outcome)
	}
	if s.stopPoll != nil {
		s.stopPoll()
	}
	tries, grace, keep, drain := 3, 5*time.Second, keepTime, s.cfg.tune.drainLimit
	if reason == sessions.ReasonTerminated {
		tries, grace, keep, drain = 1, 2*time.Second, keepTimeCut, min(drain, 5*time.Second)
	}
	s.halt(grace)
	s.keepUnpushed(keep)
	ctx, cancel := context.WithTimeout(context.Background(), drain)
	if !s.up.drain(ctx) {
		s.log.Warn("the last events were not uploaded")
	}
	cancel()

	ctx, cancel = context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := s.gw.ended(ctx, reason, detail, tries, 8*time.Second); err != nil {
		s.log.Error("the end of the session was not recorded", logs.ErrAttr(err))
		if cause == nil {
			cause = fmt.Errorf("report the end of the session: %w", err)
		}
	}
	return cause
}
