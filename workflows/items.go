package workflows

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/resultschema"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	maxInputs           = 8
	maxInputValue       = 200
	maxInputDescription = 300
	maxItemsQuery       = 4000
	maxItemsMatch       = 1000
	maxWithin           = 30 * 24 * time.Hour
	itemRetention       = 30 * 24 * time.Hour
	maxItemRuns         = 1000

	noItemsResult    = "Nothing to do: the item source holds no item that is due."
	itemsErrorPrefix = "reading the items failed"
)

var (
	inputNameRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	slackChannelRe = regexp.MustCompile(`^[CG][A-Z0-9]{6,20}$`)
	slackPosterRe  = regexp.MustCompile(`^[UWB][A-Z0-9]{6,20}$`)
)

// SlackQuery is what a slack item source reads: one channel, and the users or bots whose messages count; none means everyone's.
type SlackQuery struct {
	Channel string
	From    []string
}

// ParseSlackQuery reads a slack source's query: in:<channel id> once, and from:<user or bot id> for each poster that counts.
func ParseSlackQuery(query string) (SlackQuery, error) {
	var q SlackQuery
	for _, term := range strings.Fields(query) {
		key, value, _ := strings.Cut(term, ":")
		switch {
		case key == "in" && q.Channel == "" && slackChannelRe.MatchString(value):
			q.Channel = value
		case key == "from" && slackPosterRe.MatchString(value):
			q.From = append(q.From, value)
		default:
			return SlackQuery{}, fmt.Errorf("items.query of a slack source takes in:<channel id> once and from:<user or bot id> terms, ids rather than names: %q is not one", term)
		}
	}
	if q.Channel == "" {
		return SlackQuery{}, errors.New("items.query of a slack source needs in:<channel id>")
	}
	return q, nil
}

// inputValues is every declared input: what the run was given, else the default.
func (w *Workflow) inputValues(given map[string]string) map[string]string {
	out := make(map[string]string, len(w.Inputs))
	for _, in := range w.Inputs {
		out[in.Name] = in.Default
		if v := strings.TrimSpace(given[in.Name]); v != "" {
			out[in.Name] = v
		}
	}
	return out
}

// checkGiven refuses values for inputs the workflow does not declare, and values that are not one short line.
func (w *Workflow) checkGiven(given map[string]string) error {
	for name, v := range given {
		if !slices.ContainsFunc(w.Inputs, func(in Input) bool { return in.Name == name }) {
			return fmt.Errorf("the workflow has no input %q", name)
		}
		if err := checkValue(name, v); err != nil {
			return err
		}
	}
	return nil
}

func checkValue(name, v string) error {
	if strings.ContainsAny(v, "\r\n") || len(v) > maxInputValue {
		return fmt.Errorf("input %q takes one line of at most %d characters", name, maxInputValue)
	}
	return nil
}

func validateInputs(inputs []Input) error {
	if len(inputs) > maxInputs {
		return fmt.Errorf("a workflow takes at most %d inputs", maxInputs)
	}
	seen := map[string]bool{}
	for _, in := range inputs {
		switch {
		case !inputNameRe.MatchString(in.Name):
			return fmt.Errorf("input name %q must be lower-case letters, digits and underscores, starting with a letter", in.Name)
		case seen[in.Name]:
			return fmt.Errorf("input %q is declared twice", in.Name)
		case len(in.Description) > maxInputDescription:
			return fmt.Errorf("the description of input %q is longer than %d characters", in.Name, maxInputDescription)
		}
		if err := checkValue(in.Name, in.Default); err != nil {
			return err
		}
		seen[in.Name] = true
	}
	return nil
}

func validateItems(items *Items, inputs []Input) error {
	if items == nil {
		return nil
	}
	switch items.Source {
	case ItemsJira, ItemsFreshdesk, ItemsSlack:
	default:
		return fmt.Errorf("items.source must be %q, %q or %q", ItemsJira, ItemsFreshdesk, ItemsSlack)
	}
	if q := strings.TrimSpace(items.Query); q == "" || len(q) > maxItemsQuery {
		return fmt.Errorf("items.query is required, at most %d characters", maxItemsQuery)
	}
	if items.Source == ItemsSlack {
		if _, err := ParseSlackQuery(items.Query); err != nil {
			return err
		}
	}
	if !slices.ContainsFunc(inputs, func(in Input) bool { return in.Name == items.Input }) {
		return fmt.Errorf("items.input %q must name a declared input", items.Input)
	}
	if len(items.Match) > maxItemsMatch {
		return fmt.Errorf("items.match is longer than %d characters", maxItemsMatch)
	}
	if _, err := regexp.Compile(items.Match); err != nil {
		return fmt.Errorf("items.match is not a regular expression: %w", err)
	}
	if items.Within == "" {
		switch items.Source {
		case ItemsFreshdesk:
			return errors.New("items.within is required for a freshdesk source, which can only search by date")
		case ItemsSlack:
			return errors.New("items.within is required for a slack source, so that a run never reads a channel's whole history")
		}
		return nil
	}
	d, err := time.ParseDuration(items.Within)
	if err != nil || d < time.Minute || d > maxWithin {
		return fmt.Errorf("items.within must be a Go duration from 1m to %s, such as 6h", maxWithin)
	}
	return nil
}

func validateTasks(tasks []Task) error {
	for i, t := range tasks {
		prompt, run := strings.TrimSpace(t.Prompt) != "", strings.TrimSpace(t.Run) != ""
		if strings.TrimSpace(t.Name) == "" || prompt == run {
			return fmt.Errorf("task %d requires a name and either a prompt or a run script", i+1)
		}
		if _, err := taskTimeout(t.Timeout); err != nil {
			return fmt.Errorf("task %q: %w", t.Name, err)
		}
		if run {
			if err := validateRunTask(t); err != nil {
				return err
			}
			continue
		}
		if t.Subagents < 0 || t.Subagents > sessions.MaxSubagents {
			return fmt.Errorf("task %q: subagents must be from 1 to %d, or 0 for none", t.Name, sessions.MaxSubagents)
		}
		if len(t.ResultSchema) == 0 {
			continue
		}
		if _, err := resultschema.Compile(t.ResultSchema); err != nil {
			return fmt.Errorf("task %q: %w", t.Name, err)
		}
	}
	return nil
}

// validateRun checks the parts of a workflow that shape what each run receives.
func validateRun(size string, inputs []Input, items *Items, tasks []Task) error {
	if err := validateInputs(inputs); err != nil {
		return err
	}
	if err := validateItems(items, inputs); err != nil {
		return err
	}
	if err := validateTasks(tasks); err != nil {
		return err
	}
	if size != "" && size != SizeLight && size != SizeCode {
		return fmt.Errorf("invalid size %q: use %q or %q", size, SizeLight, SizeCode)
	}
	if err := checkScriptSize(size, tasks); err != nil {
		return err
	}
	return validateWhen(inputs, tasks)
}

func validateWhen(inputs []Input, tasks []Task) error {
	for i, t := range tasks {
		switch {
		case t.When == "":
		case i == 0:
			return fmt.Errorf("task %q: the first task always runs, so it takes no when", t.Name)
		case !slices.ContainsFunc(inputs, func(in Input) bool { return in.Name == t.When }):
			return fmt.Errorf("task %q: when names %q, which is not one of the workflow's inputs", t.Name, t.When)
		}
	}
	return nil
}

// nextItem is the oldest item of the workflow's source that is due, or "" when there is none.
func (r *Registry) nextItem(ctx context.Context, w *Workflow) (string, error) {
	r.mu.RLock()
	src := r.items
	r.mu.RUnlock()
	if src == nil {
		return "", errors.New("this deployment cannot read workflow items")
	}
	var since time.Time
	if d, err := time.ParseDuration(w.Items.Within); err == nil && w.Items.Within != "" {
		since = time.Now().Add(-d)
	}
	match, err := regexp.Compile(w.Items.Match)
	if err != nil {
		return "", fmt.Errorf("items.match: %w", err)
	}
	items, err := src.Items(ctx, w.Items.Source, w.Items.Query, since)
	if err != nil {
		return "", err
	}
	for _, it := range items {
		if it.ID == "" || checkValue(w.Items.Input, it.ID) != nil || !match.MatchString(it.Text) {
			continue
		}
		if !since.IsZero() && !it.Created.IsZero() && it.Created.Before(since) {
			continue
		}
		if _, done := w.ItemRuns[it.ID]; w.Items.Once && done {
			continue
		}
		return it.ID, nil
	}
	return "", nil
}

func (r *Registry) noteItemRun(ctx context.Context, label, id, item string) error {
	now := time.Now().UTC()
	_, err := r.docs.Update(ctx, store.Key(label, id), func(w *Workflow) error {
		if w.ItemRuns == nil {
			w.ItemRuns = map[string]string{}
		}
		for k, at := range w.ItemRuns {
			if t, err := time.Parse(time.RFC3339, at); err != nil || now.Sub(t) > itemRetention {
				delete(w.ItemRuns, k)
			}
		}
		for len(w.ItemRuns) >= maxItemRuns {
			oldest := ""
			for k, at := range w.ItemRuns {
				if oldest == "" || at < w.ItemRuns[oldest] {
					oldest = k
				}
			}
			delete(w.ItemRuns, oldest)
		}
		w.ItemRuns[item] = now.Format(time.RFC3339)
		return nil
	})
	return err
}

// A source that cannot be read is shown on the workflow, but is not a failed run: an outage of the source must not pause it.
func (r *Registry) noteItemsError(label, id string, err error) {
	logger.Warn("the items of a workflow could not be read", logs.WorkflowAttr(label, id), logs.ErrAttr(err))
	at := time.Now().UTC().Format("2006-01-02 15:04 UTC")
	r.setItemsError(label, id, fmt.Sprintf("%s at %s: %s", itemsErrorPrefix, at, text.Truncate(withoutURL(err), 500)))
}

func (r *Registry) setItemsError(label, id, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	if _, err := r.docs.Update(ctx, store.Key(label, id), func(w *Workflow) error {
		if msg != "" || strings.HasPrefix(w.LastError, itemsErrorPrefix) {
			w.LastError = msg
		}
		return nil
	}); err != nil && !errors.Is(err, store.ErrNotFound) {
		logger.Warn("the items error could not be noted", logs.WorkflowAttr(label, id), logs.ErrAttr(err))
	}
}

func withoutURL(err error) string {
	var uerr *url.Error
	if !errors.As(err, &uerr) {
		return err.Error()
	}
	op := uerr.Op
	if u, perr := url.Parse(uerr.URL); perr == nil && u.Host != "" {
		op += " " + u.Host
	}
	return strings.Replace(err.Error(), uerr.Error(), fmt.Sprintf("%s: %v", op, uerr.Err), 1)
}
