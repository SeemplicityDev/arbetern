package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	stopGrace = 10 * time.Second
	// A server that waits for requests uses less than one part in so many of a processor.
	idleShare = 10
	// The kernel counts processor time in hundredths of a second.
	cpuTick   = 10 * time.Millisecond
	tcpListen = "0A"

	maxCommandAsked = 300
	leftoverAsk     = `Your answer is given, and these commands of yours are still running:
%s

You are started again when one of them ends. Does anything you were asked for still depend on that? What serves, watches or follows until it is stopped, such as a development server, containers or a log, never ends by itself: do not wait for it.
Answer with one word: WAIT if you still have to act on what one of them brings or report it, DONE if your answer is complete without it.`
)

// leftover is a command that outlived its step: the engine has the model end its answer meanwhile, and starts it again once the command ends.
type leftover struct {
	pid       int // zero when the engine did not say
	command   string
	lookedAt  time.Time
	busyAt    time.Time
	cpu       time.Duration
	goneAt    time.Time
	stoppedAt time.Time
}

type leftoverResult struct {
	Status  string `json:"status"`
	ShellID string `json:"shellID"`
	PID     int    `json:"pid"`
}

type need int

const (
	needNotAsked need = iota
	needNotSaid
	needed
	notNeeded
)

// needIn goes by the first word, since a model may add why, and else by the only one of the two that it says.
func needIn(answer string) need {
	words := strings.FieldsFunc(strings.ToUpper(answer), func(r rune) bool { return !unicode.IsLetter(r) })
	switch wait, done := slices.Index(words, "WAIT"), slices.Index(words, "DONE"); {
	case wait == 0, wait > 0 && done < 0:
		return needed
	case done == 0, done > 0 && wait < 0:
		return notNeeded
	}
	return needNotSaid
}

type pause struct {
	since  time.Time
	asked  <-chan need
	cancel context.CancelFunc
	need   need
}

func (x *exchange) noteLeftover(d eventData) {
	var r leftoverResult
	if json.Unmarshal(d.Metadata, &r) == nil && r.Status == "running" && r.ShellID != "" {
		x.leftovers[r.ShellID] = &leftover{pid: r.PID, command: x.commands[d.ID]}
	}
}

func (x *exchange) noteWakeUp(d eventData) {
	var in struct {
		Payload struct {
			Metadata leftoverResult `json:"metadata"`
		} `json:"payload"`
	}
	if json.Unmarshal(d.Item, &in) != nil || in.Payload.Metadata.ShellID == "" {
		return
	}
	delete(x.leftovers, in.Payload.Metadata.ShellID)
	x.woken[d.InboxID] = time.Now()
}

func (x *exchange) lookAtLeftovers(now time.Time) {
	for _, l := range x.leftovers {
		l.look(now, x.s.cfg)
	}
}

func (x *exchange) waits(now time.Time) bool {
	x.lookAtLeftovers(now)
	tune := x.s.cfg.tune
	for _, at := range x.woken {
		if now.Sub(at) < tune.wakeUp {
			return true
		}
	}
	for _, l := range x.leftovers {
		if !l.over(now, tune, x.pause.need) {
			return true
		}
	}
	return false
}

func (x *exchange) paused() bool { return !x.pause.since.IsZero() }

func (x *exchange) complete(last string) bool {
	now, limit := time.Now(), x.s.cfg.tune.leftoverLimit
	switch {
	case !x.waits(now):
		return !x.paused() || !x.atWork()
	case !x.paused():
		x.pause.since = now
		x.keep(last)
		x.askNeed()
	case now.Sub(x.pause.since) >= limit:
		waited := fmt.Sprintf("%.0f minutes", limit.Minutes())
		if n := x.stopLeftovers("because the request had waited for it for " + waited); n > 0 {
			x.note(fmt.Sprintf("commands stopped after this had waited %s for them: %d", waited, n))
		}
	}
	return false
}

// atWork asks the engine itself whether the model was started again, for when the events that would say so were lost.
func (x *exchange) atWork() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	active, err := x.s.api.active(ctx, x.session)
	if active {
		x.resume()
	}
	return err != nil || active
}

func (x *exchange) resume() {
	if x.pause.cancel != nil {
		x.pause.cancel()
	}
	x.pause = pause{}
}

