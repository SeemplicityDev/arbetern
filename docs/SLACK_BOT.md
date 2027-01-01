# The Slack app

arbetern is one Slack app with one bot user. People mention it; it answers in a thread. It connects to Slack over Socket Mode, so Slack needs no route to arbetern: there is no request URL, no signing secret and no slash command.

## What the app needs

| Piece | Setting |
|---|---|
| Socket Mode | On |
| App-level token | Scope `connections:write`. This is `SLACK_APP_TOKEN` (`xapp-...`). |
| Bot token | The scopes below. This is `SLACK_BOT_TOKEN` (`xoxb-...`). |
| Event subscriptions | On, with the bot events below. No request URL. |
| Interactivity | On, so button clicks arrive. No request URL. |
| App Home | Messages tab on, and "Allow users to send messages" ticked, for direct messages. |
| Slash commands | None, and no `commands` scope. A command still registered in the app gets a private answer saying how to ask instead, and the log names it once: remove it, and the `commands` scope, in the app's settings. |

### Bot token scopes

These are the scopes the console's **Connections** page checks against the installed token. A missing one is shown there.

| Scope | Why |
|---|---|
| `app_mentions:read` | Receive the messages that mention the bot. |
| `chat:write` | Post answers, progress and confirmation messages. |
| `reactions:write` | Mark a message as seen, waiting or stopped. |
| `channels:history` | Read replies and the thread so far in public channels. |
| `groups:history` | The same in private channels. |
| `im:history` | The same in direct messages. |
| `mpim:history` | The same in group direct messages. |
| `channels:read` | Read channel names and membership. A call that names a channel is allowed only for a member of that channel. |
| `groups:read` | The same for the private channels the bot is in. |
| `users:read` | Read a person's profile: name, title, time zone, whether they are a guest or a bot. |
| `users:read.email` | Match a console sign-in to its Slack member, and `email:` and `domain:` subjects of the access policy. |
| `usergroups:read` | Read user-group membership, which the `group:` subjects of the access policy are checked against, and list the groups the access-policy editor offers. |

