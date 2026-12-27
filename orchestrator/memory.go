package orchestrator

import (
	"context"
	"strings"

	"github.com/justmike1/arbetern/commands"
	"github.com/justmike1/arbetern/planner"
)

type personMemory struct{ store *commands.UserContextStore }

func (m personMemory) Recall(ctx context.Context, userID, question string) (string, []string) {
	got := m.store.Recall(ctx, userID, question, planner.MaxRecent)
	// The planner reads these as the person's earlier requests, one line each, so the answers stay out.
	var recent []string
	for _, t := range got.Turns {
		if q := strings.TrimSpace(t.Question); q != "" {
			recent = append(recent, q)
		}
	}
	return got.Profile, recent
}

func (m personMemory) Profile(ctx context.Context, userID string) string {
	return m.store.WrittenProfile(ctx, userID)
}

func (m personMemory) Remember(ctx context.Context, userID, channelID, question, answer string) {
	m.store.Append(ctx, userID, channelID, question, answer)
}
