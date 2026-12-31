package projects

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/sessions"
)

const (
	toolGetTask        = "get_task"
	toolReportOutcome  = "report_outcome"
	toolRecordLearning = "record_learning"

	exitGone     = "gone"
	exitMaxSteps = "max_steps"
	turnTail     = 64
)

var errNoWorkOrder = errors.New("the session has no work order")

// SessionHooks adapts project sessions to the session controller; register it for sessions.KindProject.
func (r *Registry) SessionHooks() sessions.Hooks {
	return sessions.Hooks{
		Tools:  func(*sessions.Session) []sessions.Tool { return workOrderTools },
		Call:   r.sessionCall,
		Git:    r.sessionGit,
		Repos:  r.sessionRepos,
		Idle:   r.sessionIdle,
		Ended:  r.sessionOver,
		WrapUp: wrapUpPrompt,
	}
}

func (s *workOrder) owner() (id string, status Status, ok bool) {
	if s.roundN == 0 {
		return s.task.SessionID, s.task.Status, true
	}
	rd := s.round()
	if rd == nil {
		return "", "", false
	}
	return rd.SessionID, rd.Status, true
}

func (r *Registry) workOrderOf(ctx context.Context, s *sessions.Session, adopt bool) (*workOrder, error) {
	projectID, taskID := s.Ref[sessions.RefProject], s.Ref[sessions.RefTask]
	round, err := strconv.Atoi(s.Ref[sessions.RefRound])
	if s.Kind != sessions.KindProject || err != nil || round < 0 || !store.IDRe.MatchString(projectID) || !store.IDRe.MatchString(taskID) {
		return nil, fmt.Errorf("%w: it names no project task", errNoWorkOrder)
	}
	p, err := r.project(ctx, projectID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, fmt.Errorf("%w: project %s no longer exists", errNoWorkOrder, projectID)
	case err != nil:
		return nil, fmt.Errorf("reading project %s: %w", projectID, err)
	}
	led, err := r.readLedger(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("reading the ledger of %s: %w", projectID, err)
	}
	t := led.task(taskID)
	if t == nil {
		return nil, fmt.Errorf("%w: task %s is no longer in the ledger of %s", errNoWorkOrder, taskID, projectID)
	}
	wo := &workOrder{id: s.ID, project: p, ledger: led, task: t, roundN: round, withholds: s.Withholds()}
	owner, status, ok := wo.owner()
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: round %d of task %s is no longer in the ledger", errNoWorkOrder, round, taskID)
	case owner == s.ID:
		return wo, nil
	case owner != "" || status != StatusDispatching || !adopt:
		return nil, fmt.Errorf("%w: task %s belongs to another session", errNoWorkOrder, taskID)
	}
	// The tick names the session once it has opened it. A session that calls first completes the dispatch itself,
	// so a tick lost between the two strands nothing.
	branch := taskBranch(p, t)
	if round > 0 {
		branch = t.Branch
	}
	st, now := &started{SessionID: s.ID, Branch: branch}, time.Now().UTC()
	transition := func(l *Ledger) bool { return l.markRunning(taskID, st, now) }
	if round > 0 {
		transition = func(l *Ledger) bool { return l.roundRunning(taskID, round, st, now) }
	}
	if _, err := r.apply(ctx, wo, transition); err != nil {
		return nil, fmt.Errorf("recording the session of task %s: %w", taskID, err)
	}
	if owner, _, _ := wo.owner(); owner != s.ID {
		return nil, fmt.Errorf("%w: task %s belongs to another session", errNoWorkOrder, taskID)
	}
	return wo, nil
}

