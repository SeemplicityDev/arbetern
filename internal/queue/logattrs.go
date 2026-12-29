package queue

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var logger = logs.For("queue")

func topicAttr(name string) slog.Attr { return slog.String("topic", name) }

func queueTaskAttr(id string) slog.Attr { return slog.String("queue_task", id) }
