package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/text"
)

const (
	sharedContextPrefix  = "context/"
	organizationKey      = sharedContextPrefix + "organization.json"
	organizationAboutKey = sharedContextPrefix + "organization-about.json"
	channelContextPrefix = sharedContextPrefix + "channels/"

	directChannelPrefix = "D"

	// The organization's prose is written from this many of its repositories and of its channels, each on one line of this length.
	organizationFactRepos    = 30
	organizationFactChannels = 10
	organizationFactLine     = 240
	// The summarizer reads 4,000 characters of a fact and cuts the rest off mid-line, so a list ends on a whole line before that.
	organizationFactList = 3000
	// A repository pushed to within this long counts as in use.
	repositoryInUse = 90 * 24 * time.Hour
)

// OrganizationAboutMax is how many characters what an admin writes about the organization may have.
const OrganizationAboutMax = 4000

// ErrOrganizationAbout means a text about the organization is empty or longer than OrganizationAboutMax.
var ErrOrganizationAbout = errors.New("the text about the organization is empty or too long")

// ErrOrganizationAboutChanged means the stored text about the organization is not the one a change was made from.
var ErrOrganizationAboutChanged = errors.New("the text about the organization changed in the meantime")

// SharedContext is what the turns of many people say about the place they were asked in: the turns, newest first, the counts taken from all of them and the prose written from them.
type SharedContext struct {
	// Askers is how many people the turns are from.
	Askers  int                `json:"askers"`
	Metrics UserContextMetrics `json:"metrics"`
	Turns   []UserContextTurn  `json:"turns"`
	Updated time.Time          `json:"updated"`
	// Summary is the written profile; SummaryFor is the Fingerprint it was written from.
	Summary          string    `json:"summary,omitempty"`
	SummaryAt        time.Time `json:"summary_at,omitempty"`
	SummaryFor       string    `json:"summary_for,omitempty"`
	SummaryFailedAt  time.Time `json:"summary_failed_at,omitempty"`
	SummaryFailedFor string    `json:"summary_failed_for,omitempty"`
	// Fingerprint covers the turns the prose is written from.
	Fingerprint string `json:"fingerprint,omitempty"`
}

func (c *SharedContext) proseAbout(about string) prose {
	return prose{about, &c.Summary, &c.SummaryFor, &c.SummaryFailedFor, &c.SummaryAt, &c.SummaryFailedAt, c.Fingerprint}
}

func (c *SharedContext) keepProse(from *SharedContext) {
	c.Summary, c.SummaryAt, c.SummaryFor = from.Summary, from.SummaryAt, from.SummaryFor
	c.SummaryFailedAt, c.SummaryFailedFor = from.SummaryFailedAt, from.SummaryFailedFor
}

// ChannelContext is the shared context of one Slack channel.
type ChannelContext struct {
	ID string `json:"id"`
	ChannelFacts
	SharedContext
}

func (c *ChannelContext) prose() prose { return c.proseAbout(AboutChannel) }

// ContextPerson is one person the organization's context lists; ID is the identity they are shown and opened by.
type ContextPerson struct {
	ID         string    `json:"id"`
	Identities []string  `json:"identities"`
	Name       string    `json:"name,omitempty"`
	Title      string    `json:"title,omitempty"`
	Turns      int       `json:"turns"`
	LastSeen   time.Time `json:"last_seen"`
	// Written says whether a profile is written of them.
	Written bool `json:"written"`
}

// ContextChannel is one channel the organization's context lists.
type ContextChannel struct {
	ID string `json:"id"`
	ChannelFacts
	Turns    int       `json:"turns"`
	Askers   int       `json:"askers"`
	LastSeen time.Time `json:"last_seen"`
	Written  bool      `json:"written"`
}

// RepositoryFacts is what the code host says a repository of the organization is; Name is owner/name.
type RepositoryFacts struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Language    string    `json:"language,omitempty"`
	PushedAt    time.Time `json:"pushed_at"`
}

