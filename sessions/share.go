package sessions

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Roles in a shared console session.
const (
	RoleOpener       = "opener"
	RoleCollaborator = "collaborator"
	RoleViewer       = "viewer"
)

// MaxShare is the most entries a share list holds.
const MaxShare = 20

const maxShareLabel = 80

var (
	ErrNotConsole = errors.New("only console sessions can be shared")
	ErrShare      = errors.New("invalid share list")
	// ErrNoShare refuses to share a session that was shown a private one of somebody else.
	ErrNoShare = errors.New("the session has read somebody else's private one")
)

var shareSubjectRe = regexp.MustCompile(`^(?:user|group):[A-Z0-9]{2,24}$`)

// ShareEntry gives one person or Slack user group a role in a session.
type ShareEntry struct {
	Subject string    `json:"subject"`
	Role    string    `json:"role"`
	Label   string    `json:"label,omitempty"`
	AddedBy string    `json:"added_by,omitempty"`
	AddedAt time.Time `json:"added_at,omitzero"`
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// NormalizeShare validates a share list and puts it in a stable order; a subject listed twice keeps its last entry.
func NormalizeShare(in []ShareEntry) ([]ShareEntry, error) {
	bySubject := map[string]ShareEntry{}
	for _, e := range in {
		e.Subject = strings.TrimSpace(e.Subject)
		switch {
		case !shareSubjectRe.MatchString(e.Subject):
			return nil, fmt.Errorf("%w: %q is not a user: or group: subject", ErrShare, e.Subject)
		case e.Role != RoleCollaborator && e.Role != RoleViewer:
			return nil, fmt.Errorf("%w: %s: the role must be %s or %s", ErrShare, e.Subject, RoleCollaborator, RoleViewer)
		}
		e.Label = clipRunes(strings.Join(strings.Fields(e.Label), " "), maxShareLabel)
		bySubject[e.Subject] = e
	}
	if len(bySubject) > MaxShare {
		return nil, fmt.Errorf("%w: at most %d entries, got %d", ErrShare, MaxShare, len(bySubject))
	}
	out := make([]ShareEntry, 0, len(bySubject))
	for _, e := range bySubject {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b ShareEntry) int {
		if c := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); c != 0 {
			return c
		}
		return strings.Compare(a.Subject, b.Subject)
	})
	return out, nil
}

// ShareRole is the strongest role among the entries whose subject holds reports true, "" when none does.
func ShareRole(share []ShareEntry, holds func(subject string) bool) string {
	role := ""
	for _, e := range share {
		if e.Role == RoleViewer && role != "" {
			continue
		}
		if !holds(e.Subject) {
			continue
		}
		if role = e.Role; role == RoleCollaborator {
			break
		}
	}
	return role
}

func sameShare(a, b []ShareEntry) bool {
	return slices.EqualFunc(a, b, func(x, y ShareEntry) bool {
		return x.Subject == y.Subject && x.Role == y.Role && x.Label == y.Label && x.AddedBy == y.AddedBy && x.AddedAt.Equal(y.AddedAt)
	})
}

// SetShare replaces the share list of a console session that still takes prompts.
func (c *Controller) SetShare(ctx context.Context, id string, share []ShareEntry) (*Session, error) {
	next, err := NormalizeShare(share)
	if err != nil {
		return nil, err
	}
	now := c.now().UTC().Truncate(time.Second)
	var refused error
	changed := false
	s, err := c.update(ctx, id, func(s *Session) bool {
		refused, changed = nil, false
		switch {
		case s.Kind != KindConsole:
			refused = ErrNotConsole
		case !s.accepting():
			refused = ErrClosed
		case s.NoShare && len(next) > 0:
			refused = ErrNoShare
		}
		if refused != nil {
			return false
		}
		merged := slices.Clone(next)
		for i, e := range merged {
			if j := slices.IndexFunc(s.Share, func(old ShareEntry) bool { return old.Subject == e.Subject }); j >= 0 {
				merged[i].AddedBy, merged[i].AddedAt = s.Share[j].AddedBy, s.Share[j].AddedAt
			} else if e.AddedAt.IsZero() {
				merged[i].AddedAt = now
			}
		}
		if sameShare(merged, s.Share) {
			return false
		}
		s.Share, changed = merged, true
		return true
	})
	switch {
	case err != nil:
		return nil, err
	case refused != nil:
		return nil, refused
	}
	if changed {
		c.indexOpen(ctx, s)
		c.wake(id)
	}
	return s, nil
}

// Withdraw removes a prompt that is still waiting for its turn; by must have written it unless any is set.
func (c *Controller) Withdraw(ctx context.Context, id, key, by string, any bool) (bool, error) {
	removed := false
	_, err := c.update(ctx, id, func(s *Session) bool {
		removed = false
		i := slices.IndexFunc(s.Pending, func(p Prompt) bool { return p.Key == key })
		if i < 0 || (!any && s.Pending[i].Speaker.ID != by) {
			return false
		}
		s.Pending = slices.Delete(s.Pending, i, i+1)
		s.remember(key)
		removed = true
		return true
	})
	if err != nil {
		return false, err
	}
	if removed {
		c.wake(id)
	}
	return removed, nil
}

// Changed returns a channel that is closed at the session's next change on this replica.
func (c *Controller) Changed(id string) <-chan struct{} { return c.waiter(id) }
