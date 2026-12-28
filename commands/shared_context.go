package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/store"
)

const (
	sharedContextPrefix  = "context/"
	organizationKey      = sharedContextPrefix + "organization.json"
	channelContextPrefix = sharedContextPrefix + "channels/"

	directChannelPrefix = "D"
)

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

// PlaceCounts says where the turns were asked: in channels everyone can read, in other channels, in direct messages and in the console.
type PlaceCounts struct {
	Public  int `json:"public"`
	Private int `json:"private"`
	Direct  int `json:"direct"`
	Console int `json:"console"`
}

// OrganizationContext is the shared context of everything asked, with who asked and where. Its prose is written from the public channels only.
type OrganizationContext struct {
	SharedContext
	Places   PlaceCounts      `json:"places"`
	People   []ContextPerson  `json:"people"`
	Channels []ContextChannel `json:"channels"`
}

func (o *OrganizationContext) prose() prose { return o.proseAbout(AboutOrganization) }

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
		log.Printf("[user-context] shared context write %s: %v", key, err)
		return
	}
	w.holds[key] = content
	w.written[key] = true
}

// rebuildShared builds the context of the organization and of each channel from everyone's turns. It writes the counts first, so they show before any prose is asked for, and removes the channels nobody's turns name any more.
func (s *UserContextStore) rebuildShared(ctx context.Context, askers []asker) {
	e := s.enricher()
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
					p.facts = e.Channel(ctx, t.Channel)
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
			log.Printf("[user-context] shared context read %s: %v", key, err)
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
	switch was, _, err := store.GetJSON[OrganizationContext](ctx, s.b, organizationKey); {
	case err == nil:
		org.keepProse(&was.SharedContext)
		out.holds[organizationKey] = was.content()
	case !errors.Is(err, store.ErrNotFound):
		log.Printf("[user-context] shared context read %s: %v", organizationKey, err)
		return
	}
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
	if turns := summaryTurns(public); len(turns) > 0 && summaryDue(org) {
		summaries.write(ctx, s, org, turns)
	}
	for _, c := range channels {
		if ctx.Err() != nil {
			return
		}
		if turns := summaryTurns(c.Turns); len(turns) > 0 && summaryDue(c) {
			summaries.write(ctx, s, c, turns)
			out.put(ctx, channelContextKey(c.ID), c, c.content())
		}
	}
	putOrganization()

	removed := 0
	if objs, err := s.b.List(ctx, channelContextPrefix); err != nil {
		log.Printf("[user-context] shared context sweep list error: %v", err)
	} else {
		for _, o := range objs {
			if expected[o.Key] || !strings.HasSuffix(o.Key, ".json") {
				continue
			}
			if err := s.b.Delete(ctx, o.Key, ""); err != nil {
				log.Printf("[user-context] shared context delete %s: %v", o.Key, err)
				continue
			}
			removed++
		}
	}
	line := fmt.Sprintf("[user-context] shared context: %d person(s), %d channel(s), %d document(s) written, %d summarised (%d failed, %d waiting), %d stale removed",
		len(askers), len(channels), len(out.written), summaries.written, summaries.failed, summaries.waiting, removed)
	if summaries.busy {
		line += "; the summarizer was busy or away, so the rest wait for the next pass"
	}
	if summaries.firstFailure != nil {
		line += fmt.Sprintf("; first summary failure: %v", summaries.firstFailure)
	}
	log.Print(line)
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