func (r *Registry) sessionCall(ctx context.Context, s *sessions.Session, name string, args json.RawMessage) (text string, failed, handled bool) {
	var call func(context.Context, *workOrder, json.RawMessage) (string, bool, error)
	switch name {
	case toolGetTask:
		call = r.getTask
	case toolReportOutcome:
		call = r.reportOutcome
	case toolRecordLearning:
		call = r.recordLearning
	default:
		return "", false, false
	}
	wo, err := r.workOrderOf(ctx, s, true)
	switch {
	case errors.Is(err, errNoWorkOrder):
		logger.Warn("a work-order tool was refused", logs.SessionAttr(s.ID), logs.ToolAttr(name), logs.ErrAttr(err))
		return "This session no longer owns a work order, so its work-order tools are closed. You can stop now.", true, true
	case err != nil:
		logger.Error("the work order could not be read for a tool call", logs.SessionAttr(s.ID), logs.ToolAttr(name), logs.ErrAttr(err))
		return "The work order could not be read; call " + name + " again in a minute.", true, true
	}
	out, failed, err := call(ctx, wo, args)
	if err != nil {
		taskLogger(wo.project.ID, wo.task.ID).Error("a work-order tool failed", logs.ToolAttr(name), logs.ErrAttr(err))
		return name + " failed inside arbetern; call it again in a minute.", true, true
	}
	return out, failed, true
}

