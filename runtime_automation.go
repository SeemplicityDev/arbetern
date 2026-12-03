package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/dashboards"
	"github.com/justmike1/arbetern/entry"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/internal/journal"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
	"github.com/justmike1/arbetern/workflows"
)

const (
	unattendedIdle     = 10 * time.Minute
	unattendedLifetime = 90 * time.Minute
)

type unattended struct {
	Kind sessions.Kind
	// Key, when set, is held by one session at a time, and a resumed run finds the sessions of its earlier attempts by it.
	Key     string
	Source  origin.Source
	Service string
	Title   string
	Ref     map[string]string
	Skills  []string
	Model   string
	Prompts []string
}

func (rt *runtime) checkService(name string) error {
	if _, ok := rt.access.Service(name); !ok {
		return fmt.Errorf("no service principal %q in the access policy: add it under services, or set run_as to one that exists", name)
	}
	return nil
}

type answer struct {
	Text     string
	Err      error
	Duration time.Duration
}

// One answer per prompt it ran, none after the first that fails.
func (rt *runtime) runUnattended(ctx context.Context, job unattended) ([]answer, error) {
	if len(job.Prompts) == 0 {
		return nil, errors.New("nothing to run")
	}
	principal, ok := rt.access.Service(job.Service)
	if !ok {
		return nil, rt.checkService(job.Service)
	}
	grant := rt.access.Grant(ctx, principal)
	h, _ := rt.compiler.Static(harness.Request{
		Dest: job.Source, Grant: grant, Text: job.Prompts[0], Now: time.Now(),
		Instructions: rt.catalog.Instructions(job.Source), Tools: rt.catalog.Tools(), Skills: rt.catalog.Skills(),
		Pin: &harness.Pin{Skills: job.Skills, Model: job.Model},
	})
	sh := entry.SessionHarness(h)
	if job.Key != "" {
		if err := rt.settleEarlier(ctx, job.Key); err != nil {
			return nil, err
		}
	}
	started := time.Now()
	key := func(i int) string { return "task-" + strconv.Itoa(i+1) }
	first := sessions.Prompt{Key: key(0), Text: job.Prompts[0], Original: job.Prompts[0], Speaker: principal}
	s, created, err := rt.ctrl.Open(ctx, sessions.Spec{
		Kind: job.Kind, Key: job.Key, Source: job.Source, Opener: principal, Ceiling: grant, Title: job.Title, Ref: job.Ref,
		Harness: &sh, First: &first, IdleTimeout: unattendedIdle, MaxLifetime: unattendedLifetime,
	})
	if err != nil {
		if errors.Is(err, sessions.ErrCapacity) {
			return nil, fmt.Errorf("%w: %w", sessions.ErrInterrupted, err)
		}
		return nil, err
	}
	if !created {
		return nil, fmt.Errorf("%w: session %s of another run still holds %s", sessions.ErrInterrupted, s.ID, job.Key)
	}
	defer func() {
		_ = rt.ctrl.Close(context.WithoutCancel(ctx), s.ID, sessions.ReasonCompleted)
	}()
	var answers []answer
	for i, prompt := range job.Prompts {
		if i > 0 {
			started = time.Now()
			if _, err := rt.ctrl.Deliver(ctx, s.ID, sessions.Prompt{Key: key(i), Text: prompt, Original: prompt, Speaker: principal}); err != nil {
				return answers, rt.runError(ctx, s.ID, err)
			}
		}
		ev, err := rt.ctrl.Wait(ctx, s.ID, key(i))
		if err != nil {
			return answers, rt.runError(ctx, s.ID, err)
		}
		if ev.Outcome != sessions.OutcomeSucceeded {
			reason := rt.lastNote(ctx, s.ID, key(i))
			if reason == "" {
				reason = strings.TrimSpace(ev.Text)
			}
			failed := fmt.Errorf("task %d ended as %s: %s", i+1, ev.Outcome, text.Truncate(reason, 500))
			return append(answers, answer{Err: failed, Duration: time.Since(started)}), nil
		}
		result := ev.Text
		if ev.Withheld {
			result = sessions.WithheldResult
		}
		answers = append(answers, answer{Text: result, Duration: time.Since(started)})
	}
	return answers, nil
}