// ContextRepository is one repository of the organization and how many turns in public channels link to it.
type ContextRepository struct {
	RepositoryFacts
	Turns int `json:"turns"`
}

// OrganizationAbout is what an admin wrote about the organization. Every session is told it.
type OrganizationAbout struct {
	Text       string    `json:"text"`
	EditedBy   string    `json:"edited_by,omitempty"`
	EditorName string    `json:"editor_name,omitempty"`
	EditedAt   time.Time `json:"edited_at"`
}

// PlaceCounts says where the turns were asked: in channels everyone can read, in other channels, in direct messages and in the console.
type PlaceCounts struct {
	Public  int `json:"public"`
	Private int `json:"private"`
	Direct  int `json:"direct"`
	Console int `json:"console"`
}

// OrganizationContext is the shared context of everything asked, with who asked and where, and the organization's repositories. Its prose is written from the repositories and the public channels only.
type OrganizationContext struct {
	SharedContext
	// SummaryAbout is the EditedAt of what an admin had written when the summary was written; zero when nothing was.
	SummaryAbout time.Time           `json:"summary_about,omitzero"`
	Places       PlaceCounts         `json:"places"`
	People       []ContextPerson     `json:"people"`
	Channels     []ContextChannel    `json:"channels"`
	Repositories []ContextRepository `json:"repositories"`
}

func (o *OrganizationContext) prose() prose { return o.proseAbout(AboutOrganization) }

// AboutChanged reports whether the summary was written from another text of an admin than the one written at edited.
func (o *OrganizationContext) AboutChanged(edited time.Time) bool {
	return !o.SummaryAbout.Equal(edited)
}

func (o *OrganizationContext) due(edited time.Time) bool {
	// The minimum age spaces out rewrites for requests that keep arriving; what an admin wrote is taken up by the next pass.
	if o.AboutChanged(edited) {
		return dueAfter(o, 0)
	}
	return summaryDue(o)
}

// PublicChannels returns the ids of the channels everyone in the workspace can read.
func (o *OrganizationContext) PublicChannels() map[string]bool {
	out := map[string]bool{}
	for _, c := range o.Channels {
		if c.Public {
			out[c.ID] = true
		}
	}
	return out
}

// asker is one person and their turns, newest first, as the profile pass read them.
type asker struct {
	person ContextPerson
	turns  []UserContextTurn
}

func askerOf(p *UserContextProfile) asker {
	id := ""
	for _, identity := range p.Identities {
		if id == "" || slack.IsUserID(identity) {
			id = identity
		}
		if slack.IsUserID(identity) {
			break
		}
	}
	return asker{
		person: ContextPerson{
			ID: id, Identities: p.Identities, Name: p.Person.Name, Title: p.Person.Title,
			Turns: len(p.Turns), LastSeen: p.Metrics.LastSeen, Written: strings.TrimSpace(p.Summary) != "",
		},
		turns: p.Turns,
	}
}

func channelContextKey(id string) string {
	if !safeIDRe.MatchString(id) {
		return ""
	}
	return channelContextPrefix + id + ".json"
}

func fingerprintOf(turns []UserContextTurn) string {
	h := sha256.New()
	for _, t := range turns {
		_, _ = h.Write([]byte(t.ID + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func newestFirst(turns []UserContextTurn) {
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].At.After(turns[j].At) })
}

// spread takes the newest turns of each list in turn, so that a busy list does not crowd out the others.
func spread(lists [][]UserContextTurn, n int) []UserContextTurn {
	var out []UserContextTurn
	for depth, took := 0, true; took && len(out) < n; depth++ {
		took = false
		for _, turns := range lists {
			if depth < len(turns) && len(out) < n {
				out = append(out, turns[depth])
				took = true
			}
		}
	}
	newestFirst(out)
	return out
}

// organizationRepositories joins the listed repositories with how many of the turns link to each: the most linked first, then those in use.
func organizationRepositories(listed []RepositoryFacts, turns []UserContextTurn, now time.Time) []ContextRepository {
	linked := map[string]int{}
	for _, t := range turns {
		for _, repo := range namedRepos(t) {
			linked[strings.ToLower(repo)]++
		}
	}
	out := make([]ContextRepository, 0, len(listed))
	for _, r := range listed {
		out = append(out, ContextRepository{RepositoryFacts: r, Turns: linked[strings.ToLower(r.Name)]})
	}
	inUse := func(r ContextRepository) bool { return now.Sub(r.PushedAt) < repositoryInUse }
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Turns != b.Turns:
			return a.Turns > b.Turns
		case inUse(a) != inUse(b):
			return inUse(a)
		}
		return a.Name < b.Name
	})
	return out
}

