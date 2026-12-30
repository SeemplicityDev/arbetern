package workflows

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Bounds of a task's timeout; a workflow's session lives 90 minutes, so a task ends well before it.
const (
	DefaultRunTimeout = 30 * time.Minute
	minTaskTimeout    = time.Minute
	maxTaskTimeout    = 80 * time.Minute
	maxRunScript      = 64 << 10
)

func validateRunTask(t Task) error {
	switch {
	case len(t.ResultSchema) > 0:
		return fmt.Errorf("task %q: a run script ends with its exit status, so it takes no result_schema", t.Name)
	case t.Subagents != 0:
		return fmt.Errorf("task %q: a run script has no model to start subagents, so it takes none", t.Name)
	case len(t.Run) > maxRunScript:
		return fmt.Errorf("task %q: the run script is longer than %d bytes", t.Name, maxRunScript)
	}
	return nil
}

// taskTimeout reads a task's timeout; empty is 0, no bound of its own.
func taskTimeout(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d < minTaskTimeout || d > maxTaskTimeout {
		return 0, fmt.Errorf("timeout %q must be a duration from %s to %s, such as 45m", raw, minTaskTimeout, maxTaskTimeout)
	}
	return d, nil
}

func runTimeout(raw string) time.Duration {
	if d, _ := taskTimeout(raw); d > 0 {
		return d
	}
	return DefaultRunTimeout
}

// checkScriptSize refuses run tasks outside a code session, the only one with a shell and a workspace.
func checkScriptSize(size string, tasks []Task) error {
	if size != SizeCode && slices.ContainsFunc(tasks, func(t Task) bool { return strings.TrimSpace(t.Run) != "" }) {
		return fmt.Errorf("a task with a run script needs size %q: only a code session can run it", SizeCode)
	}
	return nil
}

func scriptStep(t Task, values map[string]string) Step {
	return Step{Name: t.Name, Script: t.Run, Inputs: values, Timeout: runTimeout(t.Timeout), ReadOnly: t.ReadOnly, ContinueOnError: t.ContinueOnError}
}
