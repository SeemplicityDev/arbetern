package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
)

const (
	engineBinary     = "dockerd"
	engineSocket     = "docker.sock"
	enginePID        = "docker.pid"
	engineState      = "docker"
	downloadsHandoff = "arbetern-downloads.json"
	// defaultAddressPool is a range set aside for benchmarks, which no cluster or cloud network routes.
	defaultAddressPool = "198.18.0.0/15"
	cgroupRoot         = "/sys/fs/cgroup"
	networkBits        = 24
	// The engine waits for the session's word on downloads for longer than a session may take to check in.
	downloadsWait = 5 * time.Minute
)

// Containers is what the container engine beside a session starts with. It runs as root in a container of its own,
// in the session's pod, and shares the pod's network and the directories the session works in.
type Containers struct {
	// RunDir is shared with the session: the engine's socket lives there, and the session's word on downloads.
	RunDir string
	// Group is the gid that may use the socket, which is the session's.
	Group int
	// AddressPool is the IPv4 range the engine cuts its networks from, apart from the cluster's own ranges.
	AddressPool string
	// Log is how the engine writes its own log; a zero value leaves the engine's defaults.
	Log logs.Options
	// Logger writes what happens before the engine starts; nil is the package's own.
	Logger *slog.Logger

	wait   time.Duration
	become func(path string, argv, env []string) error
}

// RunContainers starts the engine and becomes it, so the engine is the container's first process; it returns only when that fails.
func RunContainers(ctx context.Context, c Containers) error {
	if c.Logger == nil {
		c.Logger = containersLogger
	}
	if c.wait <= 0 {
		c.wait = downloadsWait
	}
	if c.become == nil {
		c.become = syscall.Exec
	}
	pool, err := netip.ParsePrefix(orDefault(c.AddressPool, defaultAddressPool))
	switch {
	case c.RunDir == "":
		return errors.New("containers: no directory to share with the session")
	case err != nil || !pool.Addr().Is4() || pool.Bits() > networkBits:
		return fmt.Errorf("containers: the address pool %q must be an IPv4 range of /%d or wider", c.AddressPool, networkBits)
	}
	bin, err := exec.LookPath(engineBinary)
	if err != nil {
		return fmt.Errorf("containers: this image has no %s", engineBinary)
	}
	// A restarted container finds the files of the engine that ran before it, whose process id is now its own.
	for _, left := range []string{engineSocket, enginePID, engineState} {
		if err := os.RemoveAll(filepath.Join(c.RunDir, left)); err != nil {
			return fmt.Errorf("containers: %w", err)
		}
	}
	if err := nestCgroups(cgroupRoot); err != nil {
		c.Logger.Warn("containers will run without their own resource limits", logs.ErrAttr(err))
	}
	env := []string{"PATH=" + orDefault(os.Getenv("PATH"), "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"), "HOME=" + c.RunDir}
	switch dl, err := awaitDownloads(ctx, c.RunDir, c.wait); {
	case err == nil:
		env = append(env, "HTTPS_PROXY="+dl.Proxy, "NO_PROXY="+dl.NoProxy, "SSL_CERT_FILE="+dl.Bundle)
	case errors.Is(err, errNoDownloads):
		c.Logger.Info("this session has no downloads, so images cannot be pulled")
	default:
		c.Logger.Warn("images cannot be pulled", logs.ErrAttr(err))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	argv := []string{
		engineBinary,
		"--host", "unix://" + filepath.Join(c.RunDir, engineSocket),
		"--pidfile", filepath.Join(c.RunDir, enginePID),
		"--exec-root", filepath.Join(c.RunDir, engineState),
		"--group", strconv.Itoa(c.Group),
		"--default-address-pool", fmt.Sprintf("base=%s,size=%d", pool.Masked(), networkBits),
	}
	if c.Log.Format != "" {
		argv = append(argv, "--log-format", c.Log.Format)
	}
	if c.Log.Level != "" {
		argv = append(argv, "--log-level", c.Log.Level)
	}
	return fmt.Errorf("containers: start %s: %w", engineBinary, c.become(bin, argv, env))
}

// nestCgroups lets the engine give its containers control groups of their own: under cgroup v2 a group hands its
// controllers to its children only once no process is left in the group itself.
func nestCgroups(root string) error {
	controllers, err := os.ReadFile(filepath.Join(root, "cgroup.controllers"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	leaf := filepath.Join(root, "init")
	if err := os.MkdirAll(leaf, 0o755); err != nil {
		return err
	}
	procs, err := os.ReadFile(filepath.Join(root, "cgroup.procs"))
	if err != nil {
		return err
	}
	for _, pid := range strings.Fields(string(procs)) {
		// A process that has ended since the list was read cannot be moved, and need not be.
		_ = os.WriteFile(filepath.Join(leaf, "cgroup.procs"), []byte(pid), 0o644)
	}
	var enable []string
	for _, name := range strings.Fields(string(controllers)) {
		enable = append(enable, "+"+name)
	}
	if len(enable) == 0 {
		return nil
	}
	return os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte(strings.Join(enable, " ")), 0o644)
}

// announceDownloads tells the engine how its pulls reach the gateway; the engine starts once it has heard.
func announceDownloads(runDir string, p *downloadProxy) error {
	raw, err := json.Marshal(p.file())
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(runDir, downloadsHandoff), raw)
}

func awaitDownloads(ctx context.Context, runDir string, limit time.Duration) (downloadsFile, error) {
	path := filepath.Join(runDir, downloadsHandoff)
	for deadline := time.Now().Add(limit); ; {
		raw, err := os.ReadFile(path)
		if err == nil {
			var f downloadsFile
			if err := json.Unmarshal(raw, &f); err != nil {
				return downloadsFile{}, fmt.Errorf("what the session said about downloads cannot be read: %w", err)
			}
			return f, f.check()
		}
		if time.Now().After(deadline) || !sleep(ctx, 200*time.Millisecond) {
			return downloadsFile{}, fmt.Errorf("the session said nothing about downloads within %s", limit)
		}
	}
}

// awaitEngine waits until the engine answers on its socket.
func awaitEngine(ctx context.Context, runDir string, limit time.Duration) error {
	socket := filepath.Join(runDir, engineSocket)
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	defer client.CloseIdleConnections()
	var last error
	for deadline := time.Now().Add(limit); ; {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://engine/_ping", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("it answered HTTP %d", resp.StatusCode)
		}
		last = err
		if time.Now().After(deadline) || !sleep(ctx, 250*time.Millisecond) {
			return fmt.Errorf("it did not answer within %s: %w", limit, last)
		}
	}
}

// startContainers tells the engine beside the session about downloads and reports, once, whether it came up; nil when the pod has none.
func (s *supervisor) startContainers(ctx context.Context) <-chan error {
	dir := s.cfg.ContainersDir
	if dir == "" {
		return nil
	}
	up := make(chan error, 1)
	go func() {
		if err := announceDownloads(dir, s.downloads); err != nil {
			up <- err
			return
		}
		up <- awaitEngine(ctx, dir, s.cfg.tune.engineLimit)
	}()
	return up
}