One more scope is used but not checked by the **Connections** page: `files:write`, for the tools that upload a snippet or a CSV file, and for the [files a session hands over](SESSIONS.md#attachments), which go into its thread and, through `attachments`, under the messages it posts. Add it if sessions should be able to upload files.

### Bot events

| Event | Why |
|---|---|
| `app_mention` | A message mentions the bot. |
| `message.channels` | Replies without a mention in public channels (see [Threads](#threads)), and deleted messages: deleting the first message of a thread closes its session. Optional. |
| `message.groups` | The same for private channels. Optional. |
| `message.im` | Direct messages to the bot. |
| `message.mpim` | Group direct messages the bot is in. Optional. |

Event subscriptions are not token scopes, so the **Connections** page lists them but cannot confirm them.

Without `message.channels` and `message.groups`, Slack sends arbetern only the channel messages that mention the bot. Every reply then needs a mention, and a thread's session ends when it goes idle rather than when its first message is deleted. With them, Slack sends every message of the channels the bot is in. arbetern drops each one that does not mention the bot as it arrives, unless it is a reply in a thread that has an open session.

## Create the app

1. Go to https://api.slack.com/apps, choose **Create New App**, **From an app manifest**, and pick the workspace.
2. Paste this manifest and adjust the name. It follows Slack's manifest format; if Slack rejects a field, set the pieces of the table above by hand.

   ```yaml
   display_information:
     name: Arbetern
   features:
     bot_user:
       display_name: Arbetern
       always_online: true
     app_home:
       messages_tab_enabled: true
       messages_tab_read_only_enabled: false
   oauth_config:
     scopes:
       bot:
         - app_mentions:read
         - chat:write
         - reactions:write
         - channels:history
         - groups:history
         - im:history
         - mpim:history
         - channels:read
         - groups:read
         - users:read
         - users:read.email
         - usergroups:read
         - files:write
   settings:
     event_subscriptions:
       bot_events:
         - app_mention
         - message.channels
         - message.groups
         - message.im
         - message.mpim
     interactivity:
       is_enabled: true
     socket_mode_enabled: true
   ```

3. Under **Basic Information → App-Level Tokens**, generate a token with the scope `connections:write`. Copy it: `SLACK_APP_TOKEN`.
4. Under **Install App**, install to the workspace. Copy the **Bot User OAuth Token**: `SLACK_BOT_TOKEN`.
5. Give both to arbetern: the keys `slack-app-token` and `slack-bot-token` of the chart's Secret, or the two environment variables for a local run.
6. Invite the bot to the channels it should answer in: `/invite @Arbetern`.

After a change of scopes Slack asks you to reinstall the app. The bot token stays the same.

When arbetern has connected, its log shows `listener connected` from the `slack` component. Every replica holds one Socket Mode connection, and Slack delivers each event to one of them. Slack allows ten connections per app, so keep the replica count, plus the surge of a rolling update, below that.

## How it behaves

### Starting a request

- **In a channel**, mention the bot: `@Arbetern why did the last deploy fail?`. The bot reacts with :eyes: and answers in a thread under your message.
- **In a direct message**, just write. No mention is needed. Messages outside a thread share one session per conversation; a thread in the direct message has its own.
- **In a group direct message**, mention the bot, as in a channel.
- **In a thread that is already there**, for example under an alert, a build notice or a report, mention the bot in a reply. The session is given the thread so far, its first message included, so "why did this fire?" is about that message. See [Threads](#threads) for how a thread is read.
- A mention with no text gets a short help message.

With the `message.channels` or `message.groups` event subscribed, a message that mentions the bot arrives twice from Slack, once as a mention and once as a message. arbetern handles it once.

### Threads

A thread the bot answers in belongs to one session while that session is open. Outside a direct message, the bot acts on messages that mention it, and on the replies of the person who started the thread for as long as nobody else writes in it.

- **In a thread you started, just reply.** While its session is open and you are the only person who has written in the thread, a reply needs no mention. What bots post there does not count as someone else. A reply that mentions other people, a user group or the whole channel is left alone, and so is one that is only thanks or only emoji ("thanks!", 🎉). An approving emoji such as 👍 or ✅ still reaches the session, since it may answer a question.
- **Once someone else writes in the thread, every request needs a mention**, also from the person who started it. The bot says so in the thread, once. A thread that someone else or a bot started, or in which others had written before the bot was mentioned, needs mentions from the start, and the bot does not comment on it.
- **A reply that mentions the bot** becomes the next request of the same session. If a request is still running the bot reacts with :hourglass_flowing_sand: and takes the new one when the current one ends.
- **Where a mention is needed, a reply without one is left alone**: no reaction, no answer and no work, so people can talk to each other in the thread. This includes answers to a question the bot asked: mention it in the reply.
- **A request carries the replies the session has not seen** as context: those posted since its previous request, oldest first, up to 16,000 characters. The bot's own messages and other messages that mention it are left out.
- **After the session has ended** (idle for 30 minutes by default, or stopped by a limit) mention the bot in the thread to continue, also in a thread you started: a new session opens, is told of [changes the last one had not pushed](SESSIONS.md#changes-that-were-not-pushed), and is given the thread so far as context: its first message and its latest replies, up to 200 messages and 16,000 characters, with a note where replies in between were left out.
- **A message is read as people see it**, whoever posted it: its text, what its attachments and blocks show (the title, text and fields of an alert, the sections of a card or a report, the links of its buttons), and the names of its files. What a picture or a file holds is not read, and a message of more than 2,000 characters is cut there. The bot's own earlier answers are read without the small print under them.
- **Under something the bot posted for a workflow or a project**, mention it to ask about that work, for example "why did you leave this out?". The session that answers is told what the run behind the post did and can read its steps, as far as you may open that run in the console. See [SESSIONS.md](SESSIONS.md#sessions-that-know-each-other).
- **Another person can join** by mentioning the bot. Their requests run with their own access, and never with more than the opener's. Each reaches the session with a line naming its writer, so "assign it to me" means the person who wrote it. If their access does not cover what the session has already used, their message opens a session of their own in the same thread. The thread hears once that its sessions expired, from the last one to go idle. See [ACCESS.md](ACCESS.md#a-session-never-reaches-further-than-its-opener).
- **Deleting the first message of the thread** closes its session, when the `message.channels` or `message.groups` event is subscribed.
- Edited messages are not read again. Messages from bots, guests and people from other workspaces never start or continue work.

### While it works

When a request has been running for 20 seconds, the bot posts one progress line in the thread, "Still working, 40s so far (last step: ...)", with a **Stop** button. It updates that line at most every 20 seconds and removes it when the request ends.

The answer is posted in the thread. A long answer is split into several messages. Under the answer, in small print, is the model that wrote it, for example "Model: Claude Sonnet 5.5". The planner picked it for the conversation's first request and it stays for the whole conversation; see [PLANNER.md](PLANNER.md#the-route-model-and-pod-size). A message the assistant posts through its Slack tools, or a notice that carries no text of the model, has no such line.

### Stopping

Mention the bot with `stop`, `cancel` or `abort` in the thread, for example `@Arbetern stop` (a trailing `.` or `!` is fine, and no mention is needed where a reply needs none), or press **Stop** on the progress line. The request in progress is interrupted, the bot reacts with :octagonal_sign: and posts "Stopped." with whatever it had. The session stays open, so the next request continues it.

Only the person who opened the session, or the person whose request is running, can stop it. Anyone else is told so in a message only they see. With nothing running the bot answers "Nothing is running here."

### Confirmations

Some writes wait for a person. The bot posts the call in the thread exactly as it will run, the tool and every argument, with **Approve** and **Deny** buttons, and mentions the person who must answer.

- Only that person's click counts. Anyone else is told who can answer.
- After the click the message is replaced by the verdict: approved by, denied by, or expired.
- Without an answer the confirmation expires after 10 minutes and the call does not run. A click after that changes nothing, and the message then says it expired.

Which writes ask is in [ACCESS.md](ACCESS.md#confirmations).

### When the bot says no

| What you see | Meaning |
|---|---|
| A message only you can see: "You are not enabled to use this assistant; ask an access admin." | The access policy's `use` list does not include you. |
| "I couldn't check who you are in Slack just now" | The profile lookup failed. Try again in a minute. |
| "I can't start another session right now" | A limit on open sessions. See [SESSIONS.md](SESSIONS.md#limits). |
| "Someone else joined this thread, so from now on I only answer when I'm mentioned." | A second person wrote in a thread that only its author and the bot were in. See [Threads](#threads). |
| ":warning: I couldn't start a session for this." | The pod did not start. See [SESSIONS.md](SESSIONS.md#when-a-session-does-not-start). |
| "I stopped here because this request reached its step limit. Mention me to continue." ("Reply to continue." in a direct message) | `SESSIONS_MAX_STEPS`. |
| "This session reached its time limit." | `SESSIONS_MAX_LIFETIME`. The message says how to continue in a new session: mention the bot in a channel thread, reply in a thread of a direct message, or just write in the direct message. |
| "I stopped here because this session reached its token limit.", or "This session reached its token limit." after an answer | `SESSIONS_MAX_TOKENS`. Before it stops, the session pushes its work and says what is done and what is left. The message says how to continue in a new session, as above; a request that was already waiting moves there by itself. |
| ":warning: I stopped at the first step: my instructions and tool definitions take about …k tokens of every model call here" | A session without room to work in. Whoever runs arbetern lowers `SESSIONS_MAX_TOOL_TOKENS` or raises `SESSIONS_MAX_CONTEXT`. See [SESSIONS.md](SESSIONS.md#limits). |
| ":warning: The session behind this thread ended unexpectedly", with the cluster's reason when the pod was lost | The pod was lost or failed. The message says how to continue in a new session, as above. |

## Checking the setup

- The console's **Connections** page lists every scope above with whether the installed token has it.
- `SOCKET_MODE_DEBUG=1` logs the Socket Mode connection at wire level.
- No reaction on a mention: the bot is not in the channel, the `app_mention` event is not subscribed, or no replica is connected (look for `listener connected` in the log).
- A reply without a mention gets no answer: someone else has written in the thread or started it, its session has ended, or the `message.channels` or `message.groups` event is not subscribed. A mention works in all of these cases.
- A session does not know what was said in its thread, or no reply without a mention is ever answered: the matching `*:history` scope is missing, and the log has Slack's error for that thread or message.
- A session knows the thread but not a message in it: the message shows only a picture or a file, which is named and not read.
- Buttons do nothing: Interactivity is off.
- `group:` subjects never match: `usergroups:read` is missing.
- Nobody can sign in to the console although the proxy works: `users:read.email` is missing, so no address maps to a member.
