package commands

import (
	"context"
	"encoding/json"
	"io"

	slacklib "github.com/slack-go/slack"

	"github.com/justmike1/arbetern/metrics"
)

// PerfRecorder receives the timing of each tool call, for the performance series. Implemented by *metrics.Store.
type PerfRecorder interface {
	RecordTool(metrics.ToolRun)
}

// SlackClient is what the tools call on Slack.
type SlackClient interface {
	FetchChannelHistory(channelID string, limit int) ([]slacklib.Message, error)
	FetchChannelHistoryWindow(channelID, oldest, latest string, limit int) ([]slacklib.Message, error)
	FetchThreadReplies(channelID, threadTS string, limit int) ([]slacklib.Message, error)
	PostMessageFooter(channelID, threadTS, text, footer string) (string, error)
	PostMessageBlocks(channelID, threadTS, text string, blocks []json.RawMessage, footer string) (string, error)
	GetPermalink(channelID, messageTS string) (string, error)
	GetUserInfo(userID string) (*slacklib.User, error)
	GetUserByEmail(email string) (*slacklib.User, error)
	GetUserByName(name string) (*slacklib.User, bool, error)
	UploadFileSnippet(channelID, threadTS, filename, title, content, filetype, comment string) (string, error)
	UploadFile(ctx context.Context, channelID, threadTS, filename string, size int64, body io.Reader, comment string) (string, error)
}

// OAuthClient is implemented by any integration client that uses OAuth and
// may need a background retry before it becomes usable.
type OAuthClient interface {
	// Ready reports whether the client has successfully completed its OAuth
	// handshake and is ready to serve requests.
	Ready() bool
}
