package gitopssync

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var statusLogger = logs.For("gitops")

func itemAttr(key string) slog.Attr { return slog.String("item", key) }

func duplicateAttr(path string) slog.Attr { return slog.String("duplicate", path) }

func candidatesAttr(keys []string) slog.Attr { return slog.Any("candidates", keys) }

func keptItemsAttr(keys []string) slog.Attr {
	if len(keys) == 0 {
		return slog.Attr{}
	}
	return slog.Any("kept_items", keys)
}

func missingItemsAttr(keys []string) slog.Attr { return slog.Any("missing_items", keys) }

func pruneAttr(on bool) slog.Attr { return slog.Bool("prune", on) }

func depthAttr(levels int) slog.Attr { return slog.Int("depth", levels) }

func createdAttr(n int) slog.Attr { return slog.Int("items_created", n) }

func updatedAttr(n int) slog.Attr { return slog.Int("items_updated", n) }

func unchangedAttr(n int) slog.Attr { return slog.Int("items_unchanged", n) }

func failedAttr(n int) slog.Attr { return slog.Int("items_failed", n) }

func prunedAttr(n int) slog.Attr { return slog.Int("items_pruned", n) }

func movedAttr(n int) slog.Attr { return slog.Int("items_moved", n) }

func warningsAttr(n int) slog.Attr { return slog.Int("items_with_warnings", n) }

func managedAttr(n int) slog.Attr { return slog.Int("items_managed", n) }
