// Command arbetern-migrate moves a deployment's stored state from the agent model to per-person access, once, with the server stopped.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/internal/store"
)

const usageText = `arbetern-migrate moves the stored state of a deployment from named agents to
per-person access. Run it once, with the server stopped: first without -apply
to read what would change, then with -apply. Every step can be repeated; a
second -apply changes nothing.

Usage:
  S3_BACKEND_ARN=<state bucket> arbetern-migrate -from <file> [-apply] [-drop-chats]

Environment:
  S3_BACKEND_ARN        the state bucket, as the server reads it (an ARN, an s3:// URI,
                        bucket/prefix, or "memory" for an empty in-process state)
  S3_VECTORS_INDEX_ARN  set when the server runs with a vector index: merged memory
                        then keeps the larger limits of indexed documents; the index
                        itself is not touched, the server repairs it on its next pass

Flags:
`

const stepsText = `
Steps, in order:
  1. Access policy   built from the input file and installed when none is stored;
                     a stored policy is never changed
  2. Skills          a stored skill aimed at agents gets the audience those agents had
  3. MCP connectors  each connector becomes the integration "mcp:<id>" of the policy
                     installed in step 1; with a policy already stored, the missing
                     rules are printed for an access admin to add
  4. Memory          what a person asked each agent is merged into one document,
                     newest turns kept within the store's limits; the per-agent
                     documents are then deleted
  5. Leftovers       thread sessions of the old chat loop under sessions/, project
                     session bindings under project-sessions/ and, with -drop-chats,
                     web chat transcripts under chat/ are deleted
  6. Projects        tasks and follow-up rounds a session of the old runner was still
                     working are requeued without counting the attempt

The input file (-from) is JSON and describes what the old deployment had; see
example.json beside this command. Unknown fields are rejected.
  agents                    every agent of the old deployment
    id                        its name: the label of its workflows and dashboards, and the
                              service principal its scheduled work now runs as
    allowed_teams             Slack user group ids that could use it; empty means every
                              workspace member
    allowed_emails            addresses or domains that could open its web chat; reported,
                              not carried over
    shared_memory             whether its users saw each other's turns; reported, memory is
                              per person now
  restricted_integrations   integration id -> the agents that had it; their people may read
                            and write it
  open_integrations         integrations every agent had; everyone who could use any agent
                            may read and write them
  unattended_integrations   integrations only the agents' own scheduled runs keep; no person
                            is granted them
  project_admins            {"teams": [...], "emails": [...]}: who holds the project_admin role
  connector_admins          the same shape, for connector_admin
  state_viewers             the same shape, for state_viewer
  confirm                   tool names a person confirms in Slack before they run
`

func usage() {
	out := flag.CommandLine.Output()
	_, _ = fmt.Fprint(out, usageText)
	flag.PrintDefaults()
	_, _ = fmt.Fprint(out, stepsText)
}

func readInput(path string) (input, error) {
	var in input
	raw, err := os.ReadFile(path)
	if err != nil {
		return in, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return in, fmt.Errorf("%s: unexpected data after the document", path)
	}
	if err := in.check(); err != nil {
		return in, fmt.Errorf("%s: %w", path, err)
	}
	return in, nil
}

func openState(ctx context.Context, target string) (*store.Backend, error) {
	if target == config.MemoryBackend {
		return store.NewMemory(), nil
	}
	return store.Open(ctx, target)
}

func start(ctx context.Context, from string, opt options) error {
	if from == "" {
		return errors.New("-from is required: the file describing the old deployment (see -help)")
	}
	target := strings.TrimSpace(os.Getenv("S3_BACKEND_ARN"))
	if target == "" {
		return errors.New("S3_BACKEND_ARN is not set")
	}
	in, err := readInput(from)
	if err != nil {
		return err
	}
	b, err := openState(ctx, target)
	if err != nil {
		return err
	}
	fmt.Printf("State: %s\n", b)
	return run(ctx, b, in, opt, os.Stdout)
}

func main() {
	from := flag.String("from", "", "JSON `file` describing the old deployment")
	apply := flag.Bool("apply", false, "perform the migration; without it nothing is written")
	dropChats := flag.Bool("drop-chats", false, "also delete the web chat transcripts under chat/")
	flag.Usage = usage
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	opt := options{apply: *apply, dropChats: *dropChats, indexed: strings.TrimSpace(os.Getenv("S3_VECTORS_INDEX_ARN")) != ""}
	if err := start(ctx, *from, opt); err != nil {
		fmt.Fprintln(os.Stderr, "arbetern-migrate:", err)
		os.Exit(1)
	}
}
