package projects

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("projects")

func taskLogger(project, task string) *slog.Logger {
	return logger.With(logs.ProjectAttr(project), logs.TaskAttr(task))
}

func roundAttr(n int) slog.Attr { return slog.Int("round", n) }

func roundsAttr(n int) slog.Attr { return slog.Int("rounds", n) }

func headAttr(sha string) slog.Attr { return slog.String("head", sha) }

func mergeMethodAttr(method string) slog.Attr { return slog.String("merge_method", method) }

func loginAttr(login string) slog.Attr { return slog.String("github_login", login) }

func reminderAttr(n int) slog.Attr { return slog.Int("reminder", n) }

func turnsAttr(n int) slog.Attr { return slog.Int("turns", n) }

func behindAttr(commits int) slog.Attr { return slog.Int("commits_behind", commits) }

func repliesAttr(posted int) slog.Attr { return slog.Int("replies_posted", posted) }

func eventsAttr(n int) slog.Attr { return slog.Int("events", n) }

func groupsAttr(n int) slog.Attr { return slog.Int("groups", n) }

func dispatchedAttr(n int) slog.Attr { return slog.Int("dispatched", n) }

func retentionDaysAttr(days int) slog.Attr { return slog.Int("retention_days", days) }