func (r *Registry) sessionGit(ctx context.Context, s *sessions.Session) sessions.GitScope {
	wo, err := r.workOrderOf(ctx, s, true)
	if err != nil {
		logger.Warn("no git access: the work order could not be read", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		return sessions.GitScope{Disabled: true}
	}
	if !wo.live() {
		return sessions.GitScope{Disabled: true}
	}
	return sessions.GitScope{
		Owner: wo.project.Repo.Owner,
		Read: func(owner, name string) bool {
			_, err := r.gitTarget(ctx, wo, owner, name)
			return err == nil
		},
		Push: func(owner, name, branch string, _ bool) error {
			target, err := r.gitTarget(ctx, wo, owner, name)
			switch {
			case err != nil:
				return err
			case branch == target.BaseBranch:
				return fmt.Errorf("sessions may not push to the base branch %s", branch)
			}
			if err := wo.pushAllowed(target.Name, branch); err != nil {
				return err
			}
			return r.pushRepo(ctx, wo, target)
		},
		UnrecordedPush: true,
	}
}

func (r *Registry) sessionRepos(ctx context.Context, s *sessions.Session) []sessions.Repo {
	wo, err := r.workOrderOf(ctx, s, true)
	if err != nil {
		logger.Warn("no checkout: the work order could not be read", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		return nil
	}
	if wo.roundN == 0 {
		// A first session's branch does not exist yet, so it starts on the base branch and creates it.
		repo := wo.project.repoFor(&wo.task.Change)
		if repo.Name == "" {
			return nil
		}
		return []sessions.Repo{{Owner: repo.Owner, Name: repo.Name, Base: repo.BaseBranch}}
	}
	var out []sessions.Repo
	for _, c := range wo.task.openPulls() {
		if repo := wo.project.repoFor(c); repo.Name != "" {
			out = append(out, sessions.Repo{Owner: repo.Owner, Name: repo.Name, Base: repo.BaseBranch, Branch: c.Branch})
		}
	}
	return out
}

func (r *Registry) lastOutcome(ctx context.Context, s *sessions.Session) string {
	// Only the tail is read: a long session stores thousands of event batches.
	events, err := r.deps.Sessions.Events(ctx, s.ID, max(s.Events-turnTail, 0))
	if err != nil {
		logger.Warn("the last events of a session could not be read", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		return ""
	}
	outcome := ""
	for _, e := range events {
		if e.Type == sessions.EventTurnEnded {
			outcome = e.Outcome
		}
	}
	return outcome
}

func (r *Registry) sessionIdle(ctx context.Context, s *sessions.Session) (*sessions.Prompt, bool) {
	wo, err := r.workOrderOf(ctx, s, false)
	switch {
	case errors.Is(err, errNoWorkOrder):
		return nil, true
	case err != nil:
		logger.Warn("the work order could not be checked after a turn", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		return nil, false
	}
	if _, running := sessionFinished(wo.task, wo.roundN); !running {
		return nil, true
	}
	sent, _ := strconv.Atoi(s.Marks[markReminders])
	// A reminder is a new turn with its own step budget, so a turn that ran out of steps gets none; neither does one a
	// person stopped, nor a session out of tokens.
	if last := r.lastOutcome(ctx, s); sent >= maxReminders || r.deps.Sessions.Spent(s) || last == sessions.OutcomeMaxSteps || last == sessions.OutcomeInterrupted {
		return nil, true
	}
	sent++
	if err := r.deps.Sessions.Mark(ctx, s.ID, markReminders, strconv.Itoa(sent)); err != nil {
		logger.Warn("a reminder could not be counted", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		return nil, true
	}
	taskLogger(wo.project.ID, wo.task.ID).Info("the session stopped without a report, so it is reminded", roundAttr(wo.roundN), reminderAttr(sent), logs.LimitAttr(maxReminders))
	return &sessions.Prompt{Key: promptReminder + strconv.Itoa(sent), Text: reminderPrompt, Original: reminderPrompt, Speaker: s.Opener}, false
}

type sessionEnd struct {
	reason      string
	detail      string
	turns       int
	interrupted bool
	unstarted   bool
}

func (r *Registry) endOf(ctx context.Context, s *sessions.Session) sessionEnd {
	end := sessionEnd{reason: cmp.Or(s.Reason, "unknown"), detail: s.Detail, turns: s.Turns, interrupted: s.Interrupted(), unstarted: s.CheckedInAt.IsZero()}
	if end.interrupted {
		return end
	}
	switch r.lastOutcome(ctx, s) {
	case sessions.OutcomeMaxSteps:
		end.reason = exitMaxSteps
	case sessions.OutcomeMaxTokens:
		end.reason = sessions.ReasonMaxTokens
	case sessions.OutcomeNoRoom:
		end.reason = sessions.ReasonNoRoom
	case sessions.OutcomeInterrupted:
		end.reason = sessions.ReasonStopped
	}
	return end
}

func (r *Registry) sessionOver(ctx context.Context, s *sessions.Session) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	wo, err := r.workOrderOf(ctx, s, false)
	if err != nil {
		if !errors.Is(err, errNoWorkOrder) {
			logger.Warn("a session ended and its work order could not be read, so the next tick records it", logs.SessionAttr(s.ID), logs.ErrAttr(err))
		}
		return
	}
	if _, err := r.recordEnd(ctx, wo, r.endOf(ctx, s)); err != nil {
		logger.Warn("the end of a session was not recorded, so the next tick retries", logs.SessionAttr(s.ID), logs.ErrAttr(err))
	}
}

func (r *Registry) recordEnd(ctx context.Context, wo *workOrder, end sessionEnd) (bool, error) {
	now := time.Now().UTC()
	taskID, n := wo.task.ID, wo.roundN
	var transition func(*Ledger) bool
	switch {
	case end.interrupted && n > 0:
		transition = func(l *Ledger) bool { return l.roundInterrupted(taskID, n, end.reason, end.detail, now) }
	case end.interrupted:
		transition = func(l *Ledger) bool { return l.taskInterrupted(taskID, end.reason, end.detail, end.unstarted, now) }
	case n > 0:
		transition = func(l *Ledger) bool { return l.roundEnded(taskID, n, end.reason, end.turns, now) }
	default:
		transition = func(l *Ledger) bool { return l.sessionEnded(taskID, end.reason, end.turns, now) }
	}
	changed, err := r.apply(ctx, wo, transition)
	if err != nil {
		return false, err
	}
	taskLogger(wo.project.ID, taskID).Info("session ended", roundAttr(n), logs.SessionAttr(wo.id), logs.ReasonAttr(end.reason), turnsAttr(end.turns), logs.StateAttr(string(wo.task.Status)))
	if changed {
		r.refreshStats(wo.project.ID, wo.ledger)
	}
	return changed, nil
}