func (x *exchange) askNeed() {
	var running []string
	for _, id := range slices.Sorted(maps.Keys(x.leftovers)) {
		if l := x.leftovers[id]; l.goneAt.IsZero() && l.stoppedAt.IsZero() {
			running = append(running, "- "+orDefault(text.OneLine(l.command, maxCommandAsked), "a command"))
		}
	}
	if len(running) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), x.s.cfg.tune.askLimit)
	asked := make(chan need, 1)
	x.pause.asked, x.pause.cancel = asked, cancel
	session, question := x.session, fmt.Sprintf(leftoverAsk, strings.Join(running, "\n"))
	go func() {
		defer cancel()
		answer, err := x.s.api.ask(ctx, session, question)
		if err != nil && ctx.Err() == nil {
			x.s.log.Warn("the model could not be asked whether it needs a command it left running", logs.TurnAttr(x.key), logs.ErrAttr(err))
		}
		asked <- needIn(answer)
	}()
}

func (x *exchange) learnNeed(n need) {
	x.pause.asked, x.pause.need = nil, n
	if n != notNeeded {
		x.note("a command is still running, so this goes on once it has ended")
	}
}

func (l *leftover) over(now time.Time, tune tuning, n need) bool {
	switch {
	case !l.goneAt.IsZero():
		return now.Sub(l.goneAt) >= tune.wakeUp
	case !l.stoppedAt.IsZero():
		return now.Sub(l.stoppedAt) >= stopGrace+tune.wakeUp
	case n == needNotSaid:
		// Nothing ends a server that waits for requests, so nothing is gained by waiting for it.
		return !l.busyAt.IsZero() && now.Sub(l.busyAt) >= tune.serverQuiet
	}
	return n == notNeeded
}

func (l *leftover) look(now time.Time, cfg Config) {
	if !ownGroup(l.pid) {
		return
	}
	use, known := useOf(cfg.proc, l.pid)
	switch {
	case !known:
		if cfg.kill(l.pid, 0) == syscall.ESRCH && l.goneAt.IsZero() {
			l.goneAt = now
		}
		return
	case use.processes == 0:
		if l.goneAt.IsZero() {
			l.goneAt = now
		}
		return
	}
	if !use.listens || l.lookedAt.IsZero() || use.cpu-l.cpu >= now.Sub(l.lookedAt)/idleShare {
		l.busyAt = now
	}
	l.cpu, l.lookedAt = use.cpu, now
}

// ownGroup reports whether a process group is one command's: signalled as a group, 0 is the supervisor's own and 1 is every process there is.
func ownGroup(group int) bool { return group > 1 }

func (l *leftover) stop(cfg Config, why string) {
	l.stoppedAt = time.Now()
	if !ownGroup(l.pid) {
		return
	}
	// Told first: the engine reads the output as soon as the command has ended.
	if out, err := errorOutput(cfg.proc, l.pid); err == nil {
		tellCommand(out, why)
	}
	if cfg.kill(-l.pid, syscall.SIGTERM) == nil {
		time.AfterFunc(stopGrace, func() { _ = cfg.kill(-l.pid, syscall.SIGKILL) })
	}
}

func (x *exchange) stopLeftovers(why string) (stopped int) {
	for _, l := range x.leftovers {
		if l.stoppedAt.IsZero() {
			l.stop(x.s.cfg, why)
			stopped++
		}
	}
	return stopped
}

type commandUse struct {
	processes int
	cpu       time.Duration
	listens   bool
}

// useOf reads what a command and all it started use; known is false where there is no /proc to read it from.
func useOf(proc string, pid int) (use commandUse, known bool) {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return commandUse{}, false
	}
	var listening map[string]bool
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		dir := filepath.Join(proc, e.Name())
		stat, err := readStat(dir)
		if err != nil || (stat.group != pid && stat.session != pid) || stat.state == "Z" {
			continue
		}
		use.processes++
		use.cpu += stat.cpu
		if listening == nil {
			listening = listeningSockets(proc)
		}
		use.listens = use.listens || holdsAny(dir, listening)
	}
	return use, true
}

func listeningSockets(proc string) map[string]bool {
	out := map[string]bool{}
	for _, name := range []string{"tcp", "tcp6"} {
		raw, err := os.ReadFile(filepath.Join(proc, "net", name))
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(raw), "\n") {
			if f := strings.Fields(line); len(f) > 9 && f[3] == tcpListen {
				out[fmt.Sprintf("socket:[%s]", f[9])] = true
			}
		}
	}
	return out
}

func holdsAny(dir string, sockets map[string]bool) bool {
	if len(sockets) == 0 {
		return false
	}
	files, err := os.ReadDir(filepath.Join(dir, "fd"))
	if err != nil {
		return false
	}
	for _, f := range files {
		if to, err := os.Readlink(filepath.Join(dir, "fd", f.Name())); err == nil && sockets[to] {
			return true
		}
	}
	return false
}
