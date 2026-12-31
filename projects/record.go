package projects

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	gap             = "\n\n"
	maxListedTasks  = 25
	maxListedErrors = 300
)

type reportSize struct{ summary, testing, question int }

var (
	firstReportSize = reportSize{summary: 4000, testing: 800, question: 600}
	roundReportSize = reportSize{summary: 1500, testing: 500, question: 600}
)

// Named is a project by its id, its name and its page in the console, which is empty where the console's address is not known.
type Named struct {
	ID, Name, Page string
}

func (r *Registry) named(p *Project) Named {
	return Named{ID: p.ID, Name: oneLine(p.Name, 80), Page: r.mark(p, "").Page()}
}

// NotifiedIn lists the projects whose notices go to a Slack channel, by name.
func (r *Registry) NotifiedIn(channel string) []Named {
	var out []Named
	if channel == "" {
		return nil
	}
	r.docs.Range(func(_ string, p *Project) {
		if p.Notify.SlackChannel == channel {
			out = append(out, r.named(p))
		}
	})
	slices.SortFunc(out, func(a, b Named) int { return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID)) })
	return out
}

func (t *Task) lastSession() string {
	all := taskSessions(t)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1].SessionID
}

func sessionName(round int) string {
	if round == 0 {
		return "first session"
	}
	return fmt.Sprintf("round %d", round)
}

func statusText[T ~string](s T) string { return strings.ReplaceAll(string(s), "_", " ") }

func ticketText(t *Task) string {
	return strings.TrimSpace(t.Ticket + " " + t.TicketURL)
}

func reportText(o *Outcome, size reportSize) string {
	parts := []string{text.Truncate(strings.TrimSpace(stripControl(o.Summary)), size.summary)}
	if v := oneLine(o.Testing, size.testing); v != "" {
		parts = append(parts, "How it was tested: "+v)
	}
	if q := oneLine(o.Question, size.question); q != "" {
		parts = append(parts, "Decision it asked for: "+q)
	}
	return strings.Join(parts, "\n")
}

func fitReports(reports []string, limit int) string {
	size, left, note := 0, 0, ""
	for _, one := range reports {
		size += len(gap) + len(one)
	}
	// The first report says why the fix is what it is and the newest where it stands, so both stay.
	for size+len(note) > limit && left < len(reports)-2 {
		left++
		size -= len(gap) + len(reports[left])
		note = gap + "(" + plural(left, "round") + " left out)"
	}
	var b strings.Builder
	for i, one := range reports {
		switch {
		case i == 0:
			b.WriteString(gap + one + note)
		case i > left:
			b.WriteString(gap + one)
		}
	}
	return b.String()
}

func taskRecord(p *Project, t *Task, limit int) string {
	facts := []string{
		fmt.Sprintf("What the project %q recorded of task %s:", oneLine(p.Name, 80), t.ID),
		"- Works on: " + groupLabel(t.Group),
		"- Status: " + statusText(t.Status),
	}
	if t.Ticket != "" {
		facts = append(facts, "- Ticket: "+ticketText(t))
	}
	for _, c := range t.pulls() {
		line := fmt.Sprintf("- Pull request: %s (%s): %s", c.PR.URL, c.PR.State, oneLine(c.PR.Title, 200))
		if c.Review != nil && c.Review.Waiting != "" {
			line += "\n  It waits for: " + oneLine(c.Review.Waiting, maxQuestionChars)
		}
		facts = append(facts, line)
	}
	if t.Error != "" {
		facts = append(facts, "- Error: "+oneLine(t.Error, maxListedErrors))
	}
	about := strings.Join(facts, "\n")
	var reports []string
	for _, s := range taskSessions(t) {
		head := fmt.Sprintf("The %s, %s", sessionName(s.Round), s.SessionID)
		o, size := t.Outcome, firstReportSize
		if s.Round > 0 {
			rd := t.roundRecord(s.Round)
			o, size = rd.Outcome, roundReportSize
			if rd.triggered() {
				head += ", for " + joinNames(rd.Trigger, " and ")
			}
		}
		if o == nil {
			reports = append(reports, head+", has reported nothing ("+statusText(s.Status)+").")
			continue
		}
		reports = append(reports, fmt.Sprintf("%s, reported %s, %s:\n%s", head, statusText(o.Status), o.ReportedAt, reportText(o, size)))
	}
	return text.Truncate(about+fitReports(reports, limit-len(about)), limit)
}

// TaskRecord is what a project recorded of the task a session works on, in at most limit bytes. The console shows it to everyone who may use it.
func (r *Registry) TaskRecord(ctx context.Context, s *sessions.Session, limit int) (string, bool) {
	if s.Kind != sessions.KindProject {
		return "", false
	}
	id, taskID := s.Ref[sessions.RefProject], s.Ref[sessions.RefTask]
	p, err := r.project(ctx, id)
	if err != nil {
		return "", false
	}
	st, err := r.states.Get(ctx, id)
	if err != nil {
		taskLogger(id, taskID).Warn("the record of a task could not be read for another session", logs.ErrAttr(err))
		return "", false
	}
	t := st.ledger.task(taskID)
	if t == nil {
		return "", false
	}
	return taskRecord(p, t, limit), true
}

func listTask(t *Task) string {
	line := fmt.Sprintf("- Task %s (%s): %s", t.ID, statusText(t.Status), groupLabel(t.Group))
	if t.Ticket != "" {
		line += "; ticket " + ticketText(t)
	}
	for _, c := range t.pulls() {
		line += "; " + c.PR.URL + " (" + c.PR.State + ")"
	}
	lines := []string{line}
	for _, s := range taskSessions(t) {
		lines = append(lines, fmt.Sprintf("  - %s: %s, %s, started %s", sessionName(s.Round), s.SessionID, statusText(s.Status), cmp.Or(s.StartedAt, "at an unknown time")))
	}
	return strings.Join(lines, "\n")
}

// SessionList names the sessions of a project's newest tasks, as many as fit in limit bytes. The console lists them to everyone who may use it.
func (r *Registry) SessionList(ctx context.Context, id string, limit int) (string, error) {
	p, err := r.project(ctx, id)
	if err != nil {
		return "", err
	}
	st, err := r.states.Get(ctx, id)
	if err != nil {
		return "", err
	}
	n := r.named(p)
	out := strings.TrimSpace(fmt.Sprintf("Sessions of the project %q, the newest task first. %s", n.Name, n.Page))
	tasks := st.ledger.Tasks
	if len(tasks) == 0 {
		out += "\nIt has no open or recent task."
	}
	for i := range tasks {
		one := "\n" + listTask(&tasks[i])
		if i == maxListedTasks || i > 0 && len(out)+len(one) > limit {
			out += fmt.Sprintf("\n(%s more, on the project's page)", plural(len(tasks)-i, "older task"))
			break
		}
		out += one
	}
	return out, nil
}
