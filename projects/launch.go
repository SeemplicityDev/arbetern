package projects

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/sessions"
)

// DefaultRunAs is the service principal a project runs as when its descriptor names none.
const DefaultRunAs = "projects"

const (
	sessionLabel     = "projects"
	sessionIdle      = 10 * time.Minute
	promptWorkOrder  = "work-order"
	promptReminder   = "report-reminder-"
	workOrderPrompt  = "You have a work order from arbetern. Call the `get_task` tool to fetch it, do what it says, and finish by calling `report_outcome` exactly once."
	reminderPrompt   = "Your work order has no reported outcome yet. If you changed code, commit it and push your branch now. Then call `report_outcome` exactly once: `fixed` with the branch you pushed, or the status that says why nothing was changed."
	wrapUpPrompt     = "This session has reached its token limit, so only a few steps are left: start nothing new. Commit what you changed and push your branch now. Then call `report_outcome` exactly once: `fixed` only when the branch holds the whole change, otherwise the status that fits best with a summary of what is done and what is left."
	markReminders    = "report_reminders"
	maxReminders     = 2
	interruptedRetry = 10 * time.Minute
)

// LaunchInput is what a project asks its sessions to run with.
type LaunchInput struct {
	Service    string
	Skills     []string
	Connectors []string
	// Integration is the one the project's signal is read from.
	Integration string
	Model       string
	Prompt      string
}

// LaunchPlan is who a project session runs as and what it is given.
type LaunchPlan struct {
	Principal access.Principal
	Ceiling   access.Grant
	Harness   sessions.Harness
}

// Launcher resolves the service principal of a project and compiles the harness of its sessions.
type Launcher interface {
	Prepare(ctx context.Context, in LaunchInput) (LaunchPlan, error)
}

type started struct {
	SessionID string
	Branch    string
}

func taskBranch(p *Project, t *Task) string {
	return BranchPrefix + store.Slugify(p.Name, "project") + "-" + t.ID
}

func (p *Project) runAs() string {
	if p.RunAs == "" {
		return DefaultRunAs
	}
	return p.RunAs
}

func (p *Project) launchInput() LaunchInput {
	return LaunchInput{
		Service: p.runAs(), Skills: p.Skills, Connectors: p.Connectors, Integration: kindOf(p.Signal.Type).integration,
		Model: p.Session.Model, Prompt: workOrderPrompt,
	}
}

// sessionKey is stable for one dispatch, so a repeated dispatch finds its session instead of opening a second one.
func sessionKey(projectID string, t *Task, round int) string {
	return fmt.Sprintf("project:%s/%s/%d/%d", projectID, t.ID, round, t.Attempt)
}

func (r *Registry) prepare(ctx context.Context, p *Project) (LaunchPlan, error) {
	if r.deps.Launcher == nil || r.deps.Sessions == nil {
		return LaunchPlan{}, errors.New("sessions are not configured in this deployment, so projects cannot run")
	}
	plan, err := r.deps.Launcher.Prepare(ctx, p.launchInput())
	if err != nil {
		return LaunchPlan{}, err
	}
	if plan.Principal.Kind != access.Service || plan.Principal.IsZero() {
		return LaunchPlan{}, fmt.Errorf("run_as %q is not a service principal; a project never runs as a person", p.runAs())
	}
	return plan, nil
}

// CheckRunAs reports why the sessions of p could not run as its service principal.
func (r *Registry) CheckRunAs(ctx context.Context, p *Project) error {
	if r.deps.Launcher == nil {
		return nil
	}
	if _, err := r.prepare(ctx, p); err != nil {
		return invalidf("run_as: %v", err)
	}
	return nil
}

func (r *Registry) launch(ctx context.Context, p *Project, t *Task, round int) (*started, error) {
	branch := taskBranch(p, t)
	if round > 0 {
		branch = t.Branch
	}
	plan, err := r.prepare(ctx, p)
	if err != nil {
		return nil, err
	}
	// A project deleted on another replica must not get a session from a tick that still holds its descriptor.
	if _, err := r.fetchProject(ctx, p.ID); err != nil {
		return nil, fmt.Errorf("reading the project before dispatch: %w", err)
	}
	title := p.Name + " · task " + t.ID
	if round > 0 {
		title += " · round " + strconv.Itoa(round)
	}
	first := sessions.Prompt{Key: promptWorkOrder, Text: workOrderPrompt, Original: workOrderPrompt, Speaker: plan.Principal}
	s, _, err := r.deps.Sessions.Open(ctx, sessions.Spec{
		Kind:    sessions.KindProject,
		Key:     sessionKey(p.ID, t, round),
		Source:  origin.Project,
		Opener:  plan.Principal,
		Ceiling: plan.Ceiling,
		Title:   title,
		Ref: map[string]string{
			sessions.RefProject: p.ID, sessions.RefProjectName: p.Name, sessions.RefTask: t.ID, sessions.RefRound: strconv.Itoa(round), sessions.RefLabel: sessionLabel,
		},
		Harness:     &plan.Harness,
		First:       &first,
		IdleTimeout: sessionIdle,
		MaxLifetime: time.Duration(p.Limits.effective().SessionTimeoutMinutes) * time.Minute,
		MaxSteps:    p.Session.maxTurns(),
	})
	if err != nil {
		return nil, fmt.Errorf("opening the session: %w", err)
	}
	return &started{SessionID: s.ID, Branch: branch}, nil
}

func (r *Registry) closeSession(ctx context.Context, id string) {
	if id == "" || r.deps.Sessions == nil {
		return
	}
	if err := r.deps.Sessions.Close(ctx, id, sessions.ReasonStopped); err != nil && !errors.Is(err, sessions.ErrNotFound) {
		logger.Warn("a session could not be closed", logs.SessionAttr(id), logs.ErrAttr(err))
	}
}

func (r *Registry) closeDispatch(ctx context.Context, projectID string, t *Task, round int) {
	if r.deps.Sessions == nil {
		return
	}
	s, err := r.deps.Sessions.Find(ctx, sessionKey(projectID, t, round))
	if err != nil {
		taskLogger(projectID, t.ID).Warn("the session of a lost dispatch could not be looked for", logs.ErrAttr(err))
		return
	}
	if s != nil {
		r.closeSession(ctx, s.ID)
	}
}

func (r *Registry) sessionOpen(ctx context.Context, id string) (s *sessions.Session, open, known bool) {
	if r.deps.Sessions == nil {
		return nil, false, false
	}
	s, err := r.deps.Sessions.Get(ctx, id)
	switch {
	case errors.Is(err, sessions.ErrNotFound):
		return nil, false, true
	case err != nil:
		logger.Warn("a session could not be read", logs.SessionAttr(id), logs.ErrAttr(err))
		return nil, false, false
	}
	return s, s.State.Open(), true
}

func (r *Registry) closeSessions(ctx context.Context, projectID string, led *Ledger) {
	stop := func(t *Task, round int, sessionID string, dispatching bool) {
		switch {
		case sessionID != "":
			r.closeSession(ctx, sessionID)
		case dispatching:
			r.closeDispatch(ctx, projectID, t, round)
		}
	}
	for i := range led.Tasks {
		t := &led.Tasks[i]
		if t.Bound || isActive(t.Status) {
			stop(t, 0, t.SessionID, t.Status == StatusDispatching)
		}
		for _, n := range t.roundNumbers() {
			if rd := t.roundRecord(n); rd.Bound || isActive(rd.Status) {
				stop(t, n, rd.SessionID, rd.Status == StatusDispatching)
			}
		}
	}
}
