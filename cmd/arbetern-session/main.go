// Command arbetern-session is the entrypoint of a session pod.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/justmike1/arbetern/sessions/supervisor"
)

func env(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	gateway := env("ARBETERN_GATEWAY_URL", "")
	if gateway == "" {
		log.Fatal("session: ARBETERN_GATEWAY_URL is not set")
	}
	tokenFile := env("ARBETERN_TOKEN_FILE", "/var/run/arbetern/token")
	raw, err := os.ReadFile(tokenFile)
	if err != nil {
		log.Fatalf("session: no session token at %s", tokenFile)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		log.Fatal("session: the session token is empty")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	err = supervisor.Run(ctx, supervisor.Config{
		Gateway:   gateway,
		Token:     token,
		Engine:    []string{env("ARBETERN_OPENCODE_BIN", "opencode")},
		ConfigDir: env("ARBETERN_OPENCODE_CONFIG_DIR", "/etc/opencode"),
		Home:      os.Getenv("HOME"),
		Workspace: env("ARBETERN_WORKSPACE", "/workspace"),
		GitName:   os.Getenv("ARBETERN_GIT_NAME"),
		GitEmail:  os.Getenv("ARBETERN_GIT_EMAIL"),
		Logf:      func(format string, a ...any) { log.Printf("session: "+format, a...) },
	})
	if err != nil {
		log.Printf("session: %v", err)
		os.Exit(1)
	}
}
