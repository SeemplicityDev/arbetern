package commands

import "github.com/justmike1/arbetern/integrations/slack"

// ContextReader is how far into what is remembered somebody may read: all of it, or what was asked in public channels and what is their own.
type ContextReader struct {
	Whole bool
	own   map[string]bool
}

// NewContextReader returns the reader who is remembered under the given Slack ids and email addresses.
func NewContextReader(whole bool, identities ...string) ContextReader {
	rd := ContextReader{Whole: whole, own: map[string]bool{}}
	for _, raw := range identities {
		if id := UserContextID(raw); id != "" {
			rd.own[id] = true
		}
	}
	return rd
}

// Owns reports whether the identity is the reader's own.
func (rd ContextReader) Owns(id string) bool { return rd.own[id] }

// Is reports whether the reader is p.
func (rd ContextReader) Is(p ContextPerson) bool {
	for _, id := range p.Identities {
		if rd.own[id] {
			return true
		}
	}
	return rd.own[p.ID]
}

// MayOpen reports whether the reader may read what was asked in the channel.
func (rd ContextReader) MayOpen(c ChannelFacts) bool { return rd.Whole || c.Public }

// Shown is the id the reader is told of someone by; a key made from an email address is kept to its owner and to whole readers.
func (rd ContextReader) Shown(id string) string {
	if rd.Whole || rd.own[id] || slack.IsUserID(id) {
		return id
	}
	return ""
}

// Turns returns the turns that may be read, each with the id its asker is shown by.
func (rd ContextReader) Turns(in []UserContextTurn, may func(UserContextTurn) bool) []UserContextTurn {
	out := make([]UserContextTurn, 0, len(in))
	for _, t := range in {
		if may(t) {
			t.Identity = rd.Shown(t.Identity)
			out = append(out, t)
		}
	}
	return out
}
