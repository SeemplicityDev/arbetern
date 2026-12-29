package supervisor

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
)

const (
	procRoot         = "/proc"
	maxMemoryReserve = 512 << 20
)

// memoryGuard stops the heaviest command just short of the container's memory limit, where the kernel would end every
// process in it, the supervisor and the engine included.
type memoryGuard struct {
	cgroup  string
	proc    string
	limit   int64
	reserve int64
	// keep are the process groups the session itself runs in; every command has one of its own.
	keep []int
}

type memoryUser struct {
	group   int
	used    int64
	pid     int
	largest int64
}

func newMemoryGuard(cgroup, proc string, keep ...int) (*memoryGuard, error) {
	limit, err := readNumber(filepath.Join(cgroup, "memory.max"))
	if err != nil {
		return nil, err
	}
	g := &memoryGuard{cgroup: cgroup, proc: proc, limit: limit, reserve: min(limit/10, maxMemoryReserve), keep: keep}
	_, err = g.used()
	return g, err
}

func (s *supervisor) guardMemory(ctx context.Context) {
	if s.cfg.CgroupDir == "" {
		return
	}
	g, err := newMemoryGuard(s.cfg.CgroupDir, procRoot, syscall.Getpgrp(), s.proc.Group())
	if err != nil {
		s.log.Warn("no memory guard, so a command that uses up the memory will end the session", logs.ErrAttr(err))
		return
	}
	go g.run(ctx, s.cfg.tune.memoryCheck, s.cfg.tune.memorySettle, s.memStops)
}

func (s *supervisor) noteStop(text string) {
	key := ""
	if s.running() {
		key = s.turn.key
	}
	s.note(key, text)
}

func (g *memoryGuard) run(ctx context.Context, every, settle time.Duration, stops chan<- string) {
	for sleep(ctx, every) {
		used, err := g.used()
		if err != nil || g.limit-used > g.reserve {
			continue
		}
		top := g.heaviest()
		if top.used < g.reserve {
			continue
		}
		why := fmt.Sprintf("because the session's %s of memory was nearly used up, %s of it by %s and what ran with it",
			gibibytes(g.limit), gibibytes(min(top.used, g.limit)), g.program(top.pid))
		if !g.stop(top, why) {
			continue
		}
		select {
		case stops <- "a command was stopped " + why:
		default:
		}
		// Killed processes take a moment to give their memory back; checked before that, the next command would go too.
		sleep(ctx, settle)
	}
}

// used leaves out the file caches, which the kernel takes back by itself before it runs out.
func (g *memoryGuard) used() (int64, error) {
	used, err := readNumber(filepath.Join(g.cgroup, "memory.current"))
	if err != nil {
		return 0, err
	}
	stat, err := os.ReadFile(filepath.Join(g.cgroup, "memory.stat"))
	if err != nil {
		return 0, err
	}
	for line := range strings.SplitSeq(string(stat), "\n") {
		name, value, _ := strings.Cut(line, " ")
		switch name {
		case "inactive_file", "active_file", "slab_reclaimable":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return 0, err
			}
			used -= n
		}
	}
	return used, nil
}

func (g *memoryGuard) heaviest() memoryUser {
	var top memoryUser
	entries, err := os.ReadDir(g.proc)
	if err != nil {
		return top
	}
	users := map[int]memoryUser{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		group, own, err := processMemory(filepath.Join(g.proc, e.Name()))
		// Signalled as a group, 0 is the supervisor's own and 1 is every process there is.
		if err != nil || group <= 1 || slices.Contains(g.keep, group) {
			continue
		}
		u := users[group]
		u.group = group
		u.used += own
		if own >= u.largest {
			u.pid, u.largest = pid, own
		}
		users[group] = u
		if u.used > top.used {
			top = u
		}
	}
	return top
}

func processMemory(dir string) (group int, own int64, err error) {
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return 0, 0, err
	}
	var state string
	var parent int
	// The program's name comes first, in parentheses, and may hold spaces and parentheses of its own.
	if _, err := fmt.Sscan(string(stat[bytes.LastIndexByte(stat, ')')+1:]), &state, &parent, &group); err != nil {
		return 0, 0, err
	}
	statm, err := os.ReadFile(filepath.Join(dir, "statm"))
	if err != nil {
		return 0, 0, err
	}
	var size, resident, shared int64
	if _, err := fmt.Sscan(string(statm), &size, &resident, &shared); err != nil {
		return 0, 0, err
	}
	return group, (resident - shared) * int64(os.Getpagesize()), nil
}

// program names what a process runs without its arguments, which may hold a secret.
func (g *memoryGuard) program(pid int) string {
	raw, _ := os.ReadFile(filepath.Join(g.proc, strconv.Itoa(pid), "cmdline"))
	first, _, _ := strings.Cut(string(raw), "\x00")
	name, _, _ := strings.Cut(first, " ")
	if name == "" {
		return "a process"
	}
	return path.Base(name)
}

// stop ends the whole process group: a shell that lives on can hide the loss of one process behind another's exit status.
func (g *memoryGuard) stop(u memoryUser, why string) bool {
	out, err := g.errorOutput(u)
	if err == nil {
		defer func() { _ = out.Close() }()
	}
	if syscall.Kill(-u.group, syscall.SIGKILL) != nil {
		return false
	}
	if err == nil {
		_ = out.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = fmt.Fprintf(out, "\narbetern stopped this command %s. Do not repeat it as it was: run fewer workers, or only the part you need.\n", why)
	}
	return true
}

func (g *memoryGuard) errorOutput(u memoryUser) (*os.File, error) {
	open := func(pid int) (*os.File, error) {
		// Neither waits for a pipe's reader nor makes a terminal the supervisor's own.
		return os.OpenFile(filepath.Join(g.proc, strconv.Itoa(pid), "fd", "2"), os.O_WRONLY|os.O_APPEND|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
	}
	// The group's first process is the shell the engine reads, unless the command outlived it.
	if out, err := open(u.group); err == nil {
		return out, nil
	}
	return open(u.pid)
}

func readNumber(file string) (int64, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
}

func gibibytes(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }
