package commands

import (
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/justmike1/arbetern/integrations/aws"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) resolveUploadChannel(channelID, argChannelID string) string {
	if c := strings.TrimSpace(argChannelID); c != "" {
		return c
	}
	if c := strings.TrimSpace(channelID); c != "" {
		return c
	}
	return strings.TrimSpace(h.currentChannelID)
}

func (h *GeneralHandler) ownThread(channelID, threadTS string) bool {
	return h.currentThreadTS != "" && strings.TrimSpace(channelID) == h.currentChannelID && strings.TrimSpace(threadTS) == h.currentThreadTS
}

// The thread a session answers in is where it was asked, so a post or a file there needs no line saying so.
func (h *GeneralHandler) slackFooter(channelID, threadTS, userID string) string {
	if h.ownThread(channelID, threadTS) {
		return ""
	}
	return h.mark(userID).Slack()
}

func (h *GeneralHandler) recordPost(ctx context.Context, channelID, threadTS string) {
	if threadTS = strings.TrimSpace(threadTS); h.posts != nil && threadTS != "" {
		h.posts.RecordPost(ctx, strings.TrimSpace(channelID), threadTS)
	}
}

func (h *GeneralHandler) uploadComment(channelID, threadTS, userID string) string {
	if h.ownThread(channelID, threadTS) {
		return ""
	}
	return h.mark(userID).SlackText()
}

const (
	retryFiles   = "Call again with the same text and files: the message is not posted twice, and only the missing files are uploaded."
	noRetryFiles = "Do not post the message again."
)

func (h *GeneralHandler) slackFiles(ctx context.Context, userID, callChannel, channel, thread, retry string, files []SessionFile) string {
	if len(files) == 0 {
		return ""
	}
	channel, thread = strings.TrimSpace(channel), strings.TrimSpace(thread)
	own := h.source() == origin.Slack && channel != "" && channel == h.currentChannelID && thread == h.currentThreadTS
	sig := func(f SessionFile) string { return "file\x00" + channel + "\x00" + thread + "\x00" + f.Name }
	var there, missing, sent []SessionFile
	for _, f := range files {
		_, uploaded := h.postedTS(sig(f))
		if uploaded || own && f.Posted {
			there = append(there, f)
		} else {
			missing = append(missing, f)
		}
	}
	err := h.sendFiles(ctx, missing, func(out []httpx.File) error {
		for i, f := range out {
			id, err := h.slackClient.UploadFile(ctx, channel, thread, f.Name, f.Size, f.Body, "")
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
			h.notePosted(sig(missing[i]), id)
			sent = append(sent, missing[i])
		}
		return nil
	})
	var said string
	if len(sent) > 0 {
		callLogger(userID, callChannel).Info("uploaded files to Slack", postedToAttr(channel), logs.CountAttr(len(sent)), logs.BytesAttr(totalSize(sent)))
		said = " Attached: " + fileSummary(sent) + "."
	}
	if len(there) > 0 {
		said += " Already there, so not uploaded again: " + fileNames(there) + "."
	}
	if err != nil {
		callLogger(userID, callChannel).Warn("a file could not be uploaded to Slack", postedToAttr(channel), logs.ErrAttr(err))
		said += fmt.Sprintf(" The message is posted, but not uploaded: %s (%v). %s", fileNames(missing[len(sent):]), err, retry)
	}
	return said
}

func (h *GeneralHandler) resolveUploadThread(channelID, argThreadTS string) string {
	if t := strings.TrimSpace(argThreadTS); t != "" {
		return t
	}
	// The session's thread belongs to its own channel; a file sent elsewhere starts at the top.
	if channelID != strings.TrimSpace(h.currentChannelID) {
		return ""
	}
	return strings.TrimSpace(h.currentThreadTS)
}