func factLine(line string) string {
	return text.Truncate(strings.Join(strings.Fields(line), " "), organizationFactLine)
}

func factList(lines []string) string {
	size := -1
	for i, line := range lines {
		if size += utf8.RuneCountInString(line) + 1; size > organizationFactList {
			return strings.Join(lines[:i], "\n")
		}
	}
	return strings.Join(lines, "\n")
}

// organizationFacts is what the organization's prose is written from besides a spread of its turns: what an admin wrote, its repositories and what each public channel is for.
func organizationFacts(about string, repos []ContextRepository, channels []*ChannelContext) []SummaryFact {
	var facts []SummaryFact
	if about = strings.TrimSpace(about); about != "" {
		facts = append(facts, SummaryFact{Name: "what an admin wrote about the organization", Text: about})
	}
	var lines []string
	for _, r := range repos {
		if len(lines) == organizationFactRepos {
			break
		}
		line := r.Name
		if r.Language != "" {
			line += " (" + r.Language + ")"
		}
		if r.Description != "" {
			line += ": " + r.Description
		}
		if r.Turns > 0 {
			line += fmt.Sprintf(" [linked in %d requests]", r.Turns)
		}
		lines = append(lines, "- "+factLine(line))
	}
	if len(lines) > 0 {
		facts = append(facts, SummaryFact{Name: "its repositories, the most asked about first", Text: factList(lines)})
	}
	lines = nil
	for _, c := range channels {
		if len(lines) == organizationFactChannels {
			break
		}
		if !c.Public || c.Label == "" {
			continue
		}
		line := fmt.Sprintf("%s, %d requests of %d people", c.Label, c.Metrics.Turns, c.Askers)
		if summary := strings.TrimSpace(c.Summary); summary != "" {
			line += ": " + summary
		}
		lines = append(lines, "- "+factLine(line))
	}
	if len(lines) > 0 {
		facts = append(facts, SummaryFact{Name: "its public channels, the busiest first", Text: factList(lines)})
	}
	return facts
}

