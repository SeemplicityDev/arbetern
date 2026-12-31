package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/slack-go/slack"

	"github.com/justmike1/arbetern/internal/ttlcache"
)

// Response body size limit for reading error bodies.
const maxErrorResponseBody = 1 << 20 // 1 MB

type Client struct {
	api    *slack.Client
	token  string
	apiURL string
	people *ttlcache.Cache[map[string][]*slack.User] // by lowercased name
	// workspace is the address links to messages start with.
	workspace *ttlcache.Cache[string]
	// conversations are the ids Slack gave for messages addressed to a person or to a channel's name.
	conversations sync.Map
}

const (
	peopleMaxAge       = time.Hour
	peopleRefreshAfter = 15 * time.Minute
	peopleFetchBudget  = 2 * time.Minute
	workspaceMaxAge    = 24 * time.Hour
)

var (
	userIDRe         = regexp.MustCompile(`^[UW][A-Z0-9]{6,}$`)
	conversationIDRe = regexp.MustCompile(`^[CDG][A-Z0-9]{2,}$`)
)

// IsUserID reports whether id has the shape of a Slack member id.
func IsUserID(id string) bool { return userIDRe.MatchString(id) }

// DisplayName returns a user's real name, or the profile's real or display name when it is blank.
func DisplayName(u *slack.User) string {
	if u == nil {
		return ""
	}
	for _, name := range []string{u.RealName, u.Profile.RealName, u.Profile.DisplayName} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return ""
}

// NewClient talks to Slack's own API unless apiURL names another endpoint.
func NewClient(botToken, apiURL string) *Client {
	apiURL = APIURL(apiURL)
	c := &Client{api: slack.New(botToken, slack.OptionHTTPClient(outboundClient), slack.OptionAPIURL(apiURL)), token: botToken, apiURL: apiURL}
	c.people = ttlcache.New(peopleMaxAge, c.fetchPeople, ttlcache.RefreshAfter(peopleRefreshAfter))
	c.workspace = ttlcache.New(workspaceMaxAge, c.fetchWorkspace)
	return c
}

// APIURL returns the endpoint the clients call, ending in a slash: Slack's own for an empty override.
func APIURL(override string) string {
	if override == "" {
		return slack.APIURL
	}
	return strings.TrimRight(override, "/") + "/"
}

// outboundClient carries every Slack call, both the ones slack-go makes and the
// raw ones (file uploads, response_url posts). Neither slack-go's default nor
// http.DefaultClient sets a timeout, and a channel-history fetch runs inline
// before a turn's first model call, so a stalled Slack edge would pin the
// goroutine — and the answer — indefinitely.
var outboundClient = &http.Client{Timeout: 30 * time.Second}

var fileClient = &http.Client{Timeout: 10 * time.Minute}

func (c *Client) FetchChannelHistory(channelID string, limit int) ([]slack.Message, error) {
	params := &slack.GetConversationHistoryParameters{
		ChannelID: channelID,
		Limit:     limit,
	}

	resp, err := c.api.GetConversationHistory(params)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch channel history: %w", err)
	}

	return resp.Messages, nil
}

// FetchChannelHistoryWindow returns up to `limit` messages posted after the
// `oldest` Slack timestamp (exclusive). Pass an empty string or "0" for
// `oldest` to return the most recent `limit` messages regardless of age.
// Slack returns messages newest-first.
func (c *Client) FetchChannelHistoryWindow(channelID, oldest, latest string, limit int) ([]slack.Message, error) {
	params := &slack.GetConversationHistoryParameters{
		ChannelID: channelID,
		Limit:     limit,
		Oldest:    oldest,
		Latest:    latest,
	}

	resp, err := c.api.GetConversationHistory(params)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch channel history window: %w", err)
	}

	return resp.Messages, nil
}

const historyPage = 200

// ChannelMessages returns up to limit messages posted at the top of a channel after the oldest ts, newest first.
func (c *Client) ChannelMessages(ctx context.Context, channelID, oldest string, limit int) ([]slack.Message, error) {
	var out []slack.Message
	cursor := ""
	for len(out) < limit {
		resp, err := c.api.GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{
			ChannelID: channelID, Oldest: oldest, Limit: min(historyPage, limit-len(out)), Cursor: cursor,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to fetch channel history: %w", err)
		}
		out = append(out, resp.Messages...)
		if !resp.HasMore || resp.ResponseMetaData.NextCursor == "" {
			break
		}
		cursor = resp.ResponseMetaData.NextCursor
	}
	return out, nil
}

func (c *Client) PostMessage(channelID, text string) (string, error) {
	_, ts, err := c.api.PostMessage(channelID,
		slack.MsgOptionText(text, false),
		slack.MsgOptionDisableLinkUnfurl(),
		slack.MsgOptionDisableMediaUnfurl(),
	)
	if err != nil {
		return "", fmt.Errorf("failed to post message: %w", err)
	}
	return ts, nil
}

// PostMessageInThread posts to channelID as a threaded reply under threadTS
// and returns the new message's ts. When threadTS is empty, behaves like
// PostMessage (posts as a top-level message).
func (c *Client) PostMessageInThread(channelID, threadTS, text string) (string, error) {
	return c.reply(channelID, threadTS, text)
}

// PostMessageFooter posts a message, threaded when threadTS is set, with footer as a line of secondary text under it; an empty footer adds none.
func (c *Client) PostMessageFooter(channelID, threadTS, text, footer string) (string, error) {
	return c.reply(channelID, threadTS, text, footerOptions(footer)...)
}

func footerOptions(footer string) []slack.MsgOption {
	if strings.TrimSpace(footer) == "" {
		return nil
	}
	note := slack.NewContextBlock("", slack.NewTextBlockObject(slack.MarkdownType, footer, false, false))
	return []slack.MsgOption{slack.MsgOptionAttachments(slack.Attachment{Blocks: slack.Blocks{BlockSet: []slack.Block{note}}})}
}

func (c *Client) reply(channelID, threadTS, text string, extra ...slack.MsgOption) (string, error) {
	opts := append([]slack.MsgOption{
		slack.MsgOptionText(text, false),
		slack.MsgOptionDisableLinkUnfurl(),
		slack.MsgOptionDisableMediaUnfurl(),
	}, extra...)
	if strings.TrimSpace(threadTS) != "" {
		opts = append(opts, slack.MsgOptionTS(threadTS))
	}
	ts, err := c.post(channelID, opts)
	if err != nil {
		return "", fmt.Errorf("failed to post message: %w", err)
	}
	return ts, nil
}

func (c *Client) post(channel string, opts []slack.MsgOption) (string, error) {
	id, ts, err := c.api.PostMessage(channel, opts...)
	if err == nil && id != "" && id != channel {
		c.conversations.Store(channel, id)
	}
	return ts, err
}

// ConversationOf is the id of the conversation messages to channel go to; a person or a channel's name leads to one only once something was posted there.
func (c *Client) ConversationOf(channel string) (id string, known bool) {
	if v, ok := c.conversations.Load(channel); ok {
		return v.(string), true
	}
	return channel, conversationIDRe.MatchString(channel)
}

// UpdateMessage replaces the text of an existing message.
func (c *Client) UpdateMessage(channelID, ts, text string) error {
	_, _, _, err := c.api.UpdateMessage(channelID, ts, slack.MsgOptionText(text, false))
	if err != nil {
		return fmt.Errorf("failed to update message: %w", err)
	}
	return nil
}

// UpdateMessageBlocks replaces the text and the blocks of an existing message; no blocks clears them.
func (c *Client) UpdateMessageBlocks(channelID, ts, text string, blocks []json.RawMessage) error {
	set := make([]slack.Block, len(blocks))
	for i, b := range blocks {
		set[i] = rawBlock(b)
	}
	if _, _, _, err := c.api.UpdateMessage(channelID, ts, slack.MsgOptionText(text, false), slack.MsgOptionBlocks(set...)); err != nil {
		return fmt.Errorf("failed to update message: %w", err)
	}
	return nil
}

// AddReaction adds an emoji reaction to a message; one that is already there is not an error.
func (c *Client) AddReaction(channelID, ts, name string) error {
	err := c.api.AddReaction(name, slack.ItemRef{Channel: channelID, Timestamp: ts})
	var apiErr slack.SlackErrorResponse
	if err != nil && (!errors.As(err, &apiErr) || apiErr.Err != "already_reacted") {
		return fmt.Errorf("failed to add reaction: %w", err)
	}
	return nil
}

// IsChannelMember reports whether the user is a member of the conversation.
func (c *Client) IsChannelMember(ctx context.Context, channelID, userID string) (bool, error) {
	cursor := ""
	for {
		members, next, err := c.api.GetUsersInConversationContext(ctx, &slack.GetUsersInConversationParameters{ChannelID: channelID, Cursor: cursor, Limit: 1000})
		if err != nil {
			return false, fmt.Errorf("failed to list members of %s: %w", channelID, err)
		}
		if slices.Contains(members, userID) {
			return true, nil
		}
		if next == "" {
			return false, nil
		}
		cursor = next
	}
}

// DeleteMessage removes a message the bot posted.
func (c *Client) DeleteMessage(channelID, ts string) error {
	if _, _, err := c.api.DeleteMessage(channelID, ts); err != nil {
		return fmt.Errorf("failed to delete message: %w", err)
	}
	return nil
}

// PostBlocks posts a Block Kit message with a fallback text string (shown by
// clients that can't render blocks, e.g. mobile notifications). Returns the
// message ts on success. Blocks must be built by the caller using
// github.com/slack-go/slack.Block implementations.
func (c *Client) PostBlocks(channelID, fallback string, blocks []slack.Block) (string, error) {
	_, ts, err := c.api.PostMessage(channelID,
		slack.MsgOptionText(fallback, false),
		slack.MsgOptionBlocks(blocks...),
		slack.MsgOptionDisableLinkUnfurl(),
		slack.MsgOptionDisableMediaUnfurl(),
	)
	if err != nil {
		return "", fmt.Errorf("failed to post blocks: %w", err)
	}
	return ts, nil
}

// PostThreadBlocks posts a Block Kit message as a reply in an existing thread.
func (c *Client) PostThreadBlocks(channelID, threadTS, fallback string, blocks []slack.Block) error {
	_, _, err := c.api.PostMessage(channelID,
		slack.MsgOptionText(fallback, false),
		slack.MsgOptionBlocks(blocks...),
		slack.MsgOptionTS(threadTS),
		slack.MsgOptionDisableLinkUnfurl(),
		slack.MsgOptionDisableMediaUnfurl(),
	)
	if err != nil {
		return fmt.Errorf("failed to post thread blocks: %w", err)
	}
	return nil
}

// ErrBlocksRejected marks a post Slack refused because of its blocks; nothing was posted.
var ErrBlocksRejected = errors.New("slack rejected the blocks")

var blockErrorCodes = map[string]bool{"invalid_blocks": true, "invalid_blocks_format": true, "msg_blocks_too_long": true}

// PostMessageBlocks posts blocks exactly as given, with text as the notification fallback and footer, when set, as a line of secondary text under them.
func (c *Client) PostMessageBlocks(channelID, threadTS, text string, blocks []json.RawMessage, footer string) (string, error) {
	set := make([]slack.Block, len(blocks))
	for i, b := range blocks {
		set[i] = rawBlock(b)
	}
	opts := append([]slack.MsgOption{
		slack.MsgOptionText(text, false),
		slack.MsgOptionBlocks(set...),
		slack.MsgOptionDisableLinkUnfurl(),
		slack.MsgOptionDisableMediaUnfurl(),
	}, footerOptions(footer)...)
	if strings.TrimSpace(threadTS) != "" {
		opts = append(opts, slack.MsgOptionTS(threadTS))
	}
	ts, err := c.post(channelID, opts)
	var apiErr slack.SlackErrorResponse
	switch {
	case err == nil:
		return ts, nil
	case errors.As(err, &apiErr) && blockErrorCodes[apiErr.Err]:
		return "", fmt.Errorf("%w: %s", ErrBlocksRejected, describeAPIError(apiErr))
	default:
		return "", fmt.Errorf("failed to post message: %w", err)
	}
}

type rawBlock json.RawMessage

func (b rawBlock) BlockType() slack.MessageBlockType { return "" }
func (b rawBlock) ID() string                        { return "" }
func (b rawBlock) MarshalJSON() ([]byte, error)      { return b, nil }

func describeAPIError(e slack.SlackErrorResponse) string {
	var details []string
	for _, d := range e.Errors {
		if d.Message != nil {
			details = append(details, *d.Message)
		}
	}
	if len(details) == 0 {
		details = e.ResponseMetadata.Messages
	}
	if len(details) == 0 {
		return e.Err
	}
	return e.Err + ": " + strings.Join(details, "; ")
}

const (
	threadPage     = 200
	maxThreadPages = 10
)

// FetchThreadReplies returns a thread's first message and its newest replies, at most limit messages, oldest first.
func (c *Client) FetchThreadReplies(channelID, threadTS string, limit int) ([]slack.Message, error) {
	if limit <= 0 {
		limit = threadPage
	}
	var root *slack.Message
	var tail []slack.Message
	cursor := ""
	for page := 0; page < maxThreadPages; page++ {
		msgs, more, next, err := c.api.GetConversationReplies(&slack.GetConversationRepliesParameters{
			ChannelID: channelID,
			Timestamp: threadTS,
			Limit:     threadPage,
			Cursor:    cursor,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to fetch thread replies: %w", err)
		}
		for _, m := range msgs {
			if m.Timestamp == threadTS {
				if root == nil {
					root = &m
				}
				continue
			}
			tail = append(tail, m)
		}
		if len(tail) > limit {
			tail = slices.Clone(tail[len(tail)-limit:])
		}
		if !more || next == "" {
			break
		}
		cursor = next
	}
	keep := limit
	var out []slack.Message
	if root != nil {
		out = append(out, *root)
		keep--
	}
	if len(tail) > keep {
		tail = tail[len(tail)-keep:]
	}
	return append(out, tail...), nil
}

func (c *Client) PostEphemeral(channelID, userID, text string) error {
	_, err := c.api.PostEphemeral(channelID, userID,
		slack.MsgOptionText(text, false),
		slack.MsgOptionDisableLinkUnfurl(),
		slack.MsgOptionDisableMediaUnfurl(),
	)
	if err != nil {
		return fmt.Errorf("failed to post ephemeral message: %w", err)
	}
	return nil
}

// GetPermalink returns the permanent URL for a specific message in a channel.
func (c *Client) GetPermalink(channelID, messageTS string) (string, error) {
	permalink, err := c.api.GetPermalink(&slack.PermalinkParameters{
		Channel: channelID,
		Ts:      messageTS,
	})
	if err != nil {
		return "", fmt.Errorf("failed to get permalink: %w", err)
	}
	return permalink, nil
}

var lookupAnswers = map[string]bool{
	"user_not_found": true, "user_not_visible": true, "users_not_found": true,
	"channel_not_found": true, "not_in_channel": true, "is_archived": true, "missing_scope": true,
}

// IsAnswer reports whether err is Slack's final answer about an id, such as channel_not_found.
func IsAnswer(err error) bool {
	var apiErr slack.SlackErrorResponse
	return errors.As(err, &apiErr) && lookupAnswers[apiErr.Err]
}

// GetUserInfo returns profile information for a Slack user by their user ID.
func (c *Client) GetUserInfo(userID string) (*slack.User, error) {
	user, err := c.api.GetUserInfo(userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get user info: %w", err)
	}
	return user, nil
}

// Channel is what Slack says about a conversation: its name without the leading #, and whether every member of the workspace can read it.
type Channel struct {
	Name   string
	Public bool
}

// GetChannel reads a conversation. It needs a conversations read scope for the channel's type; a DM has no name.
func (c *Client) GetChannel(channelID string) (Channel, error) {
	ch, err := c.api.GetConversationInfo(&slack.GetConversationInfoInput{ChannelID: channelID})
	if err != nil {
		return Channel{}, fmt.Errorf("failed to get channel info: %w", err)
	}
	if ch == nil {
		return Channel{}, nil
	}
	return Channel{Name: ch.Name, Public: ch.IsChannel && !ch.IsPrivate && !ch.IsIM && !ch.IsMpIM}, nil
}

// GetUserByEmail looks up a Slack user by their email address.
// Requires the users:read.email scope on the bot token.
func (c *Client) GetUserByEmail(email string) (*slack.User, error) {
	user, err := c.api.GetUserByEmail(email)
	if err != nil {
		// Do not embed the raw email in the wrapped error: it is sensitive
		// (CWE-312) and propagates into caller logs. The underlying Slack API
		// reason (e.g. "users_not_found") is preserved via %w, and callers
		// already hold the email for redacted logging.
		return nil, fmt.Errorf("failed to look up user by email: %w", err)
	}
	return user, nil
}

// GetUserByName resolves a Slack user from a display/real name. It returns a
// match ONLY when exactly one non-deleted, non-bot user goes by that name
// (case-insensitive), as their real name, profile real name, or display name —
// so an ambiguous or absent name never resolves to the wrong person. matched
// reports whether a unique match was found; err is reserved for transport/API
// failures. This is a fallback for when a more reliable key (email) is
// unavailable, e.g. because the source system hides the user's email for privacy.
func (c *Client) GetUserByName(name string) (user *slack.User, matched bool, err error) {
	target := personName(name)
	if target == "" {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), peopleFetchBudget)
	defer cancel()
	people, err := c.people.Get(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("failed to list users: %w", err)
	}
	if found := people[target]; len(found) == 1 {
		return found[0], true, nil
	}
	return nil, false, nil
}

func personName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (c *Client) fetchPeople(ctx context.Context) (map[string][]*slack.User, error) {
	users, err := c.api.GetUsersContext(ctx)
	if err != nil {
		return nil, err
	}
	people := map[string][]*slack.User{}
	for i := range users {
		u := &users[i]
		if u.Deleted || u.IsBot {
			continue
		}
		person := &slack.User{ID: u.ID, RealName: u.RealName, Profile: slack.UserProfile{DisplayName: u.Profile.DisplayName}}
		for _, name := range []string{u.RealName, u.Profile.RealName, u.Profile.RealNameNormalized, u.Profile.DisplayName, u.Profile.DisplayNameNormalized} {
			if name = personName(name); name != "" && !slices.Contains(people[name], person) {
				people[name] = append(people[name], person)
			}
		}
	}
	return people, nil
}

// WorkspaceURL returns the Slack workspace URL (e.g. "https://myorg.slack.com/"), which MessageURL builds on.
func (c *Client) WorkspaceURL(ctx context.Context) (string, error) { return c.workspace.Get(ctx) }

func (c *Client) fetchWorkspace(ctx context.Context) (string, error) {
	resp, err := c.api.AuthTestContext(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to call auth.test: %w", err)
	}
	return resp.URL, nil
}

// Identify returns the bot's own user id and the id of the workspace it is installed in.
func (c *Client) Identify() (userID, teamID string, err error) {
	resp, err := c.api.AuthTest()
	if err != nil {
		return "", "", fmt.Errorf("failed to call auth.test: %w", err)
	}
	return resp.UserID, resp.TeamID, nil
}

// GetUserGroupMembers returns the list of user IDs in a Slack user group (subteam).
// Requires the usergroups:read scope on the bot token.
func (c *Client) GetUserGroupMembers(groupID string) ([]string, error) {
	members, err := c.api.GetUserGroupMembers(groupID)
	if err != nil {
		return nil, fmt.Errorf("failed to get members for user group %s: %w", groupID, err)
	}
	return members, nil
}

