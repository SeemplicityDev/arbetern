// Package digest writes what a session did as text, for another session to read.
package digest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

// Limits of a part, in bytes.
const (
	maxFact    = 1000
	maxAsked   = 1500
	maxAnswer  = 6000
	maxWritten = 3000
	maxArg     = 500
	maxCall    = 4000
	maxError   = 1000
)

const (
	gap      = "\n\n"
	maxPosts = 5

	stampLayout = "2006-01-02 15:04 UTC"
	clockLayout = "15:04:05"
)

var endings = map[string]string{
	sessions.ReasonStopped:    "it was stopped",
	sessions.ReasonIdle:       "nothing was asked of it for a while",
	sessions.ReasonLifetime:   "it reached its time limit",
	sessions.ReasonMaxTokens:  "it reached its token limit",
	sessions.ReasonNoRoom:     "its instructions and tools left no room to work in",
	sessions.ReasonCompleted:  "its work was done",
	sessions.ReasonError:      "it ended with an error",
	sessions.ReasonNotStarted: "its pod never started",
	sessions.ReasonPodLost:    "its pod was lost",
	sessions.ReasonTerminated: "its pod was shut down",
}

func stamp(t time.Time) string { return t.UTC().Format(stampLayout) }

func quoted(name, unnamed string) string {
	if name = strings.Join(strings.Fields(name), " "); name == "" {
		return unnamed
	}
	return `"` + name + `"`
}

func who(p access.Principal) string { return cmp.Or(p.Name, p.ID, "an unknown person") }

// RanFor says in a few words what a session ran for.
func RanFor(s *sessions.Session) string {
	ref := s.Ref
	switch s.Kind {
	case sessions.KindWorkflow:
		out := "a run of the workflow " + quoted(ref[sessions.RefWorkflowName], ref[sessions.RefWorkflow])
		if item := ref[sessions.RefItem]; item != "" {
			out += " on the " + ref[sessions.RefItemSource] + " item " + item
		}
		return out
	case sessions.KindDashboard:
		return "a render of the dashboard " + quoted(ref[sessions.RefWorkflowName], ref[sessions.RefWorkflow])
	case sessions.KindProject:
		part := "the first session"
		if n := ref[sessions.RefRound]; n != "" && n != "0" {
			part = "follow-up round " + n
		}
		return part + " of task " + ref[sessions.RefTask] + " of the project " + quoted(ref[sessions.RefProjectName], ref[sessions.RefProject])
	case sessions.KindThread:
		return "a request of " + who(s.Opener) + " in Slack"
	}
	return "a request of " + who(s.Opener) + " in the console"
}