// buildAggregateCSV assembles a single CSV from the named cached aggregate
// results. Columns: site,group_by,key,measure,count,p50,p95,p99 — one row per
// (site, group key) across every requested aggregate. Returns an error string
// (empty on success) and the CSV content.
func (h *GeneralHandler) buildAggregateCSV(ids []string) (string, string) {
	if len(ids) == 0 {
		return "Error: no aggregate_ids provided.", ""
	}
	var sb strings.Builder
	w := csv.NewWriter(&sb)
	_ = w.Write([]string{"site", "group_by", "key", "measure", "count", "p50", "p95", "p99"})
	rows := 0
	for _, id := range ids {
		id = strings.TrimSpace(id)
		cached, ok := h.lookupAggregate(id)
		if !ok {
			return fmt.Sprintf("Error: aggregate_id %q not found. Valid ids are the ones returned by datadog_logs_aggregate calls in this session.", id), ""
		}
		for _, res := range cached.results {
			for _, r := range res.Rows {
				_ = w.Write([]string{
					res.Site,
					res.GroupBy,
					r.Key,
					res.Measure,
					strconv.FormatFloat(r.Count, 'f', 0, 64),
					strconv.FormatFloat(r.P50, 'f', 3, 64),
					strconv.FormatFloat(r.P95, 'f', 3, 64),
					strconv.FormatFloat(r.P99, 'f', 3, 64),
				})
				rows++
			}
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return fmt.Sprintf("Error building CSV: %v", err), ""
	}
	if rows == 0 {
		return "Error: the named aggregate result(s) contained no rows.", ""
	}
	return "", sb.String()
}

func (h *GeneralHandler) slackTools() []llm.Tool {
	tools := []llm.Tool{
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolFetchChannelContext,
				Description: "Fetch recent messages from the current Slack channel for additional context about the ongoing conversation.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolReplyInThread,
				Description: "Post a message as a threaded reply to a specific Slack message. Use this when the user asks you to reply inside someone's thread or respond to a particular message. You need the thread_ts of the target message from the channel context. IMPORTANT: Messages marked [BOT] are this bot's own messages — never reply to those. Always use the thread_ts of the HUMAN user's message (e.g. the person mentioned by name like 'Alex', 'Sam', etc.).",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"thread_ts":{"type":"string","description":"The thread_ts timestamp of the target human user's message to reply to. MUST be from a non-[BOT] message. Get this from the channel context."},
						"text":{"type":"string","description":"The message text to post as a threaded reply. Supports Slack markdown formatting."},
						` + attachmentsParam("Each is uploaded into that thread, after the reply.") + `
					},
					"required":["thread_ts","text"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolPostSlackMessage,
				Description: "Post a message to a specific Slack channel by channel ID. Use this when the user gives you an explicit channel ID (e.g. 'C0123456789') and asks you to send a message there, OR in a scheduled workflow run, where there is no thread to answer in. If 'thread_ts' is set, the message is posted as a threaded reply under that parent message (use this to keep multi-part reports on the same thread — capture the ts returned by the first call and pass it as thread_ts on subsequent calls). Supports Slack markdown. For a table, write a fenced block opened with ```table and one row per line with cells separated by '|' (header row first); the tool pads the columns (first left-aligned, the rest right-aligned) and renders a normal code block, so never pad columns yourself. Messages longer than Slack's limit are split at line breaks into consecutive posts, closing and reopening code blocks at the cut. To use Slack Block Kit instead (e.g. a native table block), pass 'blocks': they are posted exactly as given as a single message, with no ```table rendering or splitting, and 'text' becomes the notification fallback. Returns the posted message ts on success (the first part's ts when split).",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"channel_id":{"type":"string","description":"Slack channel ID (e.g. 'C0123456789'). NOT a channel name."},
						"text":{"type":"string","description":"Message body. Supports Slack markdown formatting. When 'blocks' is set, this is only the notification and screen-reader fallback: one summary line."},
						"thread_ts":{"type":"string","description":"OPTIONAL. Parent message ts to reply under. Omit or leave empty to post as a new top-level channel message. Use the ts returned by a prior post_slack_message call to keep a multi-part report threaded together."},
						"blocks":{"type":"array","items":{"type":"object"},"description":"OPTIONAL. Slack Block Kit blocks, sent to Slack exactly as given as one message: at most 50 blocks, never split. A native table: {\"type\":\"table\",\"column_settings\":[{\"align\":\"left\"},{\"align\":\"right\"}],\"rows\":[[{\"type\":\"raw_text\",\"text\":\"Name\"},{\"type\":\"raw_text\",\"text\":\"Cost\"}],[{\"type\":\"raw_text\",\"text\":\"web\"},{\"type\":\"raw_text\",\"text\":\"$1.20\"}]]}, header row first, at most 100 rows of 20 cells and 10,000 characters across all cells. If Slack rejects the blocks, nothing is posted and Slack's error is returned: fix the blocks and call again."},
						` + attachmentsParam("Each is uploaded into the same channel after the message: into its thread when 'thread_ts' is set, otherwise as replies under it.") + `
					},
					"required":["channel_id","text"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSlackConversationsHistory,
				Description: "Read recent messages from a Slack channel by channel ID. Use this in scheduled workflows that need to react to messages posted in a specific channel (e.g. polling an alerts channel). Returns messages newest-first, each annotated with ts, thread_ts, sender, and whether it was posted by a bot. Pass 'oldest' to fetch only messages posted after a prior watermark ts — leave empty to fetch the most recent 'limit' messages regardless of age. Typical first-run usage: oldest='' and limit=1 to grab only the latest message; later runs: oldest=<previous-watermark-ts> and limit=20.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"channel_id":{"type":"string","description":"Slack channel ID (e.g. 'C0123456789'). NOT a channel name."},
						"oldest":{"type":"string","description":"Slack ts (e.g. '1776940344.123456') — only return messages strictly newer than this. Leave empty or omit to return the most recent 'limit' messages regardless of age."},
						"latest":{"type":"string","description":"Slack ts — only return messages strictly older than this. To read further back than one call returns, pass the ts of the oldest message the last call returned."},
						"limit":{"type":"integer","description":"Maximum number of messages to return (default 20, max 100)."}
					},
					"required":["channel_id"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSlackConversationsReplies,
				Description: "Read the replies in a Slack thread by channel ID and the parent message's ts. Use this in scheduled workflows to inspect a thread before acting on it — e.g. to dedupe (check whether an earlier run already replied to an alert with a tracking link or an ack) or to read follow-up context. Returns the parent message followed by its replies, oldest-first, each annotated with ts, thread_ts, sender, and whether it was posted by a bot. The 'thread_ts' is the ts of the parent (top-level) message; for a reply's ts use its 'thread_ts' field to address the parent thread.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"channel_id":{"type":"string","description":"Slack channel ID (e.g. 'C0123456789'). NOT a channel name."},
						"thread_ts":{"type":"string","description":"The ts of the thread's PARENT message (e.g. '1776940344.123456'). This is the top-level message whose replies you want."},
						"limit":{"type":"integer","description":"Maximum number of messages to return, including the parent (default 50, max 200)."}
					},
					"required":["channel_id","thread_ts"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolUploadSnippet,
				Description: "Upload a text file snippet to Slack. Use this instead of posting a long message when the content is large (e.g., full search results with file paths and code lines, log dumps, CSV data, large code blocks). The snippet appears as a collapsible file attachment in the channel/thread, keeping the conversation clean. PREFER this over reply_in_thread or plain messages whenever the output would exceed ~30 lines or ~2000 characters. Ideal for: org-wide search results, full file listings, detailed tables, log output, code dumps. IMPORTANT: you must supply the COMPLETE file body in the 'content' argument of THIS call — it is not generated or filled in for you. Do not call this tool with an empty or omitted 'content'.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"content":{"type":"string","description":"REQUIRED. The full text body of the file, inline as a string. This is the actual file contents (e.g. the entire CSV including header and every data row). Must be non-empty — never omit it or leave it blank."},
						"filename":{"type":"string","description":"Filename for the snippet (e.g. 'search-results.txt', 'clickhouse-usages.csv', 'report.md'). Use an appropriate extension."},
						"title":{"type":"string","description":"Display title for the snippet in Slack (e.g. 'clickhouse_connection usages across org')."},
						"filetype":{"type":"string","description":"Slack file type for syntax highlighting (e.g. 'text', 'markdown', 'csv', 'python', 'yaml', 'json'). Default: 'text'."},
						"channel_id":{"type":"string","description":"Slack channel ID to share the file into. REQUIRED when the session was not started from a Slack thread (a scheduled workflow, the console): there is no current channel, so use the same channel you post the report to. In a Slack thread it defaults to that thread's channel."},
						"thread_ts":{"type":"string","description":"OPTIONAL. Parent message ts to attach the file under (e.g. the ts returned by a prior post_slack_message), so the file lands in that thread instead of as a new top-level message."}
					},
					"required":["content","filename","title"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolUploadAggregateCSV,
				Description: "Attach the FULL result(s) of one or more datadog_logs_aggregate calls to Slack as a single downloadable CSV file. Use this for performance-baseline / per-endpoint / per-tenant reports instead of pasting big tables into messages or trying to retype the data into upload_snippet. Each datadog_logs_aggregate call returns an aggregate_id (e.g. 'agg_1'); pass those ids here and the complete tables are rendered server-side — you do NOT need to (and must not) re-emit the rows yourself. The CSV columns are: site,group_by,key,measure,count,p50,p95,p99. The file is posted into the current thread/channel. Optionally pass 's3_bucket' + 's3_key' to ALSO archive the exact same CSV bytes to S3 (durable storage outside Slack's retention); on success the tool result includes the s3:// URI and a clickable AWS-console link you can post into the thread.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"aggregate_ids":{"type":"array","items":{"type":"string"},"description":"The aggregate_id values returned by earlier datadog_logs_aggregate calls in this session (e.g. [\"agg_1\",\"agg_2\",\"agg_3\"]). All listed results are combined into one CSV, one row per (site, group key)."},
						"filename":{"type":"string","description":"Filename for the CSV (e.g. 'latency-baseline.csv'). Should end in .csv."},
						"title":{"type":"string","description":"Display title for the file in Slack."},
						"channel_id":{"type":"string","description":"Slack channel ID to share the CSV into. REQUIRED when the session was not started from a Slack thread (a scheduled workflow, the console): there is no current channel, so use the same channel you post the report to. In a Slack thread it defaults to that thread's channel."},
						"thread_ts":{"type":"string","description":"OPTIONAL. Parent message ts to attach the CSV under (e.g. the ts returned by the summary post_slack_message), so the file lands in that thread."},
						"s3_bucket":{"type":"string","description":"OPTIONAL. When set, the identical file content is also written to this S3 bucket (in addition to the Slack upload). Requires the AWS integration. Pass 's3_key' too. May be a bare bucket name or a full s3://bucket/key URI / arn:aws:s3:::bucket/key ARN."},
						"s3_key":{"type":"string","description":"OPTIONAL. Object key for the S3 archive, e.g. 'reports/2026-06-14/data.csv'. Use whatever folder prefix, filename and extension fit the content. Required when 's3_bucket' is a bare bucket name (omit only if the full key is already embedded in 's3_bucket')."}
					},
					"required":["aggregate_ids","filename","title"]
				}`),
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolFetchThreadContext,
				Description: "Fetch the full conversation from a Slack thread URL. Use this FIRST whenever the user provides a Slack thread/message link (https://...slack.com/archives/...) to read the thread's content before acting on it (e.g., creating a Jira ticket, summarizing, replying). Returns all messages in the thread. The response also includes the channel_id and thread_ts so you can reply_in_thread afterwards.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"url":{"type":"string","description":"Slack thread or message URL (e.g. 'https://yourorg.slack.com/archives/C0123456789/p1771847194296799')"}
					},
					"required":["url"]
				}`),
			},
		},
	}
	// Slack user info tool is always available.
	tools = append(tools, llm.Tool{
		Type: "function",
		Function: llm.ToolFunction{
			Name:        ToolGetSlackUserInfo,
			Description: "Get the real name and profile information of a Slack user by their user ID. Use this to resolve the current user's real name for Jira queries. The user_id of the person who asked is in the request context.",
			Parameters: json.RawMessage(`{
				"type":"object",
				"properties":{
					"user_id":{"type":"string","description":"Slack user ID (e.g. 'U01ABC123'). Use the ID of the person who asked, from the request context."}
				},
				"required":["user_id"]
			}`),
		},
	})
	// Reverse Slack lookup: resolve a person to their Slack user ID so the model
	// can build a real <@ID> mention. The canonical key is email (Slack
	// users.lookupByEmail); name is a conservative exact-match fallback.
	tools = append(tools, llm.Tool{
		Type: "function",
		Function: llm.ToolFunction{
			Name:        ToolLookupSlackUser,
			Description: "Resolve a person to their Slack user ID so you can @-mention them. This is the ONLY way to turn a Jira user (e.g. the label author from get_jira_label_author) into a real Slack ping. Pass their email (MOST reliable — uses Slack users.lookupByEmail) and/or their display name. Returns the Slack user ID and the ready-to-paste mention token `<@USERID>`. A bare `@Display Name` in a Slack message is inert text that pings nobody — you MUST use the `<@USERID>` form from this tool to actually notify someone. If the person cannot be uniquely resolved, the tool says so; in that case fall back to plain `@Display Name` rather than guessing an ID.",
			Parameters: json.RawMessage(`{
				"type":"object",
				"properties":{
					"email":{"type":"string","description":"The person's email address (most reliable). Use the email returned by get_jira_label_author / resolve_jira_user when available."},
					"name":{"type":"string","description":"The person's display/real name (e.g. 'Ada Lovelace'). Used only as a fallback when email is missing or does not match; resolves ONLY when exactly one Slack user has that name."}
				}
			}`),
		},
	})
	return tools
}

