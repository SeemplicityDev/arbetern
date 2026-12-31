package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
)

// Poster posts a message to a Slack channel with a line of secondary text under it.
type Poster interface {
	PostMessageFooter(channelID, threadTS, text, footer string) (string, error)
}

const maxNoticeSummary = 300

var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func slackText(s string, max int) string { return slackEscaper.Replace(oneLine(s, max)) }

func (r *Registry) notify(p *Project, about *Task, text string) { r.send(p, about, text, "") }

// A round reports what is still open again, and the channel hears of it once.
func (r *Registry) notifyNeed(p *Project, about *Task, o Outcome, text string) {
	need := o.needID(p.Notify.SlackChannel)
	if need != "" && slices.Contains(about.Asked, need) {
		taskLogger(p.ID, about.ID).Info("the channel already knows what the task waits for, so no notice is posted")
		return
	}
	r.send(p, about, text, need)
}

func (r *Registry) send(p *Project, about *Task, text, need string) {
	channel := p.Notify.SlackChannel
	if channel == "" || r.deps.Slack == nil || text == "" {
		return
	}
	footer := r.mark(p, "").Slack()
	var taskID, session string
	if about != nil {
		taskID, session = about.ID, about.lastSession()
	}
	safego.Go("projects: notify "+p.ID, func() {
		ts, err := r.deps.Slack.PostMessageFooter(channel, "", text, footer)
		if err != nil {
			logger.Warn("a notice was not posted to Slack", logs.ProjectAttr(p.ID), logs.ErrAttr(err))
			return
		}
		if session != "" && r.deps.Posted != nil {
			r.linkNotice(p.ID, taskID, session, channel, ts, need)
		}
	})
}

func (r *Registry) linkNotice(projectID, taskID, session, channel, ts, need string) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	post := r.deps.Posted(ctx, session, channel, ts)
	_, err := store.Amend(ctx, r.b, ledgerKey(projectID), ledgerAttempts, func(l *Ledger) bool { return l.posted(taskID, post, need) })
	switch {
	case errors.Is(err, store.ErrNotFound):
		return
	case err != nil:
		taskLogger(projectID, taskID).Warn("the Slack thread of a notice was not recorded on its task", logs.ErrAttr(err))
		return
	}
	r.states.Invalidate(projectID)
}

func (o *Outcome) need() string {
	switch {
	case o.Question != "":
		return oneLine(o.Question, maxQuestionChars)
	case o.Status == OutcomeCannotFix:
		return oneLine(o.Summary, maxNoticeSummary)
	}
	return ""
}

func (o *Outcome) needID(channel string) string {
	// Only the words count: what a session repeats can come back with other markup or punctuation.
	words := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, o.need())
	if words == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(channel + "\x00" + words))
	return hex.EncodeToString(sum[:8])
}

func subjectLabel(g Group) string {
	if g.kind() != SignalDatadogMetrics {
		return slackText(groupLabel(g), 200)
	}
	values := make([]string, 0, len(g.Tags))
	for _, t := range g.Tags {
		if _, v, ok := strings.Cut(t, ":"); ok {
			t = v
		}
		values = append(values, t)
	}
	return slackText(strings.Join(values, " / ")+" ("+strings.ToUpper(g.Site)+")", 200)
}

func prLink(c *Change) string {
	pr := c.PR
	if pr == nil || !strings.HasPrefix(pr.URL, "https://") {
		return "its pull request"
	}
	return fmt.Sprintf("<%s|PR %s#%d>", pr.URL, slackText(c.Repo, 100), pr.Number)
}

// headline names the task the way its session put it for the channel, else by its group.
func headline(t *Task) string {
	if t.Outcome != nil && t.Outcome.Headline != "" {
		return slackText(t.Outcome.Headline, maxHeadlineChars)
	}
	return "*" + subjectLabel(t.Group) + "*"
}

// links are the pull requests a line is about, all of the task's when it names none, and its ticket, as the channel shows them.
func links(t *Task, about ...*Change) string {
	if len(about) == 0 {
		about = t.pulls()
	}
	parts := make([]string, 0, len(about)+1)
	for _, c := range about {
		parts = append(parts, prLink(c))
	}
	if len(parts) == 0 {
		parts = append(parts, prLink(&t.Change))
	}
	if t.Ticket != "" {
		parts = append(parts, ticketLink(t))
	}
	return strings.Join(parts, " · ")
}

func ticketLink(t *Task) string {
	if strings.HasPrefix(t.TicketURL, "https://") {
		return fmt.Sprintf("<%s|%s>", t.TicketURL, slackText(t.Ticket, 40))
	}
	return slackText(t.Ticket, 40)
}

func belowThreshold(t *Task) string {
	if t.Group.Reason == reasonFill {
		return " _(below threshold)_"
	}
	return ""
}

func noteOpened(t *Task, o Outcome) string {
	if o.Question != "" {
		return fmt.Sprintf(":large_yellow_circle: %s — %s — need a call: %s%s", headline(t), links(t), slackText(o.Question, maxQuestionChars), belowThreshold(t))
	}
	return fmt.Sprintf(":large_green_circle: %s — %s%s", headline(t), links(t), belowThreshold(t))
}

func noteNoFix(t *Task, o Outcome) string {
	head := headline(t)
	if t.Ticket != "" {
		head += " — " + ticketLink(t)
	}
	if o.Status == OutcomeCannotFix {
		return fmt.Sprintf(":red_circle: %s — need your review: %s%s", head, slackText(o.Summary, maxNoticeSummary), belowThreshold(t))
	}
	return fmt.Sprintf(":white_circle: %s — %s: %s%s", head, strings.ReplaceAll(string(o.Status), "_", " "), slackText(o.Summary, maxNoticeSummary), belowThreshold(t))
}

func noteRound(t *Task, o Outcome) string {
	open := links(t, t.openPulls()...)
	switch {
	case o.Question != "":
		return fmt.Sprintf(":large_yellow_circle: %s — %s — need a call: %s", headline(t), open, slackText(o.Question, maxQuestionChars))
	case o.Status == OutcomeCannotFix:
		return fmt.Sprintf(":red_circle: %s — %s — need your review: %s", headline(t), open, slackText(o.Summary, maxNoticeSummary))
	}
	return ""
}

func noteReady(t *Task, c *Change) string {
	return fmt.Sprintf(":eyes: %s — %s is ready for review: every check passes and every comment has an answer.", headline(t), links(t, c))
}

func noteExhausted(t *Task, c *Change, rounds int) string {
	return fmt.Sprintf(":warning: %s — %s stopped after %s; over to a person.", headline(t), links(t, c), plural(rounds, "follow-up round"))
}

func noteAutoMerge(t *Task, c *Change, method string) string {
	return fmt.Sprintf(":large_blue_circle: %s — %s: auto-merge is on (%s).", headline(t), links(t, c), method)
}

func noteMergeWaits(t *Task, c *Change, note string) string {
	return fmt.Sprintf(":warning: %s — %s: %s", headline(t), links(t, c), slackText(note, maxMergeNoteChars))
}

func noteClosed(t *Task, c *Change, merged bool) string {
	if merged {
		return fmt.Sprintf(":white_check_mark: %s — %s merged.", headline(t), links(t, c))
	}
	return fmt.Sprintf(":x: %s — %s was closed without merging.", headline(t), links(t, c))
}

func notePaused(p *Project, reason string) string {
	return fmt.Sprintf(":rotating_light: Project *%s* (%s) paused itself: %s", slackText(p.Name, 80), p.ID, slackText(reason, 500))
}
