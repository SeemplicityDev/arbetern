package sessions

import (
	"context"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/access"
)

// Visibility answers what decides who may see a session; *access.Engine is one.
type Visibility interface {
	Grant(ctx context.Context, p access.Principal) access.Grant
	HasRole(ctx context.Context, p access.Principal, role string) bool
	InAudience(ctx context.Context, p access.Principal, audience []string) bool
	InChannel(ctx context.Context, p access.Principal, channel string) bool
}

// Standing is what a principal may do in a session.
type Standing struct {
	See    bool
	Role   string
	MayAsk bool
	// Whole is set for the opener and for state viewers, who see what the session was told about its opener.
	Whole bool
	// Missing is what the principal's access lacks for the role the share list gives them.
	Missing access.Grant
}

// Lacking lists what have does not cover of what a session used: watching takes read on all of it, asking takes all of it.
func Lacking(have, used access.Grant, watching bool) access.Grant {
	var out access.Grant
	if !watching {
		for _, i := range used.Write {
			if !have.Allows(i, access.Write) {
				out.Write = append(out.Write, i)
			}
		}
	}
	for _, i := range append(slices.Clone(used.Read), used.Write...) {
		if !have.Allows(i, access.Read) && !slices.Contains(out.Read, i) && !slices.Contains(out.Write, i) {
			out.Read = append(out.Read, i)
		}
	}
	slices.Sort(out.Read)
	slices.Sort(out.Write)
	return out
}

// SharedAs is the role a share list gives the principal, "" when it gives none.
func SharedAs(ctx context.Context, v Visibility, p access.Principal, share []ShareEntry) string {
	if len(share) == 0 || p.Kind != access.Person {
		return ""
	}
	return ShareRole(share, func(subject string) bool { return v.InAudience(ctx, p, []string{subject}) })
}

// StandingOf decides what the principal may do in the session, for the console and for a session that reads another.
func StandingOf(ctx context.Context, v Visibility, p access.Principal, s *Session) Standing {
	if s.Opener.ID == p.ID {
		return Standing{See: true, Whole: true, Role: RoleOpener, MayAsk: s.Kind == KindConsole}
	}
	observer := v.HasRole(ctx, p, access.RoleStateViewer)
	if s.Kind == KindConsole {
		return sharedStanding(ctx, v, p, s, observer)
	}
	if observer {
		return Standing{See: true, Whole: true}
	}
	if len(s.Viewers) > 0 && !v.InAudience(ctx, p, s.Viewers) || !v.Grant(ctx, p).Covers(s.Used) {
		return Standing{}
	}
	switch s.Kind {
	case KindThread:
		return Standing{See: !s.direct() && v.InChannel(ctx, p, s.Channel)}
	case KindWorkflow, KindDashboard, KindProject:
		return Standing{See: true}
	}
	return Standing{}
}

func (s *Session) direct() bool { return strings.HasPrefix(s.Channel, "D") }

func (s *Session) openToAll() bool {
	switch s.Kind {
	case KindWorkflow, KindDashboard, KindProject:
		return len(s.Viewers) == 0
	}
	return false
}

func (s *Session) openToOne() bool {
	return s.Kind == KindConsole && len(s.Share) == 0 || s.Kind == KindThread && s.direct()
}

// Its opener may show others what only they could open, unless it holds somebody else's private session.
func (s *Session) belongsTo(p access.Principal) bool {
	return s.Opener.ID == p.ID && (s.Kind == KindConsole || s.direct()) && !s.NoShare
}

// Within reports whether nobody but someone who may open other is shown the session; it leaves what other has used to DrawOn.
func (s *Session) Within(other *Session) bool {
	return other.openToAll() || s.openToOne() || s.Kind == KindThread && other.Kind == KindThread && s.Channel == other.Channel
}

func sharedStanding(ctx context.Context, v Visibility, p access.Principal, s *Session, observer bool) Standing {
	st := Standing{See: observer, Whole: observer}
	role := SharedAs(ctx, v, p, s.Share)
	if role == "" {
		return st
	}
	have := v.Grant(ctx, p)
	if m := Lacking(have, s.Used, true); !m.Empty() {
		st.Missing = m
		return st
	}
	st.See, st.Role = true, RoleViewer
	if role == RoleCollaborator {
		if st.Missing = Lacking(have, s.Used, false); st.Missing.Empty() {
			st.Role, st.MayAsk = RoleCollaborator, true
		}
	}
	return st
}