func (h *GeneralHandler) executeSlackTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolFetchChannelContext:
		msgs, err := h.slackClient.FetchChannelHistory(channelID, contextMessageLimit)
		if err != nil {
			return fmt.Sprintf("Error fetching channel context: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched the context of a channel")
		return formatMessages(msgs), true

	case ToolReplyInThread:
		args, errMsg := parseToolArgs[struct {
			ThreadTS    string   `json:"thread_ts"`
			Text        string   `json:"text"`
			Attachments []string `json:"attachments"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		files, errMsg := h.pickFiles(ctx, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		if _, err := h.slackClient.PostMessageFooter(channelID, args.ThreadTS, args.Text, h.slackFooter(channelID, args.ThreadTS, userID)); err != nil {
			return fmt.Sprintf("Error posting thread reply: %v", err), true
		}
		callLogger(userID, channelID).Info("posted a thread reply", logs.ThreadAttr(args.ThreadTS))
		h.recordPost(ctx, channelID, args.ThreadTS)
		return "Successfully posted reply in thread." + h.slackFiles(ctx, userID, channelID, channelID, args.ThreadTS, noRetryFiles, files), true

	case ToolPostSlackMessage:
		args, errMsg := parseToolArgs[slackPostArgs](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.ChannelID) == "" || strings.TrimSpace(args.Text) == "" {
			return "Error: 'channel_id' and 'text' are required.", true
		}
		blocks, err := parseSlackBlocks(args.Blocks)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), true
		}
		files, errMsg := h.pickFiles(ctx, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		// An exact repeat answers with the first message's ts, so a reply threaded under it still has a parent.
		sig := args.ChannelID + "\x00" + strings.TrimSpace(args.ThreadTS) + "\x00" + args.Text
		for _, b := range blocks {
			sig += "\x00" + string(b)
		}
		retry := noRetryFiles
		if h.guardsDuplicatePosts() {
			retry = retryFiles
			release, err := h.holdPost(ctx, sig)
			if err != nil {
				return "Error: post_slack_message was not started: the same message of this session was still being posted. Nothing was posted; call it again.", true
			}
			defer release()
			if prevTS, ok := h.postedTS(sig); ok {
				callLogger(userID, channelID).Info("an identical message was already posted, so the duplicate is skipped", postedToAttr(args.ChannelID), logs.MessageAttr(prevTS))
				h.recordPost(ctx, args.ChannelID, cmp.Or(strings.TrimSpace(args.ThreadTS), prevTS))
				if strings.TrimSpace(args.ThreadTS) != "" {
					return fmt.Sprintf("Already posted this exact threaded reply to channel %s under thread_ts=%s (ts=%s). Did not post a duplicate.", args.ChannelID, args.ThreadTS, prevTS) + h.slackFiles(ctx, userID, channelID, args.ChannelID, args.ThreadTS, retry, files), true
				}
				return fmt.Sprintf("Already posted this exact message to channel %s (ts=%s). Did not post a duplicate — use ts=%s as the thread parent for any follow-up reply.", args.ChannelID, prevTS, prevTS) + h.slackFiles(ctx, userID, channelID, args.ChannelID, prevTS, retry, files), true
			}
		}
		footer := h.slackFooter(args.ChannelID, args.ThreadTS, userID)
		var (
			ts     string
			pieces []string
		)
		postPiece := func(i int) (string, error) {
			under := ""
			if i == len(pieces)-1 {
				under = footer
			}
			return h.slackClient.PostMessageFooter(args.ChannelID, args.ThreadTS, pieces[i], under)
		}
		if len(blocks) > 0 {
			ts, err = h.slackClient.PostMessageBlocks(args.ChannelID, args.ThreadTS, args.Text, blocks, footer)
		} else {
			pieces = slack.SplitForSlack(slack.RenderPipeTables(args.Text), slack.MaxMessageRunes)
			ts, err = postPiece(0)
		}
		if errors.Is(err, slack.ErrBlocksRejected) {
			return fmt.Sprintf("Error: %v. Nothing was posted; fix 'blocks' and call again.", err), true
		}
		if err != nil {
			return fmt.Sprintf("Error posting to channel %s: %v", args.ChannelID, err), true
		}
		if h.guardsDuplicatePosts() {
			h.notePosted(sig, ts)
		}
		h.recordPost(ctx, args.ChannelID, cmp.Or(strings.TrimSpace(args.ThreadTS), ts))
		if len(pieces) > 1 {
			for i := 1; i < len(pieces); i++ {
				if _, err := postPiece(i); err != nil {
					said := fmt.Sprintf("Error posting part %d/%d to channel %s (part 1 posted, ts=%s; do not re-post the message): %v", i+1, len(pieces), args.ChannelID, ts, err)
					if len(files) > 0 {
						said += ". The files are not uploaded: " + fileNames(files) + "."
					}
					return said, true
				}
			}
			callLogger(userID, channelID).Info("a long message was split into parts", runesAttr(utf8.RuneCountInString(args.Text)), partsAttr(len(pieces)))
		}
		if strings.TrimSpace(args.ThreadTS) != "" {
			callLogger(userID, channelID).Info("posted a threaded reply", postedToAttr(args.ChannelID), logs.ThreadAttr(args.ThreadTS), logs.MessageAttr(ts))
			return fmt.Sprintf("Successfully posted threaded reply to channel %s under thread_ts=%s (ts=%s).", args.ChannelID, args.ThreadTS, ts) + h.slackFiles(ctx, userID, channelID, args.ChannelID, args.ThreadTS, retry, files), true
		}
		callLogger(userID, channelID).Info("posted a message", postedToAttr(args.ChannelID), logs.MessageAttr(ts))
		return fmt.Sprintf("Successfully posted to channel %s (ts=%s).", args.ChannelID, ts) + h.slackFiles(ctx, userID, channelID, args.ChannelID, ts, retry, files), true

	case ToolSlackConversationsHistory:
		args, errMsg := parseToolArgs[struct {
			ChannelID string `json:"channel_id"`
			Oldest    string `json:"oldest"`
			Latest    string `json:"latest"`
			Limit     int    `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.ChannelID) == "" {
			return "Error: 'channel_id' is required.", true
		}
		limit := args.Limit
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		msgs, err := h.slackClient.FetchChannelHistoryWindow(args.ChannelID, strings.TrimSpace(args.Oldest), strings.TrimSpace(args.Latest), limit)
		if err != nil {
			return fmt.Sprintf("Error fetching channel history for %s: %v", args.ChannelID, err), true
		}
		if len(msgs) == 0 {
			return fmt.Sprintf("No messages found in channel %s (oldest=%q, latest=%q).", args.ChannelID, args.Oldest, args.Latest), true
		}
		formatted := formatMessages(msgs)
		callLogger(userID, channelID).Info("fetched the messages of a channel", logs.CountAttr(len(msgs)), postedToAttr(args.ChannelID), oldestAttr(args.Oldest), latestAttr(args.Latest))
		return fmt.Sprintf("Channel history (channel_id=%s, count=%d, oldest_requested=%q, latest_requested=%q):\n\n%s", args.ChannelID, len(msgs), args.Oldest, args.Latest, formatted), true

	case ToolSlackConversationsReplies:
		args, errMsg := parseToolArgs[struct {
			ChannelID string `json:"channel_id"`
			ThreadTS  string `json:"thread_ts"`
			Limit     int    `json:"limit"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.ChannelID) == "" || strings.TrimSpace(args.ThreadTS) == "" {
			return "Error: 'channel_id' and 'thread_ts' are required.", true
		}
		limit := args.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}
		msgs, err := h.slackClient.FetchThreadReplies(args.ChannelID, strings.TrimSpace(args.ThreadTS), limit)
		if err != nil {
			return fmt.Sprintf("Error fetching thread replies for %s (thread_ts=%s): %v", args.ChannelID, args.ThreadTS, err), true
		}
		if len(msgs) == 0 {
			return fmt.Sprintf("No messages found in thread %s/%s (the parent ts may be wrong or the thread has no replies).", args.ChannelID, args.ThreadTS), true
		}
		formatted := formatMessages(msgs)
		callLogger(userID, channelID).Info("fetched the messages of a thread", logs.CountAttr(len(msgs)), postedToAttr(args.ChannelID), logs.ThreadAttr(args.ThreadTS))
		return fmt.Sprintf("Thread replies (channel_id=%s, thread_ts=%s, count=%d, includes parent):\n\n%s", args.ChannelID, args.ThreadTS, len(msgs), formatted), true

	case ToolUploadSnippet:
		args, errMsg := parseToolArgs[struct {
			Content   string `json:"content"`
			Filename  string `json:"filename"`
			Title     string `json:"title"`
			Filetype  string `json:"filetype"`
			ChannelID string `json:"channel_id"`
			ThreadTS  string `json:"thread_ts"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Content) == "" {
			return "Error: the 'content' argument is empty. You must pass the FULL file content as a string in the 'content' field of the same upload_snippet call (it is not generated for you). Re-issue the call with 'content' populated.", true
		}
		if args.Filename == "" {
			return "Error: the 'filename' argument is required (e.g. 'report.csv').", true
		}
		if args.Filetype == "" {
			args.Filetype = "text"
		}
		targetChannel := h.resolveUploadChannel(channelID, args.ChannelID)
		if targetChannel == "" {
			return "Error: no Slack channel to upload to. This session was not started from a Slack thread, so there is no current channel: pass an explicit 'channel_id' (the same channel you post the report to).", true
		}
		threadTS := h.resolveUploadThread(targetChannel, args.ThreadTS)
		fileID, err := h.slackClient.UploadFileSnippet(targetChannel, threadTS, args.Filename, args.Title, args.Content, args.Filetype, h.uploadComment(targetChannel, threadTS, userID))
		if err != nil {
			return fmt.Sprintf("Error uploading snippet: %v", err), true
		}
		callLogger(userID, channelID).Info("uploaded a snippet", fileAttr(fileID), logs.NameAttr(args.Filename), postedToAttr(targetChannel))
		h.recordPost(ctx, targetChannel, threadTS)
		return fmt.Sprintf("Successfully uploaded snippet '%s' as %s to channel %s.", args.Title, args.Filename, targetChannel), true

	case ToolUploadAggregateCSV:
		args, errMsg := parseToolArgs[struct {
			AggregateIDs []string `json:"aggregate_ids"`
			Filename     string   `json:"filename"`
			Title        string   `json:"title"`
			ChannelID    string   `json:"channel_id"`
			ThreadTS     string   `json:"thread_ts"`
			S3Bucket     string   `json:"s3_bucket"`
			S3Key        string   `json:"s3_key"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if len(args.AggregateIDs) == 0 {
			return "Error: 'aggregate_ids' is required — pass the ids returned by your datadog_logs_aggregate calls (e.g. [\"agg_1\",\"agg_2\"]).", true
		}
		if args.Filename == "" {
			return "Error: 'filename' is required (e.g. 'report.csv').", true
		}
		targetChannel := h.resolveUploadChannel(channelID, args.ChannelID)
		if targetChannel == "" {
			return "Error: no Slack channel to upload to. This session was not started from a Slack thread, so there is no current channel: pass an explicit 'channel_id' (the same channel you post the report to).", true
		}
		buildErr, content := h.buildAggregateCSV(args.AggregateIDs)
		if buildErr != "" {
			return buildErr, true
		}
		threadTS := h.resolveUploadThread(targetChannel, args.ThreadTS)
		title := args.Title
		if title == "" {
			title = args.Filename
		}
		fileID, err := h.slackClient.UploadFileSnippet(targetChannel, threadTS, args.Filename, title, content, "csv", h.uploadComment(targetChannel, threadTS, userID))
		if err != nil {
			return fmt.Sprintf("Error uploading aggregate CSV: %v", err), true
		}
		callLogger(userID, channelID).Info("uploaded an aggregate CSV", fileAttr(fileID), logs.NameAttr(args.Filename), aggregatesAttr(args.AggregateIDs), logs.BytesAttr(int64(len(content))), postedToAttr(targetChannel))
		h.recordPost(ctx, targetChannel, threadTS)
		result := fmt.Sprintf("Successfully uploaded '%s' as %s (%d bytes) to channel %s.", title, args.Filename, len(content), targetChannel)
		// Optional: archive the identical CSV bytes to S3 for durable storage
		// outside Slack's retention. The Slack upload above is the primary
		// deliverable — an S3 failure annotates the result but never fails the
		// tool, since the file is already in Slack by this point.
		if s3Bucket := strings.TrimSpace(args.S3Bucket); s3Bucket != "" {
			if h.awsClient == nil {
				result += " (S3 archive skipped: the AWS integration is not configured.)"
			} else if putRes, putErr := h.awsClient.S3PutObject(ctx, s3Bucket, args.S3Key, []byte(content), "text/csv", h.mark(userID)); putErr != nil {
				callLogger(userID, channelID).Warn("an aggregate CSV was not archived to S3", bucketAttr(s3Bucket), logs.PathAttr(args.S3Key), logs.ErrAttr(putErr))
				result += fmt.Sprintf(" (S3 archive FAILED: %v — the Slack upload still succeeded.)", putErr)
			} else {
				uri := aws.S3URI(putRes.Bucket, putRes.Key)
				console := aws.S3ConsoleURL(putRes.Bucket, putRes.Key, putRes.Region)
				callLogger(userID, channelID).Info("archived an aggregate CSV to S3", logs.URLAttr(uri), logs.RegionAttr(putRes.Region), logs.BytesAttr(putRes.Size))
				result += fmt.Sprintf(" Also archived to %s (region %s). Console link: %s", uri, putRes.Region, console)
			}
		}
		return result, true

	case ToolFetchThreadContext:
		args, errMsg := parseToolArgs[struct {
			URL string `json:"url"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		threadChannelID, threadTS, err := ParseSlackThreadURL(args.URL)
		if err != nil {
			return fmt.Sprintf("Error parsing Slack thread URL: %v", err), true
		}
		msgs, err := h.slackClient.FetchThreadReplies(threadChannelID, threadTS, 100)
		if err != nil {
			return fmt.Sprintf("Error fetching thread replies: %v", err), true
		}
		if len(msgs) == 0 {
			return fmt.Sprintf("No messages found in thread (channel=%s, thread_ts=%s).", threadChannelID, threadTS), true
		}
		formatted := formatMessages(msgs)
		callLogger(userID, channelID).Info("fetched the context of a thread", logs.URLAttr(args.URL), logs.CountAttr(len(msgs)))
		return fmt.Sprintf("Thread context (channel_id=%s, thread_ts=%s):\n\n%s", threadChannelID, threadTS, formatted), true

	case ToolGetSlackUserInfo:
		args, errMsg := parseToolArgs[struct {
			UserID string `json:"user_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		user, err := h.slackClient.GetUserInfo(args.UserID)
		if err != nil {
			return fmt.Sprintf("Error getting user info: %v", err), true
		}
		return fmt.Sprintf("Slack User Info:\n  User ID: %s\n  Real Name: %s\n  Display Name: %s\n  Email: %s\n  Title: %s",
			user.ID, user.RealName, user.Profile.DisplayName, user.Profile.Email, user.Profile.Title), true

	case ToolLookupSlackUser:
		args, errMsg := parseToolArgs[struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		email := strings.TrimSpace(args.Email)
		name := strings.TrimSpace(args.Name)
		if email == "" && name == "" {
			return "Error: provide at least one of 'email' or 'name'.", true
		}
		// Email is the reliable key — try it first.
		if email != "" {
			if user, err := h.slackClient.GetUserByEmail(email); err == nil && user != nil {
				callLogger(userID, channelID).Info("Slack user resolved by email", resolvedUserAttr(user.ID))
				return fmt.Sprintf("Resolved Slack user by email.\n  User ID: %s\n  Mention: <@%s>\n  Real Name: %s\n  Display Name: %s\n\nUse the Mention token <@%s> verbatim in a Slack message to actually ping this person.",
					user.ID, user.ID, user.RealName, user.Profile.DisplayName, user.ID), true
			} else if err != nil {
				callLogger(userID, channelID).Warn("Slack lookup by email failed", logs.ErrAttr(err))
			}
		}
		// Fallback: conservative exact name match.
		if name != "" {
			user, matched, err := h.slackClient.GetUserByName(name)
			if err != nil {
				return fmt.Sprintf("Error looking up Slack user by name: %v", err), true
			}
			if matched && user != nil {
				callLogger(userID, channelID).Info("Slack user resolved by name", logs.QueryAttr(name), resolvedUserAttr(user.ID))
				return fmt.Sprintf("Resolved Slack user by name (unique match).\n  User ID: %s\n  Mention: <@%s>\n  Real Name: %s\n  Display Name: %s\n\nUse the Mention token <@%s> verbatim in a Slack message to actually ping this person.",
					user.ID, user.ID, user.RealName, user.Profile.DisplayName, user.ID), true
			}
		}
		hint := ""
		if email == "" {
			hint = " No email was provided — the source system may hide it; a name-only match is only possible when exactly one Slack user has that name."
		}
		return fmt.Sprintf("Could not uniquely resolve a Slack user from the given email/name.%s Do NOT invent a Slack ID. Fall back to plain text \"@%s\" (which does not ping) for attribution.", hint, name), true

	default:
		return "", false
	}
}

func (h *GeneralHandler) slackUserName(userID string) string {
	userID = strings.TrimSpace(userID)
	if !slack.IsUserID(userID) || h.slackClient == nil {
		return ""
	}
	if h.requesterNameLookedUp {
		return h.requesterName
	}
	h.requesterNameLookedUp = true
	user, err := h.slackClient.GetUserInfo(userID)
	if err != nil {
		logger.Warn("the name of the requester could not be read from Slack", logs.UserAttr(userID), logs.ErrAttr(err))
		return ""
	}
	h.requesterName = slack.DisplayName(user)
	return h.requesterName
}
