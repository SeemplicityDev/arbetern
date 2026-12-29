package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/planner"
)

// lookupCacheMax bounds the Slack lookup caches: their keys arrive in events, which are not a closed set.
const lookupCacheMax = 4096

// slackPerson is one users.info answer, kept whole because the profile pass
// wants both halves of it: who the person is and which other key they are
// recorded under.
type slackPerson struct {
	facts   commands.PersonFacts
	aliases []string
}

const (
	profileLookupTTL  = 24 * time.Hour
	nameLookupsAtOnce = 4
	slackHold         = 30 * time.Second
)

var errSlackHeld = errors.New("slack failed to answer a lookup moments ago")

// ProfileEnricher reads what Slack knows about the people and channels in stored context, and has the planner sum it up.
// The email key is a one-way hash, so a Slack ID links to it and never the reverse.
type ProfileEnricher struct {
	slack    *slack.Client
	planner  *planner.Client
	people   *ttlcache.Keyed[string, slackPerson]
	channels *ttlcache.Keyed[string, commands.ChannelFacts]
	repos    *ttlcache.Cache[[]commands.RepositoryFacts]
	hold     httpx.Window
	waiting  sync.Map // ids with a lookup under way
	slots    chan struct{}
	// scopeWarned keeps the missing-scope notice to one line per process.
	scopeWarned atomic.Bool
}

// NewProfileEnricher returns an enricher; without a planner it writes no summaries.
func NewProfileEnricher(slackClient *slack.Client, plannerClient *planner.Client) *ProfileEnricher {
	p := &ProfileEnricher{slack: slackClient, planner: plannerClient, slots: make(chan struct{}, nameLookupsAtOnce)}
	p.people = ttlcache.NewKeyed(profileLookupTTL, lookupCacheMax, p.fetchPerson)
	p.channels = ttlcache.NewKeyed(profileLookupTTL, lookupCacheMax, p.fetchChannel)
	return p
}

// ListRepositories lets the enricher say what the organization's repositories are, asking GitHub once a day.
func (p *ProfileEnricher) ListRepositories(gh *github.Client) {
	p.repos = ttlcache.New(profileLookupTTL, func(ctx context.Context) ([]commands.RepositoryFacts, error) {
		owner, err := gh.ResolveOwner(ctx)
		if err != nil {
			return nil, err
		}
		listed, err := gh.DescribeRepositories(ctx, owner)
		if err != nil {
			return nil, err
		}
		out := make([]commands.RepositoryFacts, len(listed))
		for i, r := range listed {
			out[i] = commands.RepositoryFacts{Name: r.Name, Description: r.Description, Language: r.Language, PushedAt: r.PushedAt}
		}
		return out, nil
	})
}

func (p *ProfileEnricher) Repositories(ctx context.Context) ([]commands.RepositoryFacts, bool) {
	if p.repos == nil {
		return nil, true
	}
	repos, err := p.repos.Get(ctx)
	if err != nil {
		contextLogger.Warn("the organization's repositories could not be listed", logs.ErrAttr(err))
		return nil, false
	}
	return repos, true
}

func (p *ProfileEnricher) lookup(ctx context.Context, id string) slackPerson {
	if p.slack == nil || !slack.IsUserID(id) {
		return slackPerson{}
	}
	person, _ := p.people.Get(ctx, id)
	return person
}

// DisplayName is the cached Slack name of id, or "" while it is looked up in the background: the caller never waits on Slack.
func (p *ProfileEnricher) DisplayName(id string) string {
	if p.slack == nil || !slack.IsUserID(id) {
		return ""
	}
	if person, ok := p.people.Cached(id); ok {
		return person.facts.Name
	}
	if _, waiting := p.waiting.LoadOrStore(id, nil); !waiting {
		safego.Go("resolve user name "+id, func() {
			defer p.waiting.Delete(id)
			p.slots <- struct{}{}
			defer func() { <-p.slots }()
			p.lookup(context.Background(), id)
		})
	}
	return ""
}

func (p *ProfileEnricher) unanswered(err error) error {
	// A final answer is cached like a hit, so the hourly profile pass does not re-ask Slack what it already knows.
	if slack.IsAnswer(err) {
		return nil
	}
	p.hold.Close(slackHold)
	return err
}

