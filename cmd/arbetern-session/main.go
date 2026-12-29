// Command arbetern-session is the entrypoint of a session pod; "arbetern-session tool" calls one of the session's tools,
// and "arbetern-session containers" is the container engine that runs beside a session.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/sessions/supervisor"
)

const (
	toolUsage = "usage: arbetern-session tool <name> [<arguments as a JSON object> | -]"
	// containersDirEnv names the directory a session and its container engine share; a pod without an engine leaves it unset.
	containersDirEnv = "ARBETERN_CONTAINERS_DIR"
)

var logger = logs.For("session")

func env(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func token() (string, error) {
	if t := env("ARBETERN_SESSION_TOKEN", ""); t != "" {
		return t, nil
	}
	file := env("ARBETERN_TOKEN_FILE", "/var/run/arbetern/token")
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("no session token at %s", file)
	}
	t := strings.TrimSpace(string(raw))
	if t == "" {
		return "", fmt.Errorf("the session token at %s is empty", file)
	}
	return t, nil
}

func tool(args []string) int {
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(os.Stderr, toolUsage)
		return 2
	}
	raw := []byte("{}")
	switch {
	case len(args) == 2 && args[1] == "-":
		in, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, "arbetern-session tool: reading the arguments:", err)
			return 2
		}
		raw = in
	case len(args) == 2:
		raw = []byte(args[1])
	}
	gateway := env("ARBETERN_GATEWAY_URL", "")
	t, err := token()
	if gateway == "" || err != nil {
		fmt.Fprintln(os.Stderr, "arbetern-session tool: this runs inside a session, which sets ARBETERN_GATEWAY_URL and the session token")
		return 2
	}
	text, failed, err := supervisor.CallTool(context.Background(), gateway, t, args[0], json.RawMessage(raw))
	if err != nil {
		fmt.Fprintln(os.Stderr, "arbetern-session tool:", err)
		return 2
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if _, err := io.WriteString(os.Stdout, text); err != nil {
		fmt.Fprintln(os.Stderr, "arbetern-session tool:", err)
		return 2
	}
	if failed {
		return 1
	}
	return 0
}

func containers(settings logs.Options) int {
	group, err := strconv.Atoi(env("ARBETERN_CONTAINERS_GROUP", strconv.Itoa(os.Getgid())))
	if err != nil || group < 0 {
		logger.Error("ARBETERN_CONTAINERS_GROUP must be a group id")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	err = supervisor.RunContainers(ctx, supervisor.Containers{
		RunDir:      env(containersDirEnv, "/run"),
		Group:       group,
		AddressPool: os.Getenv("ARBETERN_CONTAINERS_ADDRESS_POOL"),
		Log:         settings,
	})
	logger.Error("the container engine did not start", logs.ErrAttr(err))
	return 1
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "tool" {
		os.Exit(tool(os.Args[2:]))
	}
	settings, err := logs.Setup(os.Stderr, logs.FromEnv())
	if err != nil {
		logs.Fatal(logger, "the log settings cannot be used", logs.ErrAttr(err))
	}
	if len(os.Args) > 1 && os.Args[1] == "containers" {
		os.Exit(containers(settings))
	}
	gateway := env("ARBETERN_GATEWAY_URL", "")
	if gateway == "" {
		logs.Fatal(logger, "ARBETERN_GATEWAY_URL is not set")
	}
	token, err := token()
	if err != nil {
		logs.Fatal(logger, "no session token", logs.ErrAttr(err))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	err = supervisor.Run(ctx, supervisor.Config{
		Gateway:        gateway,
		Token:          token,
		Engine:         []string{env("ARBETERN_OPENCODE_BIN", "opencode")},
		ConfigDir:      env("ARBETERN_OPENCODE_CONFIG_DIR", "/etc/opencode"),
		Home:           os.Getenv("HOME"),
		Workspace:      env("ARBETERN_WORKSPACE", "/workspace"),
		GitName:        os.Getenv("ARBETERN_GIT_NAME"),
		GitEmail:       os.Getenv("ARBETERN_GIT_EMAIL"),
		SessionEnvFile: env("ARBETERN_SESSION_ENV_FILE", "/opt/arbetern/session.env"),
		ContainersDir:  env(containersDirEnv, ""),
		CgroupDir:      "/sys/fs/cgroup",
	})
	if err != nil {
		logs.Fatal(logger, "the session ended with an error", logs.ErrAttr(err))
	}
}