func (rt *runtime) lastNote(ctx context.Context, id, turn string) string {
	events, err := rt.ctrl.Events(context.WithoutCancel(ctx), id, 0)
	if err != nil {
		return ""
	}
	for i := len(events) - 1; i >= 0; i-- {
		if e := events[i]; e.Type == sessions.EventNote && e.Turn == turn {
			return strings.TrimSpace(e.Text)
		}
	}
	return ""
}

// A run cut short after it had already written is reported, not repeated; an earlier session still open is closed before
// a new one starts, so it cannot write afterwards.
func (rt *runtime) settleEarlier(ctx context.Context, key string) error {
	since, resumed := journal.Resumed(ctx)
	changed := func(s *sessions.Session) error {
		return fmt.Errorf("%w: an earlier attempt of this run had already made changes (session %s), so it is not repeated", sessions.ErrInterrupted, s.ID)
	}
	open, err := rt.ctrl.Find(ctx, key)
	if err != nil {
		return err
	}
	if open != nil {
		if resumed && !open.CreatedAt.Before(since) && len(open.Used.Write) > 0 {
			return changed(open)
		}
		if err := rt.ctrl.Close(ctx, open.ID, sessions.ReasonStopped); err != nil {
			return err
		}
	}
	if !resumed {
		return nil
	}
	earlier, err := rt.ctrl.Held(ctx, key, since)
	if err != nil {
		return err
	}
	for _, s := range earlier {
		if len(s.Used.Write) > 0 {
			return changed(s)
		}
	}
	return nil
}

// runError marks a run that died with its pod as interrupted, so it is not counted as a failure of the work.
func (rt *runtime) runError(ctx context.Context, id string, err error) error {
	s, gerr := rt.ctrl.Get(context.WithoutCancel(ctx), id)
	if gerr == nil && s.Interrupted() {
		return fmt.Errorf("%w: %s %s", sessions.ErrInterrupted, s.Reason, s.Detail)
	}
	return err
}

type workflowRuns struct{ rt *runtime }

func (e workflowRuns) Run(ctx context.Context, w *workflows.Workflow, prompts []string) ([]workflows.Outcome, error) {
	name := w.ShortName
	if name == "" {
		name = w.Name
	}
	answers, err := e.rt.runUnattended(ctx, unattended{
		Kind: sessions.KindWorkflow, Key: "workflow:" + w.Label + "/" + w.ID, Source: origin.Workflow, Service: w.ServiceName(), Title: name,
		Model: w.Model, Skills: w.Skills, Prompts: prompts,
		Ref: map[string]string{"workflow": w.ID, "workflow_name": name, "label": w.Label},
	})
	out := make([]workflows.Outcome, len(answers))
	for i, a := range answers {
		out[i] = workflows.Outcome{Result: a.Text, Err: a.Err, Duration: a.Duration}
	}
	if errors.Is(err, sessions.ErrInterrupted) {
		err = fmt.Errorf("%w: %w", workflows.ErrInterrupted, err)
	}
	return out, err
}

type dashboardRuns struct{ rt *runtime }

var _ dashboards.PromptRenderer = dashboardRuns{}

func (e dashboardRuns) RenderPrompt(ctx context.Context, d *dashboards.Dashboard, prompt string) (string, error) {
	answers, err := e.rt.runUnattended(ctx, unattended{
		Kind: sessions.KindDashboard, Source: origin.Dashboard, Service: d.ServiceName(), Title: d.Name, Skills: d.Skills, Prompts: []string{prompt},
		Ref: map[string]string{"workflow": d.ID, "workflow_name": d.Name, "label": d.Label},
	})
	if err != nil {
		return "", err
	}
	return answers[0].Text, answers[0].Err
}