func (p *ProfileEnricher) fetchPerson(_ context.Context, id string) (slackPerson, error) {
	if p.hold.Left() > 0 {
		return slackPerson{}, errSlackHeld
	}
	user, err := p.slack.GetUserInfo(id)
	if err != nil {
		contextLogger.Warn("a person's Slack profile could not be read", logs.UserAttr(id), logs.ErrAttr(err))
		return slackPerson{}, p.unanswered(err)
	}
	if user == nil {
		return slackPerson{}, nil
	}
	out := slackPerson{facts: commands.PersonFacts{
		Name:     slack.DisplayName(user),
		Title:    user.Profile.Title,
		Timezone: text.FirstNonBlank(user.TZLabel, user.TZ),
	}}
	if email := strings.TrimSpace(user.Profile.Email); email != "" {
		out.aliases = []string{commands.UserContextID(email)}
	}
	return out, nil
}

func (p *ProfileEnricher) fetchChannel(_ context.Context, id string) (commands.ChannelFacts, error) {
	if p.hold.Left() > 0 {
		return commands.ChannelFacts{Note: channelUnanswered}, errSlackHeld
	}
	ch, err := p.slack.GetChannel(id)
	if err != nil {
		return commands.ChannelFacts{Note: p.channelNameReason(id, err)}, p.unanswered(err)
	}
	if ch.Name == "" {
		return commands.ChannelFacts{Note: "Slack returned no name for this channel.", Public: ch.Public}, nil
	}
	return commands.ChannelFacts{Label: "#" + ch.Name, Public: ch.Public}, nil
}

func (p *ProfileEnricher) Link(ctx context.Context, id string) []string {
	return p.lookup(ctx, id).aliases
}

func (p *ProfileEnricher) Person(ctx context.Context, ids []string) commands.PersonFacts {
	for _, id := range ids {
		if facts := p.lookup(ctx, id).facts; facts.Name != "" || facts.Title != "" {
			return facts
		}
	}
	return commands.PersonFacts{}
}

// Channel answers from one conversations.info call a day: the label to show, or the reason there is none, phrased for whoever has to fix it.
func (p *ProfileEnricher) Channel(ctx context.Context, id string) (commands.ChannelFacts, bool) {
	if p.slack == nil || id == "" {
		return commands.ChannelFacts{}, true
	}
	// A DM has no name, and conversations.info answers channel_not_found for
	// one unless the app holds im:read — so it is labelled without asking.
	if strings.HasPrefix(id, "D") {
		return commands.ChannelFacts{Label: "Direct message"}, true
	}
	out, err := p.channels.Get(ctx, id)
	return out, err == nil
}

const channelUnanswered = "Slack would not answer for this channel."

// channelNameReason turns a conversations.info failure into the sentence that
// tells someone what to do about it.
func (p *ProfileEnricher) channelNameReason(id string, err error) string {
	switch msg := err.Error(); {
	case strings.Contains(msg, "missing_scope"):
		// One setup fact, not one per channel: log it once, with the fix.
		if p.scopeWarned.CompareAndSwap(false, true) {
			contextLogger.Warn("channel names unavailable: the Slack app needs the channels:read scope, and groups:read for private channels; " +
				"profiles show channel ids until it is added and the app reinstalled")
		}
		return "The Slack app is missing the channels:read scope (groups:read for private channels)."
	case strings.Contains(msg, "channel_not_found"), strings.Contains(msg, "not_in_channel"):
		return "The bot cannot see this channel — it is probably private and the bot is not a member."
	case strings.Contains(msg, "is_archived"):
		return "This channel is archived."
	default:
		contextLogger.Warn("a Slack channel could not be read", logs.ChannelAttr(id), logs.ErrAttr(err))
		return channelUnanswered
	}
}

var profileSubjects = map[string]string{
	commands.AboutPerson:       planner.AboutPerson,
	commands.AboutChannel:      planner.AboutChannel,
	commands.AboutOrganization: planner.AboutOrganization,
}

func (p *ProfileEnricher) Summarize(ctx context.Context, from commands.SummaryInput) (string, error) {
	subject, known := profileSubjects[from.About]
	if !known {
		return "", fmt.Errorf("no profile is written about %q", from.About)
	}
	in := planner.ProfileInput{About: subject, Current: from.Current, Turns: make([]planner.Turn, len(from.Turns))}
	for i, t := range from.Turns {
		in.Turns[i] = planner.Turn{At: t.At, Question: t.Question}
	}
	for _, f := range from.Facts {
		in.Background = append(in.Background, planner.Block{Name: f.Name, Text: f.Text})
	}
	prose, _, err := p.planner.Profile(ctx, in)
	switch {
	case errors.Is(err, planner.ErrDisabled):
		return "", commands.ErrNoSummarizer
	case errors.Is(err, planner.ErrBusy), errors.Is(err, planner.ErrDown):
		return "", fmt.Errorf("%w: %v", commands.ErrSummarizerBusy, err)
	}
	return prose, err
}