// GetBotScopes calls auth.test via a raw HTTP request and reads the
// x-oauth-scopes response header to determine the bot token's granted scopes.
func (c *Client) GetBotScopes() ([]string, error) {
	data := url.Values{"token": {c.token}}
	resp, err := outboundClient.PostForm(c.apiURL+"auth.test", data)
	if err != nil {
		return nil, fmt.Errorf("slack auth.test request failed: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	raw := resp.Header.Get("X-OAuth-Scopes")
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	scopes := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			scopes = append(scopes, s)
		}
	}
	return scopes, nil
}

// UploadFileSnippet uploads a text snippet as a Slack file using the
// files.getUploadURLExternal / files.completeUploadExternal flow.
// It posts the snippet into the given channel (and optionally a thread), with
// comment, when set, as the message beside it.
func (c *Client) UploadFileSnippet(channelID, threadTS, filename, title, content, filetype, comment string) (string, error) {
	ctx := context.Background()
	urlResp, err := c.api.GetUploadURLExternalContext(ctx, slack.GetUploadURLExternalParameters{
		FileName:    filename,
		FileSize:    len(content),
		SnippetType: filetype,
	})
	if err != nil {
		return "", fmt.Errorf("failed to get upload URL: %w", err)
	}

	// Upload the content with an explicit Content-Length. slack-go's
	// UploadToURL streams the body through an io.Pipe, which sends the request
	// with chunked transfer-encoding and no Content-Length; Slack's external
	// upload endpoint frequently stores a 0-byte file in that case ("empty
	// file" errors). Building the multipart body in a buffer lets net/http set
	// Content-Length, which makes the upload reliable.
	if err := c.uploadContentToURL(ctx, urlResp.UploadURL, filename, content); err != nil {
		return "", fmt.Errorf("failed to upload file content: %w", err)
	}
	return c.completeUpload(ctx, urlResp.FileID, title, channelID, threadTS, comment)
}

// UploadFile streams a file of size bytes into a channel, or into a thread when threadTS is set.
func (c *Client) UploadFile(ctx context.Context, channelID, threadTS, filename string, size int64, body io.Reader, comment string) (string, error) {
	urlResp, err := c.api.GetUploadURLExternalContext(ctx, slack.GetUploadURLExternalParameters{FileName: filename, FileSize: int(size)})
	if err != nil {
		return "", fmt.Errorf("failed to get upload URL: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlResp.UploadURL, io.NopCloser(body))
	if err != nil {
		return "", fmt.Errorf("failed to build upload request: %w", err)
	}
	// Slack's upload endpoint stores an empty file when the request does not say how long it is.
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := fileClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to upload file content: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorResponseBody))
		return "", fmt.Errorf("upload returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	return c.completeUpload(ctx, urlResp.FileID, filename, channelID, threadTS, comment)
}

func (c *Client) completeUpload(ctx context.Context, fileID, title, channelID, threadTS, comment string) (string, error) {
	completeParams := slack.CompleteUploadExternalParameters{
		Files:          []slack.FileSummary{{ID: fileID, Title: title}},
		Channel:        channelID,
		InitialComment: comment,
	}
	if threadTS != "" {
		completeParams.ThreadTimestamp = threadTS
	}
	resp, err := c.api.CompleteUploadExternalContext(ctx, completeParams)
	if err != nil {
		return "", fmt.Errorf("failed to complete file upload: %w", err)
	}
	if len(resp.Files) > 0 {
		return resp.Files[0].ID, nil
	}
	return fileID, nil
}

// uploadContentToURL POSTs content to a Slack external upload URL as a
// multipart/form-data body built in memory, so net/http can set an accurate
// Content-Length header. This avoids the chunked-transfer-encoding upload that
// slack-go's UploadToURL performs, which Slack's upload endpoint can store as a
// 0-byte file.
func (c *Client) uploadContentToURL(ctx context.Context, uploadURL, filename, content string) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return fmt.Errorf("failed to create multipart field: %w", err)
	}
	if _, err := io.Copy(fw, strings.NewReader(content)); err != nil {
		return fmt.Errorf("failed to write upload body: %w", err)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("failed to finalize upload body: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, &buf)
	if err != nil {
		return fmt.Errorf("failed to build upload request: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := outboundClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to upload file content: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorResponseBody))
		return fmt.Errorf("upload returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