func grants(g access.Grant) string {
	var parts []string
	for _, id := range g.Read {
		if !slices.Contains(g.Write, id) {
			parts = append(parts, id+" (read)")
		}
	}
	for _, id := range g.Write {
		parts = append(parts, id+" (read and write)")
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}

func span(s *sessions.Session) string {
	opened := "opened " + stamp(s.CreatedAt)
	switch {
	case s.EndedAt.IsZero() && s.Turn != nil:
		return opened + ", working on a request now"
	case s.EndedAt.IsZero():
		return opened + ", still open"
	}
	ended := opened + ", ended " + stamp(s.EndedAt)
	if why := cmp.Or(endings[s.Reason], s.Reason); why != "" {
		ended += " (" + why + ")"
	}
	return ended
}

// Unpushed says which changes a session had not pushed when it ended and how to get them, for a reader with or without a
// session's shell; empty when none are kept.
func Unpushed(s *sessions.Session, now time.Time, shell bool) string {
	var lines []string
	for _, a := range s.Unpushed(now) {
		u := a.Unpushed
		on := "on top of commit " + u.Base
		switch u.Branch {
		case "":
		case sessions.StashRef:
			on = "stashed " + on
		default:
			on = "made on branch " + u.Branch + " " + on
		}
		if u.LeftOut > 0 {
			on += fmt.Sprintf(", without new files that were large, too many or named like a secret (%d)", u.LeftOut)
		}
		how := fmt.Sprintf("read_session gives the patch for the file %q%s, and git apply --3way puts them back in a checkout of that repository.", a.Name, map[bool]string{true: ", encoded with base64: true"}[u.Base64])
		if shell {
			how = "In a checkout of that repository, this puts them back: " + putBack(s.ID, a)
		}
		lines = append(lines, fmt.Sprintf("Changes to %s that it had not pushed (files: %d), %s. %s", u.Repo, u.Files, on, how))
	}
	return strings.Join(lines, "\n")
}

func putBack(id string, a sessions.Attachment) string {
	args, decode := map[string]any{"session": id, "file": a.Name}, ""
	if a.Unpushed.Base64 {
		args["base64"], decode = true, " | base64 -d"
	}
	call, _ := json.Marshal(args)
	quoted := strings.ReplaceAll(string(call), "'", `'\''`)
	const patch = "/tmp/unpushed.patch"
	// A refusal is printed where the patch would be, so it is shown when nothing could be applied.
	return fmt.Sprintf("arbetern-session tool read_session '%s'%s > %s && git apply --3way %s || head -c 500 %s", quoted, decode, patch, patch, patch)
}

// Line is a session in one line: its id, what it ran for and when.
func Line(s *sessions.Session) string { return s.ID + ": " + RanFor(s) + ", " + span(s) }

// Unnamed is Line without what the session ran for and for whom.
func Unnamed(s *sessions.Session) string { return s.ID + ": a private session, " + span(s) }

// Facts says what a session is, for a reader with or without a session's shell: what it ran for, when, how it ended and what it has used.
func Facts(s *sessions.Session, console string, shell bool) string {
	lines := []string{"Session " + Line(s)}
	if console != "" {
		lines = append(lines, "Page: "+console+sessions.PagePath(s.ID))
	}
	if h := s.Harness; h != nil && cmp.Or(h.ModelName, h.Model) != "" {
		lines = append(lines, "Model: "+cmp.Or(h.ModelName, h.Model))
	}
	if used := grants(s.Used); used != "" {
		lines = append(lines, "Has used: "+used)
	}
	if s.Withholds() {
		lines = append(lines, "It read data marked sensitive ("+strings.Join(s.Sensitive, ", ")+"), so nothing it wrote from then on is kept.")
	}
	var files []string
	for _, a := range s.Attachments {
		if a.Unpushed == nil {
			files = append(files, a.Name)
		}
	}
	if len(files) > 0 {
		lines = append(lines, "Files it handed over: "+strings.Join(files, ", "))
	}
	if kept := Unpushed(s, time.Now(), shell); kept != "" {
		lines = append(lines, strings.Split(kept, "\n")...)
	}
	if len(s.Posts) > maxPosts {
		lines = append(lines, fmt.Sprintf("Wrote in %d Slack threads, the last ones:", len(s.Posts)))
	}
	for _, p := range s.Posts[max(0, len(s.Posts)-maxPosts):] {
		lines = append(lines, "Wrote in Slack: "+cmp.Or(p.URL, "channel "+p.Channel+", thread "+p.ThreadTS))
	}
	for i, line := range lines {
		lines[i] = text.Truncate(line, maxFact)
	}
	return strings.Join(lines, "\n")
}

type request struct {
	asked  sessions.Event
	answer *sessions.Event
}

func (r request) text() string {
	var b strings.Builder
	switch {
	case r.asked.WrapUp:
		b.WriteString("arbetern asked it to wrap up, " + stamp(r.asked.At) + ".")
	case r.asked.Type == "":
	default:
		fmt.Fprintf(&b, "Asked by %s, %s:\n%s", cmp.Or(r.asked.By, "arbetern"), stamp(r.asked.At), body(r.asked, maxAsked))
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	if r.answer == nil {
		b.WriteString("It has not answered.")
		return b.String()
	}
	fmt.Fprintf(&b, "Answered (%s), %s:\n%s", cmp.Or(r.answer.Outcome, "ended"), stamp(r.answer.At), body(*r.answer, maxAnswer))
	return b.String()
}

func body(e sessions.Event, most int) string {
	switch t := strings.TrimSpace(e.Text); {
	case e.Withheld:
		return sessions.WithheldResult
	case t == "":
		return "(no text)"
	default:
		return text.Truncate(t, most)
	}
}

// Requests lists what a session was asked and what it answered; when that is over most bytes, the oldest are left out.
func Requests(events []sessions.Event, most int) string {
	var all []request
	open := map[string]int{}
	for _, e := range events {
		switch e.Type {
		case sessions.EventTurnStarted:
			if _, seen := open[e.Turn]; !seen {
				open[e.Turn] = len(all)
				all = append(all, request{asked: e})
			}
		case sessions.EventTurnEnded:
			i, seen := open[e.Turn]
			if !seen {
				i = len(all)
				open[e.Turn] = i
				all = append(all, request{})
			}
			all[i].answer = &e
		}
	}
	texts, size := make([]string, len(all)), 0
	for i, r := range all {
		texts[i] = r.text()
		size += len(texts[i]) + len(gap)
	}
	left, note := 0, ""
	for ; size-len(gap)+len(note) > most && left < len(all)-1; left++ {
		size -= len(texts[left]) + len(gap)
		note = fmt.Sprintf("(%d earlier requests are left out)", left+1) + gap
	}
	return note + strings.Join(texts[left:], gap)
}

func call(e sessions.Event) string {
	args := make([]string, 0, len(e.Args))
	for _, name := range slices.Sorted(maps.Keys(e.Args)) {
		args = append(args, name+": "+text.Truncate(e.Args[name], maxArg))
	}
	if e.Withheld {
		args = append(args, "arguments not kept")
	}
	return "called " + strings.TrimPrefix(e.Tool, sessions.GatewayToolPrefix) + "(" + text.Truncate(strings.Join(args, ", "), maxCall) + ")"
}

func step(e sessions.Event) string {
	switch e.Type {
	case sessions.EventTurnStarted:
		if e.WrapUp {
			return "arbetern asked it to wrap up"
		}
		return "was asked by " + cmp.Or(e.By, "arbetern") + ": " + body(e, maxAsked)
	case sessions.EventText:
		return "wrote: " + body(e, maxWritten)
	case sessions.EventToolCalled:
		return call(e)
	case sessions.EventToolDone:
		tool := strings.TrimPrefix(e.Tool, sessions.GatewayToolPrefix)
		switch {
		case e.Failed:
			return tool + " failed: " + body(e, maxError)
		case e.Exit != nil && *e.Exit != 0:
			return fmt.Sprintf("%s ended with exit status %d", tool, *e.Exit)
		}
	case sessions.EventNote:
		return "note: " + body(e, maxError)
	case sessions.EventTurnEnded:
		return fmt.Sprintf("answered (%s): %s", cmp.Or(e.Outcome, "ended"), body(e, maxAnswer))
	case sessions.EventSubagentStarted:
		return "started the subagent " + quoted(e.Text, "without a name") + ", asked: " + text.Truncate(strings.Join(slices.Sorted(maps.Values(e.Args)), " "), maxAsked)
	case sessions.EventSubagentEnded:
		return fmt.Sprintf("the subagent answered (%s): %s", cmp.Or(e.Outcome, "ended"), body(e, maxWritten))
	}
	return ""
}

// Steps writes events one after the other, as many as fit in most bytes and at least one, and returns the number of the last one it covers.
func Steps(events []sessions.Event, most int) (steps string, last int64) {
	var lines []string
	for _, e := range events {
		line := step(e)
		if line == "" {
			last = e.Seq
			continue
		}
		if e.Agent > 0 {
			line = fmt.Sprintf("[subagent %d] %s", e.Agent, line)
		}
		line = fmt.Sprintf("%d. %s %s", e.Seq, e.At.UTC().Format(clockLayout), line)
		if len(line) > most && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		most -= len(line) + len("\n")
		last = e.Seq
	}
	return strings.Join(lines, "\n"), last
}