// withFacts extends the fingerprint of the turns over the facts prose is also written from.
func withFacts(fingerprint string, facts []SummaryFact) string {
	h := sha256.New()
	_, _ = h.Write([]byte(fingerprint))
	for _, f := range facts {
		_, _ = h.Write([]byte("\x00" + f.Name + "\x00" + f.Text))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// shared counts every turn it is given and keeps the newest; source are the turns its prose is written from.
func shared(turns, source []UserContextTurn, askers int) SharedContext {
	m := countMetrics(turns, nil)
	m.Channels, m.UnnamedChannels = nil, 0
	kept := newestTurns(turns)
	if kept == nil {
		kept = []UserContextTurn{}
	}
	return SharedContext{Askers: askers, Metrics: m, Turns: kept, Fingerprint: fingerprintOf(source), Updated: time.Now().UTC()}
}

// The content of a document is what it stores apart from when it was built, so a pass that finds nothing new writes nothing.
func (c *ChannelContext) content() []byte {
	x := *c
	x.Updated = time.Time{}
	out, _ := json.Marshal(x)
	return out
}

func (o *OrganizationContext) content() []byte {
	x := *o
	x.Updated = time.Time{}
	out, _ := json.Marshal(x)
	return out
}

// sharedWriter writes a document only when its content differs from what the bucket holds.
type sharedWriter struct {
	s       *UserContextStore
	holds   map[string][]byte
	written map[string]bool
}

func (w *sharedWriter) put(ctx context.Context, key string, doc any, content []byte) {
	if bytes.Equal(w.holds[key], content) {
		return
	}
	wctx, cancel := context.WithTimeout(ctx, userProfileWriteTimeout)
	defer cancel()
	if _, err := store.PutJSON(wctx, w.s.b, key, doc, store.Condition{}); err != nil {
		contextLogger.Warn("shared context not written", logs.ObjectAttr(key), logs.ErrAttr(err))
		return
	}
	w.holds[key] = content
	w.written[key] = true
}

// rebuildShared builds the context of the organization and of each channel from everyone's turns. It writes the counts first, so they show before any prose is asked for, and removes the channels nobody's turns name any more.
func (s *UserContextStore) rebuildShared(ctx context.Context, askers []asker) {
	e := s.enricher()
	was, _, err := store.GetJSON[OrganizationContext](ctx, s.b, organizationKey)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		// Written without what is stored, the document would lose its prose.
		contextLogger.Warn("shared context not read", logs.ObjectAttr(organizationKey), logs.ErrAttr(err))
		return
	}
	before := map[string]ChannelFacts{}
	if was != nil {
		for _, c := range was.Channels {
			before[c.ID] = c.ChannelFacts
		}
	}
	type place struct {
		facts  ChannelFacts
		turns  []UserContextTurn
		askers map[string]bool
	}
	places := map[string]*place{}
	org := &OrganizationContext{People: make([]ContextPerson, 0, len(askers)), Channels: []ContextChannel{}}
	var all, public []UserContextTurn
	for _, a := range askers {
		org.People = append(org.People, a.person)
		for _, t := range a.turns {
			t.Identity = a.person.ID
			all = append(all, t)
			switch {
			case t.Channel == "":
				org.Places.Console++
				continue
			case strings.HasPrefix(t.Channel, directChannelPrefix):
				org.Places.Direct++
				continue
			}
			p := places[t.Channel]
			if p == nil {
				p = &place{askers: map[string]bool{}}
				if e != nil {
					facts, answered := e.Channel(ctx, t.Channel)
					// A lookup that failed costs the channel nothing: what was known of it stands.
					if known, seen := before[t.Channel]; !answered && seen {
						facts = known
					}
					p.facts = facts
				}
				places[t.Channel] = p
			}
			p.turns = append(p.turns, t)
			p.askers[a.person.ID] = true
			if p.facts.Public {
				org.Places.Public++
				public = append(public, t)
			} else {
				org.Places.Private++
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	newestFirst(all)
	newestFirst(public)

	out := sharedWriter{s: s, holds: map[string][]byte{}, written: map[string]bool{}}
	channels := make([]*ChannelContext, 0, len(places))
	expected := map[string]bool{}
	for id, p := range places {
		key := channelContextKey(id)
		if key == "" {
			continue
		}
		expected[key] = true
		newestFirst(p.turns)
		c := &ChannelContext{ID: id, ChannelFacts: p.facts, SharedContext: shared(p.turns, p.turns, len(p.askers))}
		switch was, _, err := store.GetJSON[ChannelContext](ctx, s.b, key); {
		case err == nil:
			c.keepProse(&was.SharedContext)
			out.holds[key] = was.content()
		case !errors.Is(err, store.ErrNotFound):
			// Written without what is stored, a document would lose its prose.
			contextLogger.Warn("shared context not read", logs.ObjectAttr(key), logs.ErrAttr(err))
			return
		}
		channels = append(channels, c)
	}
	sort.Slice(channels, func(i, j int) bool {
		if channels[i].Metrics.Turns != channels[j].Metrics.Turns {
			return channels[i].Metrics.Turns > channels[j].Metrics.Turns
		}
		return channels[i].ID < channels[j].ID
	})
	sort.SliceStable(org.People, func(i, j int) bool { return org.People[i].Turns > org.People[j].Turns })

	org.SharedContext = shared(all, public, len(askers))
	// A repository's name is text of a turn, so only the turns everyone can read may name one here.
	org.Metrics.Repos = countMetrics(public, nil).Repos
	listed, known := []RepositoryFacts(nil), true
	if e != nil {
		listed, known = e.Repositories(ctx)
	}
	if was != nil {
		org.keepProse(&was.SharedContext)
		org.SummaryAbout = was.SummaryAbout
		out.holds[organizationKey] = was.content()
		// A listing that failed costs the repositories nothing: the ones listed before stand.
		for i := 0; !known && i < len(was.Repositories); i++ {
			listed = append(listed, was.Repositories[i].RepositoryFacts)
		}
	}
	org.Repositories = organizationRepositories(listed, public, time.Now())
	about, _, err := s.OrganizationAbout(ctx)
	if err != nil {
		contextLogger.Warn("shared context not read", logs.ObjectAttr(organizationAboutKey), logs.ErrAttr(err))
		return
	}
	var written string
	var edited time.Time
	if about != nil {
		written, edited = about.Text, about.EditedAt
	}
	// The organization's prose rests on what the channels' prose says, so its evidence is read again once theirs is written.
	asked := org.Fingerprint
	var facts []SummaryFact
	weigh := func() {
		facts = organizationFacts(written, org.Repositories, channels)
		org.Fingerprint = withFacts(asked, facts)
	}
	weigh()
	putOrganization := func() {
		org.Channels = make([]ContextChannel, 0, len(channels))
		for _, c := range channels {
			org.Channels = append(org.Channels, ContextChannel{
				ID: c.ID, ChannelFacts: c.ChannelFacts, Turns: c.Metrics.Turns, Askers: c.Askers,
				LastSeen: c.Metrics.LastSeen, Written: strings.TrimSpace(c.Summary) != "",
			})
		}
		out.put(ctx, organizationKey, org, org.content())
	}

	for _, c := range channels {
		out.put(ctx, channelContextKey(c.ID), c, c.content())
	}
	putOrganization()

	summaries := summaryPass{budget: s.summaryBudget()}
	// One piece of prose is kept back for the organization when its own is due, or the channels would use up every pass.
	kept := 0
	if writable := len(public) > 0 || len(facts) > 0; writable && summaries.budget > 0 && org.due(edited) {
		kept = 1
	}
	summaries.budget -= kept
	var everyone [][]UserContextTurn
	for _, c := range channels {
		if ctx.Err() != nil {
			return
		}
		if c.Public {
			everyone = append(everyone, c.Turns)
		}
		if turns := summaryTurns(c.Turns); len(turns) > 0 && summaryDue(c) {
			summaries.write(ctx, s, c, turns)
			out.put(ctx, channelContextKey(c.ID), c, c.content())
		}
	}
	summaries.budget += kept
	weigh()
	switch turns := summaryTurns(spread(everyone, userProfileSummaryTurns)); {
	case len(turns) > 0 || len(facts) > 0:
		if org.due(edited) {
			summaries.write(ctx, s, org, turns, facts...)
		}
	case org.AboutChanged(edited):
		// Nothing is left to write from, so prose that rests on a text its admin took back goes with the text.
		org.keepProse(&SharedContext{})
		org.SummaryAbout = edited
	}
	// The fingerprint covers the admin's text, so a summary written from this evidence was written from this text.
	if org.SummaryFor == org.Fingerprint {
		org.SummaryAbout = edited
	}
	putOrganization()

	removed := 0
	if objs, err := s.b.List(ctx, channelContextPrefix); err != nil {
		contextLogger.Warn("shared context sweep: the documents could not be listed", logs.ErrAttr(err))
	} else {
		for _, o := range objs {
			if expected[o.Key] || !strings.HasSuffix(o.Key, ".json") {
				continue
			}
			if err := s.b.Delete(ctx, o.Key, ""); err != nil {
				contextLogger.Warn("a stale shared context document could not be deleted", logs.ObjectAttr(o.Key), logs.ErrAttr(err))
				continue
			}
			removed++
		}
	}
	contextLogger.Info("shared context pass done", peopleAttr(len(askers)), channelCountAttr(len(channels)), writtenAttr(len(out.written)), summarisedAttr(summaries.written), summaryFailuresAttr(summaries.failed), summariesWaitingAttr(summaries.waiting), staleRemovedAttr(removed), summarizerBusyAttr(summaries.busy), logs.ErrAttr(summaries.firstFailure))
}

// Organization returns the stored context of the organization; found is false until the first pass has written it.
func (s *UserContextStore) Organization(ctx context.Context) (org *OrganizationContext, found bool, err error) {
	if s == nil {
		return nil, false, nil
	}
	org, _, err = store.GetJSON[OrganizationContext](ctx, s.b, organizationKey)
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, nil
	}
	return org, err == nil, err
}

// OrganizationAbout returns what an admin wrote about the organization; found is false when nobody has.
func (s *UserContextStore) OrganizationAbout(ctx context.Context) (about *OrganizationAbout, found bool, err error) {
	if s == nil {
		return nil, false, nil
	}
	about, _, err = store.GetJSON[OrganizationAbout](ctx, s.b, organizationAboutKey)
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, nil
	}
	return about, err == nil, err
}

// SetOrganizationAbout stores what an admin wrote about the organization in place of the text written at replaces, the zero time when none was.
func (s *UserContextStore) SetOrganizationAbout(ctx context.Context, about OrganizationAbout, replaces time.Time) (*OrganizationAbout, error) {
	about.Text = strings.TrimSpace(about.Text)
	if about.Text == "" || utf8.RuneCountInString(about.Text) > OrganizationAboutMax {
		return nil, ErrOrganizationAbout
	}
	cond := store.Condition{IfNoneMatch: true}
	switch was, tag, err := store.GetJSON[OrganizationAbout](ctx, s.b, organizationAboutKey); {
	case errors.Is(err, store.ErrNotFound):
		if !replaces.IsZero() {
			return nil, ErrOrganizationAboutChanged
		}
	case err != nil:
		return nil, err
	case !was.EditedAt.Equal(replaces):
		return nil, ErrOrganizationAboutChanged
	default:
		cond = store.Condition{IfMatch: tag}
	}
	about.EditedAt = time.Now().UTC()
	switch _, err := store.PutJSON(ctx, s.b, organizationAboutKey, about, cond); {
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNotFound):
		return nil, ErrOrganizationAboutChanged
	case err != nil:
		return nil, err
	}
	return &about, nil
}

// ClearOrganizationAbout removes the text about the organization written at replaces; a text already gone is no error.
func (s *UserContextStore) ClearOrganizationAbout(ctx context.Context, replaces time.Time) error {
	was, tag, err := store.GetJSON[OrganizationAbout](ctx, s.b, organizationAboutKey)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return err
	case !was.EditedAt.Equal(replaces):
		return ErrOrganizationAboutChanged
	}
	if err = s.b.Delete(ctx, organizationAboutKey, tag); errors.Is(err, store.ErrConflict) {
		return ErrOrganizationAboutChanged
	}
	return err
}

// ChannelContext returns the stored context of one channel; found is false when no turn was asked there.
func (s *UserContextStore) ChannelContext(ctx context.Context, id string) (c *ChannelContext, found bool, err error) {
	key := channelContextKey(id)
	if s == nil || key == "" {
		return nil, false, nil
	}
	c, _, err = store.GetJSON[ChannelContext](ctx, s.b, key)
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, nil
	}
	return c, err == nil, err
}
