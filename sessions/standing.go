package sessions

import (
	"context"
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

// Missing is what have lacks for anybody but the opener: read on all the session has used to watch it, the same access to send it requests.
func (s *Session) Missing(have access.Grant, watching bool) access.Grant {
	used := s.Used
	if watching {
		used = used.ReadOnly()
	}
	// What it was shown takes all that opening those sessions does, also to watch.
	return have.Lacks(used.Plus(s.Shown))
}

// Admits reports whether somebody with the access may send the session requests, as far as access decides it.
func (s *Session) Admits(p access.Principal, have access.Grant) bool {
	return s.Opener.ID == p.ID || s.Missing(have, false).Empty()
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
	if len(s.Viewers) > 0 && !v.InAudience(ctx, p, s.Viewers) || !s.Missing(v.Grant(ctx, p), false).Empty() {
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

// Binds reports whether the session cannot be shared any more once it was shown other: a private one that is not its opener's own.
func (s *Session) Binds(other *Session) bool {
	own := other.Opener.ID == s.Opener.ID && (other.Kind == KindConsole || other.direct()) && !other.NoShare
	return !own && !other.openToAll()
}

// Within reports whether nobody but someone who may open other is shown the session; it leaves what other has used to DrawOn.
func (s *Session) Within(other *Session) bool {
	return s.ID == other.ID || other.openToAll() || s.openToOne() || s.Kind == KindThread && other.Kind == KindThread && s.Channel == other.Channel
}

func sharedStanding(ctx context.Context, v Visibility, p access.Principal, s *Session, observer bool) Standing {
	st := Standing{See: observer, Whole: observer}
	role := SharedAs(ctx, v, p, s.Share)
	if role == "" {
		return st
	}
	have := v.Grant(ctx, p)
	if m := s.Missing(have, true); !m.Empty() {
		st.Missing = m
		return st
	}
	st.See, st.Role = true, RoleViewer
	if role == RoleCollaborator {
		if st.Missing = s.Missing(have, false); st.Missing.Empty() {
			st.Role, st.MayAsk = RoleCollaborator, true
		}
	}
	return st
}
