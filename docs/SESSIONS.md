# Sessions

Every request runs as a session: one record in the state bucket, one opencode process, one pod. This guide covers the life of a session, its limits, what the pod can and cannot reach, the Kubernetes pieces, and how to find out why a session did not start.

## What a session is

| Kind | Opened by | Runs as |
|---|---|---|
| `thread` | A mention, in a channel or a thread, or a direct message | The person who wrote |
| `console` | The box that starts a session, on the console's Overview and Sessions pages | The signed-in person |
| `workflow` | A workflow tick | The workflow's service principal |
| `dashboard` | A prompt dashboard render | The dashboard's service principal |
| `project` | A project task or review round | The project's service principal |

A session carries a **harness**: the instructions, the context about the asker, the skills, the names of the tools it is offered, one model and a pod size. The pod size is `light` (answers through tools, no checkout) or `code` (a workspace volume for repository checkouts and a shell).

The model, its reasoning effort and the pod size are fixed when the session starts and stay for its life. For a person's session the [planner's route](PLANNER.md#the-route-model-and-pod-size) reads the opening request and picks all three, except a model the person picked in the console's composer. A workflow, dashboard or project run takes the model and the pod size from its descriptor and runs at the model's own default effort. The models on offer are [`MODELS`](CONFIGURATION.md#models).

A conversation that goes on starts no weaker than it was. When the session of a Slack thread has ended and the next message opens a new one, that one gets at least the pod size, the level of model and the effort of the last, the skills that were chosen for it, after the ones its own plan picks and up to four in all, and the tools of the integrations it used, as far as the person asking may use them. A planner rule that names a model or an effort for the new message still decides that part. "Continue" says nothing about the work that is to go on; the session before does.

A session id looks like `arb_` followed by 32 hex characters. Its Job is named `arbetern-session-<those 32 characters>`.

## Lifecycle

1. **Start.** arbetern checks that the person may use the assistant, finds the open session of the thread or opens a new one, and checks the limits. For a new session it writes the record with state `starting` and the request in it, so a follow-up sent a moment later already finds the session.
2. **Route.** For a person's session the planner then names the kind of work and how hard the request is, which picks the model and the pod size; this takes about two seconds and at most `PLANNER_ROUTE_TIMEOUT`. arbetern creates a Job from the template of that size and a Secret that holds the session's token. The Secret is owned by the Job. The start deadline counts from here. An unattended run skips this step: its Job is created with the record.
3. **Plan.** While the pod starts, the planner shapes the rest of the harness. The pod is held at check-in until the harness is attached or the wait runs out; the wait is the plan timeout plus 15 seconds, and never longer than the start deadline. See [PLANNER.md](PLANNER.md).
4. **Check-in.** The supervisor in the pod calls the gateway with its token and receives the harness. The session becomes `live`. It writes the opencode configuration, clones the repositories the session starts with, and starts opencode.
5. **Turns.** The supervisor long-polls for the next prompt, runs it, and uploads events as they happen: turn started, text, tool called, tool done, turn ended. arbetern relays them to the thread or the console. A follow-up in the same thread, which must mention the bot once [someone else writes there](SLACK_BOT.md#threads), becomes the next prompt of the same session as it was written, with the replies posted since the previous request as context; if a request is still running it waits its turn. When the model ends its answer while a command of its own is still running, the supervisor asks it, beside the conversation, whether its work still depends on that command. If it does, as with a test suite, the request stays open: the model goes on when the command ends and is told how it ended, and after 30 minutes of waiting the command is stopped and the model told so. If it does not, as with a development server, the request ends and the command runs on until the session does. A prompt from anyone but the opener reaches the pod with a first line naming its writer, with their name, Slack id and email.
6. **Idle.** A live session with no request running and none waiting ends after `SESSIONS_IDLE_TIMEOUT` (30 minutes), and says so in its thread or direct message, with how to continue. When several sessions share a thread, only the last one to go idle says so. The next mention in the thread (or the next direct message) opens a new session, which is given the thread so far as context, and [what is behind it](#sessions-that-know-each-other); a direct message outside a thread starts without the earlier messages.
7. **Lifetime.** A session ends when it reaches `SESSIONS_MAX_LIFETIME` (8 hours), busy or not. The Job carries the same limit, plus a margin, as its `activeDeadlineSeconds`.
8. **Token limit.** The last tenth of `SESSIONS_MAX_TOKENS` is held back in a session of a thread, the console or a project. When the rest is used, the request in progress stops and arbetern asks the session to wrap up: push its work, then say what is done and what is left; a project's session reports the outcome of its task. The wrap-up runs for the person the stopped request ran for, ahead of every waiting request, and may spend what was held back. A thread's or the console's session then closes and says how to continue in a new one. Requests that were waiting in a thread move to that new session; in the console they are shown as not started. Workflow and dashboard sessions have no wrap-up and may use every token.
9. **Stop.** The stop word (with a mention where a follow-up needs one) or the Stop button interrupts the request in progress. The session stays open for the next message. Deleting the first message of a thread closes its session.
10. **End.** A session that is asked to close exits on its next poll, and the cluster removes the finished Job, its pod and its Secret after `ttlSecondsAfterFinished`. When arbetern has to end a session itself (a pod that never checked in, a lost pod) it deletes the Job. Either way the server logs the end once, with why the session ended and [what it used](#the-log-line-of-an-ended-session). The token stops working the moment the record says the session has ended. The workspace goes with the pod; what a session of a thread or of the console had not pushed is [kept](#changes-that-were-not-pushed) first.

How a session ended is in its record:

| Reason | Meaning |
|---|---|
| `completed` | An unattended run finished its work. |
| `idle` | Nothing happened for the idle timeout. |
| `lifetime` | It reached the maximum lifetime. |
| `max_tokens` | It used the model tokens one session may spend. |
| `no_room` | Its instructions and tool definitions alone filled its conversation, so it stopped at its first step. See [Limits](#limits). |
| `stopped` | It was closed, for example because the thread's first message was deleted. |
| `error` | The pod reported a failure. |
| `interrupted:not_started` | The pod never checked in, or the session was never given one. |
| `interrupted:pod_lost` | A live pod stopped calling in for three minutes. The detail gives the cluster's reason when there is one, for example that the session container ran out of memory. |
| `interrupted:terminated` | The pod was shut down from outside. |

The `interrupted:` reasons are infrastructure failures. A workflow or project run that ends with one is not counted as a failure of the work.

One replica holds the scheduling lease and sweeps the open sessions every 30 seconds to apply these rules. Any replica can serve any pod.

Unattended sessions use shorter limits: a workflow or dashboard session is idle after 10 minutes and lives at most 90 minutes.

### The log line of an ended session

The server logs each session once, when it ends: a `session ended` line of the `sessions` component, written by the replica that ended it. It carries why the session ended and what it used, in the figures of the [session's page](#reading-a-session-in-the-console), so a log collector can add them up by kind of session, by model or by workflow.

```json
{"time":"2026-01-12T09:31:47.204Z","level":"INFO","msg":"session ended","component":"sessions","session":"arb_5f0c…","session_kind":"workflow","reason":"completed","workflow":"platform/nightly-digest","model":"claude-sonnet","tools_listed":46,"tools_on_request":118,"fixed_tokens":21400,"model_calls":6,"read_tokens":27900,"cache_write_tokens":21400,"cached_tokens":107000,"output_tokens":2300,"cost_usd":0.1002,"summaries":0}
```

| Key | What it holds |
|---|---|
| `reason`, `detail` | Why the session ended, as in the table above, and what the pod or the cluster said about it, when it said anything. |
| `workflow`, `dashboard`, `project` and `task` | What an unattended session ran for. |
| `model` | The model the session ran on. |
| `tools_listed`, `tools_on_request` | How many tools every model call listed, and how many more the session could [look up](#tools-on-request). |
| `hour_cache` | `true` for a workflow run that follows another closely enough to have its instructions and tool definitions [kept for an hour](#what-every-model-call-carries). Left out for every other session. |
| `fixed_tokens` | About how many tokens of every model call were instructions and tool definitions. |
| `model_calls` | How many calls the session made to its model. |
| `read_tokens`, `cache_write_tokens` | The prompt tokens the model read that did not come from the provider's prompt cache, and how many of those the provider wrote to it. |
| `cache_write_hour_tokens` | How many of the written tokens the provider keeps for an hour, as its answers say. Left out when there are none: a run with `hour_cache` and without this key read all of its instructions and tools from the cache, or its provider does not keep anything that long. |
| `cached_tokens` | The prompt tokens the model read from the prompt cache. |
| `output_tokens` | The tokens the model wrote. |
| `cost_usd` | What the calls cost in US dollars, at the [price table's](CONFIGURATION.md#planner-and-models) rate for each kind of token. `unpriced_calls` follows it when calls went to a model the table has no price for: the cost leaves those out. |
| `summaries` | How often the conversation was [summarised](#what-every-model-call-carries). |

A session that ended before it was set up has no `model` and no tool counts.

## Limits

| Limit | Setting | Default | What happens at the limit |
|---|---|---|---|
| Sessions open at once | `SESSIONS_MAX_OPEN` | 40 | A new request is refused: "I can't start another session right now". |
| Sessions one person has open | `SESSIONS_MAX_PER_PERSON` | 4 | The same, for that person. Service principals are not counted per person. |
| Wait for the pod to check in | `SESSIONS_START_DEADLINE` | 2m | See the next row. |
| Extra time for a pod that exists | `SESSIONS_START_GRACE` | 8m | Past the start deadline the session is kept only while its pod is pending or running and has not failed, for this much longer. A new node and a first image pull take minutes. After that, or when no pod exists, the session ends as `interrupted:not_started` and the thread is told. |
| Idle time | `SESSIONS_IDLE_TIMEOUT` | 30m | The session ends as `idle`. |
| Lifetime | `SESSIONS_MAX_LIFETIME` | 8h | The session ends as `lifetime` and the thread or direct message is told how to continue in a new session. |
| Model steps in one request | `SESSIONS_MAX_STEPS` | 200 | The request stops with what it has and says it reached its step limit. Reply to continue. The steps of a workflow task's subagents count too. |
| Model tokens in one session | `SESSIONS_MAX_TOKENS` | 60,000,000 | Counted across input, output and cached input. The session wraps up with the last tenth and ends as `max_tokens`; see [Lifecycle](#lifecycle). `0` removes the limit. |
| Tokens in one conversation | `SESSIONS_MAX_CONTEXT` | 400,000 | At about 85% of it the engine summarises the conversation so far and goes on from the summary, which the transcript notes. Every model call reads the whole conversation again, so this bounds what one call costs. A model with a smaller context window keeps its own limit. A model whose tokens cost more in a long prompt, as the [price table](CONFIGURATION.md#planner-and-models) lists it, is kept under that length when it is 200,000 tokens or more, so that no call pays the higher rates; a price that rises earlier is paid, since a conversation that small would be summarised instead of worked in. `0` leaves it to the model's window, whatever a long prompt costs. A session whose instructions and tool definitions alone take that much would summarise after every step, so it stops at its first one, ends as `no_room` and says why. |
| Tokens of tool definitions | `SESSIONS_MAX_TOOL_TOKENS` | 100,000 | The tools that do not fit are [on request](#tools-on-request): the session looks them up when it needs one. A session lists half of what its conversation may hold at most. `0` removes both limits. |
| Subagents one workflow task runs at once | `SESSIONS_MAX_SUBAGENTS` | 6 | A task that asks for more gets this many, and the session's notes say so. A task that asks for none has none, and `0` turns them off. See [WORKFLOWS.md](WORKFLOWS.md#subagents). |

In the server chart these are `sessions.maxOpen`, `sessions.maxPerPerson`, `sessions.startDeadline`, `sessions.startGrace`, `sessions.idleTimeout`, `sessions.maxLifetime`, `sessions.maxSteps`, `sessions.maxTokens`, `sessions.maxContext`, `sessions.maxToolTokens` and `sessions.maxSubagents`. Empty keeps the default.

Session pods have their own hard caps as a ResourceQuota (`quota` in `helm-sessions`): 20 pods, 16 CPU and 32Gi of memory requested by default, and 100Gi of ephemeral storage in a separate namespace. Keep `SESSIONS_MAX_OPEN` and the quota in step: a Job the quota refuses has no pod, and its session ends as `interrupted:not_started`.

The commands of a code session share the memory of its container (`sizes.code.resources` in `helm-sessions`, 4Gi by default) with the session itself. When less than a tenth of it is left (512 MiB at most), the supervisor stops the command that uses the most. The command's output and the transcript say so, and the session goes on. Left to the kernel, the whole container would be ended, and the session with it.

## What every model call carries

Every model call of a session carries all the session holds: its instructions, the definitions of the tools it lists, and the conversation so far. What a long session costs is mostly this, read again on each call. arbetern keeps all of it in bounds by itself, with nothing to switch on:

- **Instructions and tool definitions** are the same bytes on every call of a session, so the model provider reads them from its prompt cache from the second call on, at a small part of the price. Nothing changes them while the session lives: its model, its reasoning effort and its tool list stay as they started. A session lists only the tools it most likely needs and [looks up the others](#tools-on-request).
- **What a tool returns** is read again by every later call. The engine keeps 2,000 lines or 51,200 bytes of one result in the conversation, saves all of it in a file in the pod and tells the model where, so that it can search the rest there. The answer of a [connector's](MCP.md) tool is cut at 32 KB and says so. The built-in tools page, filter and cap what they return, and say what was left out and how to get it.
- **The conversation** is summarised when it reaches [its limit](#limits). The engine writes the summary under fixed headings (the objective, the requirements, the decisions made, the state of the work, the next move, the files that matter and what else the work cannot go on without), keeps the newest exchanges beside it and goes on from there. Between two summaries nothing in the conversation is edited or dropped: a changed past would cost the provider's cache and, with current models, the thinking that went before. The transcript notes each summary, and the session's page counts them.
- **A price that depends on the length.** Some models cost more for every token once a prompt passes a certain length. The [price table](CONFIGURATION.md#planner-and-models) says which. Where that length leaves a conversation room to work in, it is summarised before it, and the tools the session lists are sized to it. The cost of a call follows the table either way.

A provider keeps its cache for a few minutes after a call, five with Claude models. A session whose next call comes later, after a long command or a person's pause, pays once for writing it again. A provider of Claude models can be asked to keep an entry for an hour, at a higher price for the write. Within one session that seldom pays: its calls rarely lie that far apart.

It pays between the runs of a workflow that come less than an hour apart, since each run sends the same instructions and tool definitions as the one before it. A run that starts within 55 minutes of the run before it asks for the hour, for its instructions and tool definitions only. It reads what the run before left, at a small part of the price, and leaves them for the next run, where each run would otherwise pay for writing them again. The bytes are the same from run to run because a run's tool list follows from its prompt and from what the run before it used, and because its instructions tell no time: every prompt of a run [opens with it](WORKFLOWS.md#workflows). A run whose tool list differs from the earlier ones writes an entry of its own.

The first run of such a series keeps the five minutes, as does a run that comes later than that, a dashboard, a project and every session a person opened, and so does the conversation of every session. Asking never fails a call. When the provider does not answer a call that asked for the hour, the gateway sends the same call once more without it, unless the provider said that it is busy, and the session gets the second answer. A provider that does not know the longer life refuses the first as a wrong request and answers the second: sessions on that model then ask for five minutes until the server restarts, and the server's log says so, once for each model. After any other kind of failure that takes three such calls in a row.

The [session's page](#reading-a-session-in-the-console) shows what came of all this: the tokens read and read from the cache, about how many tokens of every call are instructions and tool definitions, how often the conversation was summarised, and the cost, at the price table's rate for each kind of token. The server's log has the same figures on [the line of an ended session](#the-log-line-of-an-ended-session).

## Tools on request

The definition of every tool a session lists travels with each of its model calls. A person with wide access may use hundreds of tools, and a single [connector](MCP.md) can bring more text than all the built-in tools together. So a session lists the tools it most likely needs, as long as they fit into `SESSIONS_MAX_TOOL_TOKENS` or half of what its [conversation may hold](#limits), whichever is less:

1. Slack's and arbetern's own, always.
2. Those of the integrations it is known to need: the ones whose tools its prompt calls by name, as the prompts of workflows do, GitHub in a session with a code workspace, the ones its skills name under `integrations`, the ones the [planner's plan](PLANNER.md#the-plan-prompt-and-skills) picked, and the ones the last session of its thread or the last run of its workflow used. A project's session also needs the integration its signal is read from and the connectors the project names.
3. Those of the other integrations, the smallest first, in a session whose request says nothing of what it needs.

A request says what it needs through the tools its prompt calls by name, other than Slack's and arbetern's own, through the plan, through the skills that were chosen for it or for the session before it in its thread, or through what a project names. Such a session leaves every other integration on request. Where a session runs and which tools were used before it, such as GitHub with a workspace or what the run before it used, add to its list and leave nothing out. Neither do the skills a workflow pins: its prompt is what says what it works with.

The tools of an integration are listed together or not at all. One that is too large to fit stays on request even when the session needs it.

Every other tool the session may use is on request:

- The session's context names each of them, by integration, and says how to use them.
- `find_tools` describes the ones the session names, or searches all of them by words, and answers with what a tool does and the arguments it takes.
- `call_tool` calls one. The gateway treats the call as a call of that tool: the same access check, the same confirmation by the person, the same audit entry, and the same step in the transcript. The step is stored without its arguments when they are over 2,000 characters together; the audit entry keeps their start, as for any call.

A [script](WORKFLOWS.md#run-tasks) of a workflow calls any tool the run may use by its name, listed or not.

So an integration that was not foreseen costs the session one extra call, and a follow-up request can reach a tool the first request had no use for. A workflow whose prompt names only some of its tools looks up the others in one run and lists them in the next, as long as its runs are no more than a week apart. The list itself never changes during a session, which keeps the model's prompt cache. The session's page shows how many tools are listed and on request, and about how many tokens of every model call are instructions and tool definitions.

## Shared sessions

A session opened in the console belongs to the person who opened it. That person can share it while it is open, with the **Share** button on its page or `PUT /api/sessions/{id}/share`, naming at most 20 people and Slack user groups and giving each a role:

| Role | May |
|---|---|
| Opener | Everything a participant may, and share the session, remove any waiting request and stop any turn. |
| Collaborator | See the session live and send it requests. |
| Viewer | See the session live. |

The rules are the ones a Slack thread already follows, with the share list in place of the channel:

- **A turn runs for whoever sent it.** Each tool call must be allowed for that person and for the opener, inside the opener's ceiling, and only that person can approve a write that waits for confirmation. See [ACCESS.md](ACCESS.md#a-session-never-reaches-further-than-its-opener).
- **Access decides what a role is worth.** To watch, a person must be allowed to read every integration the session has used. To send requests, they must be allowed everything it has used, writes included. Someone the list names as a collaborator who lacks a write can still watch, and the page says what they would need. Someone who cannot even read what was used cannot be added, and loses the session if it comes to use something they may not read.
- **One turn at a time.** A request sent while another runs waits its turn. Everyone sees the queue with who asked. A person can withdraw their own waiting request, and the opener can remove any.
- **Taking someone off takes back their requests.** When the opener removes a collaborator or makes them a viewer, their waiting requests are withdrawn and their request in progress is stopped, and they can no longer answer a confirmation. A request whose sender lost the right to ask while it waited, through the policy, a Slack group or what the session came to use, is stopped as its turn begins.
- **What others see of the opener.** The transcript, the usage and what the session may reach and has used. They do not see what the planner wrote about the opener (the context and the brief), the text of the skills the session was offered, or how the planner prepared each request.
- **Sensitive integrations** stay closed to a person's console sessions, shared or not.
- **A session that has read somebody else's private one** cannot be shared: see [Sessions that know each other](#sessions-that-know-each-other).

A person a session is newly shared with gets a notice in the console and the desktop app and, unless `SESSIONS_SHARE_DM` is `false` or `APP_URL` is empty, a Slack direct message with a link. Slack user groups get no notice: their members find the session under **Shared with you**. Sharing and joining are in the [audit log](ACCESS.md#audit-log) as `share` and `join`.

Slack-thread, workflow, dashboard and project sessions are not shared this way. Who sees them is unchanged, and a thread's session is still continued in its thread.

## Attachments

A session with a workspace makes things an answer cannot carry: a screen recording, screenshots, a test report, an export. When the person asks for such a file, the session hands it over, and arbetern keeps it and takes it to them:

- **Kept** in the state bucket beside the session's record, for `SESSIONS_ATTACHMENT_DAYS` (7 days). A session that hands nothing over stores nothing for it.
- **Listed** on the session's page in the console under **Files**, with its size and the time it is kept until. Whoever may see the session downloads it there, or from `GET /api/sessions/{id}/attachments/{name}`. The desktop app opens the file in the person's browser.
- **Posted** in Slack by a session that answers there: the file arrives in the thread, or in the direct message, as soon as it is handed over.

The session hands a file over from its shell with `arbetern-session attach <file> [<file> ...]`, which sends it through the gateway and prints the name it is kept under, until when, and its links. The session's instructions say when: a file the person asked for, or evidence only a file can show. Never unasked, and never a credential. A script of a workflow's [run task](WORKFLOWS.md#run-tasks) calls the same command.

| Limit | Setting | Default |
|---|---|---|
| Size of one file | `SESSIONS_ATTACHMENT_MAX_MB` | 100 MB. `0` turns attachments off. |
| Files of one session | | 20. A file that was handed over is never replaced: a link that was given keeps leading to the same file, and a changed file needs a new name. |
| How long a file is kept | `SESSIONS_ATTACHMENT_DAYS` | 7 days |

In the server chart these are `sessions.attachments.maxSizeMB` and `sessions.attachments.retentionDays`.

What is refused, with the reason given to the session:

- A file outside a request in progress, like every other call of a pod, and one whose request ended while it was still being sent.
- A file from a session without a workspace, which is the `light` pod size.
- Any file once the session has read a [sensitive](SENSITIVE.md) integration, since a file could carry that data into the bucket. Files handed over before the read stay.
- An empty file, a file over the size limit, a 21st file, and a file under a name the session has already used.
- A name longer than 120 characters. Of a name only its last path element is kept, and what is not a letter, a digit, a dot, a hyphen or an underscore becomes a hyphen.

A handed-over file can go on with what the session writes. The tool that writes takes the file's name in `attachments`:

| Tool | What happens to the file |
|---|---|
| `create_jira_ticket`, `add_jira_comment` | Uploaded to the issue as an attachment. A comment names its files. |
| `create_confluence_page` | Uploaded to the new page. Needs the `write:confluence-file` scope ([ATLASSIAN.md](ATLASSIAN.md)). |
| `freshdesk_add_note` | Attached to the note, which stays private. Freshdesk takes 20 MB of attachments a ticket. |
| `post_slack_message`, `reply_in_thread` | Uploaded into the same channel, under the message. A file that is already there, such as one posted in the session's own thread when it was handed over, is not uploaded twice. After a failed upload the same `post_slack_message` call sends only what is missing. |
| `open_pull_request`, `update_pull_request`, `comment_on_pull_request`, `reply_to_review_comment` | Listed under the text with links into the console, since GitHub takes no file from an app. Refused for a public repository. |
| `aws_s3_put_object` | Stored as the object, through `attachment` in place of `content`. |
| `report_outcome` of a project session | Takes no names. The session writes the file's link into `summary`, which becomes the pull request's description, or into a reply. |

One call takes ten files at most, and only files the same session handed over and still keeps. A file that is not there stops the call before anything is written. When a ticket or a page was created and its files were then refused, the answer says so and what was created stays.

A file is answered so that it can never act as a page of the console: a picture or a video opens in place, under a policy that lets no script run, and every other kind is a sandboxed download. Each hand-over, each refusal and each failure is in the [audit log](ACCESS.md#audit-log) as the tool `attach`, with the file's name and size. A session sends two files at a time; a third is asked to come back in a moment, and that alone is not recorded.

The bucket removes the files through a lifecycle rule ([STATE.md](STATE.md#what-the-bucket-removes)), and the server stops serving a file once its days are over whether or not the bucket has removed it yet. What was posted in Slack stays there as long as Slack keeps files. The server's role needs `s3:PutObjectTagging` and `s3:AbortMultipartUpload` beside its other rights on the bucket ([AWS.md](AWS.md)), and the Slack app `files:write`.

### Changes that were not pushed

A person can come back after an hour to answer "shall I push it?". So when a session of a Slack thread or of the console ends, for whatever reason but a lost pod, the supervisor looks through the checkouts in its workspace, asks each one's remote which commits it has, and hands over the rest as patches: one for the branch that is checked out, with its loose changes and new files, one for every other branch with commits the remote does not have, and one for the newest stash. A patch is kept and served like any other file of the session, under **Files** as `unpushed-<repository>-<branch>.patch`.

- **In a Slack thread**, a new session is told of them as it starts: the repository, the branch, the commit they are on top of, what is left out, and the command that puts them back into a checkout. It looks first whether somebody has pushed them since. While the old session is still ending, the new one is told to look at it again a little later. When the old one posts that it ended, it says that the next one gets the changes.
- **In the console**, a person gives a new session the link to the page of the one that ended, and it finds the same there.
- **By hand**, `git apply --3way <file>` in a checkout does it.

What stays out:

- Files the repository ignores.
- New files whose names say they hold a secret, such as `.env`, `*.pem`, `*.key` or `id_ed25519`, also when they were staged or committed.
- New files over 512 KB, and new files beyond 2,000 or 2 MB in all. Those near the top of the checkout are taken first, since what a tool left behind is mostly deep down.
- Everything, once the session has read a [sensitive](SENSITIVE.md) integration.

How many new files are left out is said with the patch. A branch whose patch is over 4 MB is not kept, and at most ten patches are. The session's transcript notes what was kept and what could not be. Checkouts are looked for in the workspace and up to three folders down; submodules and clones inside a checkout count as checkouts of their own. Runs of workflows, dashboards and projects keep nothing: they push what they are for, or their next run starts afresh. `SESSIONS_ATTACHMENT_MAX_MB=0` turns this off with the attachments.

## Sessions that know each other

A session remembers nothing of another one, but it can look up what another did. arbetern links a Slack thread and the sessions that wrote in it, both ways:

- **From the session.** Its record lists the threads it wrote in besides its own, and its page links them under **Wrote in Slack**. A [project's notice](PROJECTS.md#notifications) counts as written by the newest session of the task it is about, and the task links it too.
- **From the thread.** A new session in the thread is told about those sessions as it starts.

So a person can reply under something arbetern posted and ask about it, also once the run behind it has ended:

> @Arbetern why did you leave redis out?

Besides the thread so far, the new session is given this, as context and not as instructions:

| Behind the thread | What the session is given |
|---|---|
| A notice about a project's task | What the project recorded of the task: what it works on, its ticket and pull requests, what its first session and each round reported, and what it waits for |
| A post of a workflow's run or of a session in another place | What that session ran for and when, what it has used, and its last requests with their answers |
| An earlier session that answered in the same thread | Its id, to read it by |
| One of those that ended with [changes it had not pushed](#changes-that-were-not-pushed) | Which repository, branch and commit they belong to, and the command that puts them back |
| A channel that gets a project's notices | The project, by name and link, so its sessions can be listed |

That covers up to three of the newest sessions that posted there, in at most 20 KB. For the rest every session has two tools, under the integration id [`arbetern`](ACCESS.md#integration-ids):

| Tool | Arguments | What it does |
|---|---|---|
| `find_sessions` | `of`: a project or a workflow, by its id or the link to its page, or a link to a Slack message. Left out, the thread the session answers in | Lists the sessions of a project's tasks with their tickets and pull requests, the runs of a workflow in the last seven days, or the sessions of a Slack thread |
| `read_session` | `session`: an id or the link to its page. `transcript`: the steps in place of requests and answers. `after`: the number of the last step already read. `file`: the name of a file it handed over, with `base64` for one that is not text | Reads what a session was asked and what it answered or, with `transcript`, its steps: what it wrote, the tools it called with their arguments, and what failed. With `file`, the content of that file, up to 8 MB; from a shell, `arbetern-session tool` writes it straight into a file. What a tool returned [is not kept](#reading-a-session-in-the-console) |

**Who may read what.** A session reads another only when the person its request runs for could open that one in the console, and its own opener could too. A session they may not open is answered like one that does not exist. A service principal reads the unattended sessions its rule covers, except those of a dashboard that names its `viewers`. A session an [API key](ACCESS.md#sessions-a-key-opens) opened also needs the key to hold `sessions: read`, and `projects: read` for what a project recorded.

**Private sessions stay private.** The runs of workflows, dashboards and projects are open to everyone whose access covers what they used. A console session, a direct message, a thread and a dashboard that names its `viewers` are open to fewer people, so a session reads one of those only where nobody else reads along: in a direct message with the bot, or in a console session that is not shared. A thread is also read from another thread of the same channel. Anywhere else the session says where to ask instead. A console session that has read a thread, or a private session of somebody else, can no longer be shared, and its page says so; your own earlier console sessions and direct messages do not stand in the way. Listing alone does not count: `find_sessions` tells a console session that there is a private session of somebody else, not whose it is or what it ran for.

**What it reads decides who else may see it.** From then on the session is shown to, and joined by, only people whose access covers everything the other one had used. Its page names the sessions under **Draws on**. What a project recorded of a task is open to everyone who may use the console, so that alone adds nothing.

Reading changes nothing in the session that is read, also while that one is still open. A session that read a [sensitive integration](SENSITIVE.md) has no text to read from then on. A post from before a deployment kept these links has none; `find_sessions` with the project or the workflow still finds the run behind it.

## Following a session live

The console's session page follows a session over Server-Sent Events, `GET /api/sessions/{id}/stream`, instead of asking again every two seconds:

| Frame | Carries |
|---|---|
| `session` | The record without the harness: state, the turn in progress, the waiting requests, the share list, usage. Sent first and whenever it changes. |
| `events` | New transcript events. Its id is the last sequence number, so a reconnect resumes exactly there with `Last-Event-ID`. |
| `confirmations` | The writes waiting for an answer, whenever that set changes. |
| `presence` | Who has the session open, on which client, and whether they are here, away, drafting, speaking or approving. |
| `bye` | Why the server ends the stream: `ended`, `access`, `full`, `restart` or `lifetime`. |

A stream is ended with `lifetime` after five minutes and the client reconnects at once, which keeps streams under the listener's write timeout. The server checks every viewer's access again whenever the share list or what the session has used changes, before passing on the events that came with the change, and at least every 30 seconds for changes to the policy or to Slack groups. `GET /api/me/stream` is the same kind of stream for a person's notices.

Every replica serves streams. On each replica one loop per followed session reads the record when the session changes there, and otherwise once a second while a turn runs and every three seconds when it does not, so the replica that received a batch of events passes it on at once and any other within a second. Viewers cost no reads of their own. Presence is shared through one small object per replica and session in the state bucket ([STATE.md](STATE.md#layout)). At most 32 people follow one session through one replica.

The streams need a proxy and a load balancer that do not buffer responses. The bundled oauth2-proxy passes them through, and a comment line every 20 seconds keeps a connection inside idle timeouts. Where a stream cannot be opened, the page falls back to `GET /api/sessions/{id}/events?after=`, which stays for scripts.

## The gateway

The session gateway is a second listener on the arbetern pods (`SESSIONS_GATEWAY_PORT`, default 8081) with its own ClusterIP Service. No Ingress or HTTPRoute routes to it. It is the only thing a session pod can reach besides cluster DNS.

Every request carries the token of one session. The gateway reads that session from the bucket on each request, so a session that has ended, or been asked to close, loses access at once. A closing one may only hand over [what it had not pushed](#changes-that-were-not-pushed), and ask the repositories its person may read which commits they have.

| Path | What it serves |
|---|---|
| `/v1/session/checkin`, `/poll`, `/events`, `/ended` | The session's own mailbox: harness in, prompts in, events out. |
| `/anthropic/v1/messages`, `/anthropic/v1/messages/count_tokens`, `/anthropic/v1/models` | A model on the `messages` API, which every Claude model is, in the Anthropic Messages API on both providers (`MODEL_PROVIDER`). arbetern adds the provider's credential (`ANTHROPIC_API_KEY`, or a Databricks token) and, on Databricks, the served model name; the pod never holds either credential. A person who connected their own plan has their calls answered from it first ([SUBSCRIPTIONS.md](SUBSCRIPTIONS.md)). |
| `/openai/v1/chat/completions` | A model of the lineup on the `chat` API, in the OpenAI-compatible Chat Completions API of the Databricks provider, with the same credential handling. |
| `/mcp` | The integration tools, over MCP. |
| `/git/<owner>/<repo>/...` | Git over smart HTTP to GitHub. arbetern adds its own GitHub credential. |
| `CONNECT <host>:<port>`, `/v1/session/browser/login` | The browser of a code session: a TLS tunnel to a listed host, with the session token as the proxy password, and its sign-in. See [BROWSER.md](BROWSER.md). |
| `/download/<host>/<path>` | A download for a code session's commands: `GET` or `HEAD` of an https address on a listed host, with arbetern's credential for the host where it has one. See [DOWNLOADS.md](DOWNLOADS.md). |
| `PUT /v1/session/attachments/<name>` | A file the session hands over, as the body of the request. See [Attachments](#attachments). |
| `PUT /v1/session/unpushed/<owner>/<repo>` | What an ending session had not pushed, as a patch. See [Changes that were not pushed](#changes-that-were-not-pushed). |

What a pod can do through it:

- Call the model its harness names.
- List and call the tools its harness lists, as far as the session's ceiling covers them. Each call is checked against the access policy for the person the request runs for, and for the session's opener. See [ACCESS.md](ACCESS.md).
- In a code session, drive a browser to the hosts the deployment lists, when the policy gives that person `browser` ([BROWSER.md](BROWSER.md)).
- In a code session, download from the hosts the deployment lists, such as a package index or an image registry, when the policy gives that person `downloads` ([DOWNLOADS.md](DOWNLOADS.md)).
- Clone and fetch the repositories that person may read, and push to the repositories that person may write: a new branch of any name, or an update to a branch its conversation created. The conversation is the thread or direct-message conversation, the console conversation or the workflow, across all of its sessions; a session without one is its own. A branch a push creates becomes the conversation's once GitHub shows it at the pushed commit, before the push is answered.

What the gateway refuses:

- **Anything outside a request in progress.** Tool calls and pushes are refused between requests, so a pod cannot act on its own.
- **Another model.** A model request must name its model exactly once, it must be the harness's model, and it must come through the API that model is listed with.
- **Another effort.** For a person's session the gateway sets the reasoning effort of every model call to the one the session started with, whatever the request says.
- **Model features that reach beyond the conversation.** Server-side tools, remote MCP servers, fallbacks to another model, a faster price tier, stored files, and any request field the gateway does not know. The refusal names what was refused.
- **Too much at once.** One session, its subagents included, may have open at most 2 polls, 12 model requests, 8 git requests, 32 tool calls, 24 browser tunnels, 32 downloads and 2 files being handed over. More gets a 429.
- **A browser tunnel outside its rules.** A host that is not listed, a session that is not a code session, no request in progress, a read-only task, or a person without `browser` write access. A tunnel ends with its request.
- **A download outside its rules.** A host that is not listed, a session that is not a code session, no request in progress, a person without `downloads` read access, or any method but `GET` and `HEAD`.
- **A partial confirmation.** A write that needs confirmation is shown to the person whole, with every argument, or it is not asked and does not run. A call that carries arguments its tool does not declare is not asked either.
- **Writes during a read-only task.** A workflow task marked `read_only` has every tool that writes refused while it runs, and a push too. The audit log records each refusal. See [WORKFLOWS.md](WORKFLOWS.md#read-only-tasks-and-checked-results).
- **Writes to another item than the run's.** A workflow run that works on one Jira issue or Freshdesk ticket of its `items` source may change only that item, and the audit log records the refusal. See [WORKFLOWS.md](WORKFLOWS.md#items).
- **Pushes that are not plain branch updates.** Deleting a ref, pushing a tag, a signed push, or more refs than one push may carry.
- **Pushes to a branch the conversation did not create.** Whoever created it: another conversation, a workflow, a person. A push that names an existing branch as new counts as an update. git prints the refusal and what to do instead: push a new branch and open a pull request into that one. Project sessions follow their work order instead: they push only its branch, in the repositories it may change, and neither their file tools nor `open_pull_request` opens a pull request, which `report_outcome` does.
- **Requests that look like a browser.** Anything with an `Origin`, `Sec-Fetch-Site` or `Cookie` header.
- **A spent budget.** Model calls once the session has used the tokens for its work, except those of its wrap-up, which are refused at the limit itself. The answer is a 402, which the engine does not try again.

A tool call runs for at most its tool's own timeout (60 seconds unless the tool says otherwise, never more than 15 minutes). A confirmation waits up to 10 minutes.

A workflow session whose run has a task with a `result_schema` also lists `submit_result`. It checks the result against the schema of the task in progress and records only whether it was accepted, as a mark on the session, never the result itself.

Every workflow session also lists `session_usage`. It answers with what the session has spent so far: its model calls, tool calls and tokens, and their cost at the prices of the Usage page. Each model call is priced when it is made; a call to a model with no price makes the cost a lower bound, which the answer says.

A workflow task that may use [subagents](WORKFLOWS.md#subagents) starts them with `subagents_run`, which the supervisor in the pod serves itself. Each is a second conversation in the same opencode process, with the instructions and tools of the first, so the model provider's prompt cache serves both. To the gateway their calls are calls of the session, and pass the same checks for the request in progress. No subagent outlives its request: the next one may run under other rules.

## What arbetern writes is marked

What a session writes to another system through a tool ends with one line that names what it was written for:

> Automated via the "Nightly drift" workflow in arbetern

The line names the workflow, the dashboard or the project behind the session, never the person who owns it. For a request a person made it names the person and where they asked: `Automated via Slack by Jane Doe in arbetern`. The word "arbetern" links to the console page of the workflow, the dashboard or the project, and for a person's request to the session. The link needs `APP_URL`; without it the line has no link.

arbetern adds the line itself, so it does not depend on the skills, the organization context or the prompt a session runs with, and a session cannot leave it out. A text that already carries the line, such as a description that is read and written again, ends with it once. What the text leaves open is closed first on GitHub (a code fence, an HTML comment, a details element), and in Jira the line is converted apart from the text, so the line is never shown as code or hidden.

| Written | Where the line goes |
|---|---|
| Pull request description | Under a rule at the end, followed by a hidden marker, `<!-- arbetern source=… -->`, that records the same for programs: the label, the source, the person's Slack id, the workflow or the project and its task, and the session. |
| Pull request comment, reply in a review thread | The last line. It names a person without their Slack id and has no hidden marker. |
| Jira issue description, new or replaced; Jira comment | Under a rule at the end, also when it is written through `fields` of `update_jira_issue`, as text or as a document. An issue created from a Slack thread also links the message, and keeps that link when its description is rewritten. |
| Confluence page | Under a rule at the end. In a page with a layout, in a last row of the layout. |
| Freshdesk private note | Under a rule at the end. |
| Slack message, file upload | A line of secondary text under the message; for a file, the comment beside it, with the page as a plain address. A post into the thread the session answers in has none, since the thread is where it was asked, and neither has a file the session [hands over](#attachments) there. A session that reads the message back sees the line as text. |
| Datadog On-Call page | The last line of the description, with the link after it. |
| S3 object | The object's metadata (`arbetern-source`, `arbetern-workflow` and so on). The content is not touched. |

Projects end what they write themselves with the same line: pull request descriptions, their comments and replies, the tickets they file and comment on, and their Slack notes. A ticket a project files names its task after the line.

In a public GitHub repository, and in one whose visibility cannot be read, the line names no person and has no link, and the hidden marker records no session. So neither the console's address nor the name of the person who asked is published; the marker keeps the person's Slack id, by which the Pull requests page lists the pull request.

Some writes have nowhere to carry a line and stay unmarked: titles, rows appended to a Google Sheet, a copied Drive file, Chorus fields, Freshdesk tags, Jira fields other than the description, Jira transitions and sprint, team and link changes, commits (their pull request carries the line), the tools of MCP connectors, whose arguments arbetern does not interpret, and what a code session does in its browser.

## The session image

[runner/Dockerfile](../runner/Dockerfile) builds the image a session pod runs. Build it from the repository root:

```sh
docker buildx build -f runner/Dockerfile --platform linux/arm64,linux/amd64 \
  -t registry.example.com/arbetern/session:1.0.0 --push .
```

It contains:

- `arbetern-session`, the supervisor (`cmd/arbetern-session`), as the entrypoint. It speaks to the gateway, drives opencode, runs the scripts of workflow [run tasks](WORKFLOWS.md#run-tasks) and the [subagents](WORKFLOWS.md#subagents) of a task, and reports events. `arbetern-session tool <name> '<JSON>'` calls one of the session's tools from a script, and `arbetern-session attach <file>` hands a file over ([Attachments](#attachments)).
- `opencode`, at the version and checksum pinned in the Dockerfile (`OPENCODE_VERSION` and the two integrity arguments). To move to another version, change all of them together.
- `git`, `ripgrep` and CA certificates on Debian slim.
- The tools [runner/tools.yaml](../runner/tools.yaml) lists, among them `prek`, the browser: Chromium's headless shell with Playwright ([BROWSER.md](BROWSER.md#the-session-image)), pytest with Playwright for Python in `/opt/checks` for the scripts of run tasks ([BROWSER.md](BROWSER.md#scripts)), `uv` for a repository's own Python tooling, and the container engine: Docker with its compose and buildx plugins ([CONTAINERS.md](CONTAINERS.md)). The engine and `uv` add about 330 MiB to the image.

The layers are in the order of how seldom they change: the base system, opencode, the tools and, last, the supervisor, which changes with most commits. A rebuild that still has the build cache of the one before it installs no tool again and replaces only that last layer, so a node that has the image pulls a few megabytes. A change to the tools file, to the opencode version or to a base image replaces the large layers, and the first session on each node then waits for the pull.

### Tools

`runner/tools.yaml` declares everything the image carries besides the supervisor and opencode. The Dockerfile reads it through `cmd/runner-tools` and needs no change when a tool is added or moved to another version.

| Key | Meaning |
|---|---|
| `packages` | Debian packages the image keeps, such as a language toolchain your repositories need |
| `build_packages` | Debian packages present only while the tools install, such as `curl`; removed afterwards unless `packages` names them too |
| `tools` | Run in order. Each has a `name` (lowercase letters, digits and hyphens), an optional `version`, optional `env` and `arch` values, and `run`: shell commands run with `sh`, as root, in a fresh temporary directory, stopping the build at the first one that fails. `session_env` sets variables for every command of a session: the model's shell, its MCP servers and the scripts of run tasks |

A tool's commands get `TARGETARCH`, `NAME`, `VERSION`, `INPUTS`, the tool's `env`, and its `arch` values for the architecture being built (`arm64` or `amd64`), such as a download target and the checksum to verify it against. A tool that has `arch` values must have them for every architecture you build. `INPUTS` is the tool's folder of the optional `runner-inputs` build context, `/run/runner-inputs/<name>`, for files that must not live in this repository.

A `session_env` value is one line. Two tools may not set the same variable, and none may set what a session sets itself: `HOME`, `PATH`, `TMPDIR`, `SHELL`, `USER`, or a name that starts with `ARBETERN_`, `INPUT_`, `XDG_`, `GIT_`, `OPENCODE_` or `ANTHROPIC_`.

`runner/tools.local.yaml`, which git ignores, adds packages and tools for one deployment in the same shape; the build reads it when it exists. A tool may not take a name that `runner/tools.yaml` already uses.

```sh
docker buildx build -f runner/Dockerfile --platform linux/arm64,linux/amd64 \
  --build-context runner-inputs=./runner-inputs \
  -t registry.example.com/arbetern/session:1.0.0 --push .
```

### Pre-commit hooks

`prek` runs a repository's pre-commit hooks from its `.pre-commit-config.yaml`; the session instructions have sessions run it on the files they change before each commit. A session has no network of its own, so prek cannot be counted on to install a hook's environment at run time. Put the hook configurations of your repositories, one `*.yaml` file each, in `runner-inputs/prek/`, and the build prepares their environments under `/opt/prek`, a Python included when it has to download one.

A configuration whose hooks cannot all be prepared is named in the build log, and the build goes on. A hook whose environment is not in the image, because its repository is missing from that folder or has moved to another `rev` since the build, cannot run, and neither can one that needs a tool the image lacks, such as docker; the session then skips it, applies its rules by hand and says so. Rebuild the image when your repositories change their hook revisions. Hooks that need a tool the image lacks, such as `terraform fmt`, need that tool in the tools file.

It runs as uid and gid 10001 on a read-only root filesystem. Writable space is the volumes of the Job template only: `/home/runner`, `/tmp`, `/etc/opencode` and, in a code session, `/workspace`, where a session with a shell also keeps its caches. A code session with a container engine shares `/run` with it.

The chart admits exactly one image reference: `image.digest` when it is set, otherwise `image.tag`.
- **A digest** pins what runs. After pushing, take it (`docker buildx imagetools inspect registry.example.com/arbetern/session:1.0.0`) and set it as `image.digest` of `helm-sessions`.
- **A tag** runs whatever was last pushed to it. Set `image.pullPolicy: Always` with it, so new sessions pull the current image. Anyone who can push that tag then changes what session pods run, without a chart upgrade.

Session pods use no pull Secret, so the nodes themselves must be able to pull the image.

## The helm-sessions chart

`helm-sessions` creates the fence session pods run inside. Install it before the server, into the server's namespace. Session pods run in one of two places:

- **The server's namespace** (`namespace` equal to `orchestrator.namespace`). Everything runs in one namespace; session pods are fenced by their labels. This is the simpler one to run.
- **A namespace of their own** (any other `namespace`), which the chart creates with the `restricted` Pod Security Standard, or without one when `containers.enabled`. The release must then not be installed into that namespace.

```sh
helm upgrade --install arbetern-sessions ./helm-sessions --namespace arbetern -f sessions.values.yaml
```

```yaml
# sessions.values.yaml
namespace: arbetern                   # where session pods run; any other name is a namespace this chart creates
orchestrator:
  namespace: arbetern                 # where the server runs
  serviceAccount: arbetern            # the server's service account
  podSelector:
    app.kubernetes.io/name: arbetern
  gatewayPort: 8081
image:
  repository: registry.example.com/arbetern/session
  digest: sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
```

Every session pod carries `app.kubernetes.io/name=arbetern-session` and `app.kubernetes.io/component=session`. In the server's namespace these labels are what the fence keys on: admission keeps them to session pods, and the NetworkPolicies select by them.

What it installs:

- **Admission rules** (ValidatingAdmissionPolicy; the chart refuses to render on a cluster without it). In a namespace of their own they cover every Job, Secret and pod there; in the server's namespace they cover session objects only, and Helm's objects, other Jobs, other Secrets and the server's own pods are left alone:
  - only the server's service account may create session Jobs, and it may create no other Job. A session Job is named `arbetern-session-...`, and runs exactly one container with exactly the pinned image, the session ServiceAccount, no service account token, no init or ephemeral containers, only `emptyDir` volumes and the Secret named after the Job, no Secret read through the environment, the RuntimeClass of its size or none, the two labels above on its pods and a pod deadline (`podActiveDeadlineSeconds`). With `containers.enabled` one init container is accepted beside it, the [container engine](CONTAINERS.md), and only as the chart renders it. In the server's namespace a Job counts as a session Job when the server creates it, when it is named `arbetern-session-...`, or when its pods would carry a session label;
  - a session Job's pod template cannot be changed afterwards, and no Job's pod template can take a session label;
  - the server's service account may delete session Jobs only;
  - only the server's service account may write session Secrets (named `arbetern-session-...`), and it may write no other Secret; each is of type Opaque and owned by the Job of the same name;
  - only the cluster's Job controller may create session pods, and only for a session Job (`jobControllerUser`; clusters whose controller manager does not use per-controller service accounts need `system:kube-controller-manager`). In the server's namespace a pod counts as a session pod when it carries either label, the `arbetern.io/session-hash` label by which the server finds a session's pods, or a session Job as its owner. Like its Job, a session pod mounts no Secret but its Job's and reads none through its environment;
  - session pods must pass what Pod Security `restricted` checks: run as non-root, no privilege escalation, no privileged container, all capabilities dropped, a `RuntimeDefault` or `Localhost` seccomp profile, no host namespaces or host ports, only `emptyDir` and Secret volumes, no sysctls, no Unconfined AppArmor profile and no SELinux user or role. In a namespace of their own, Pod Security `restricted` is enforced as well. The container engine is the one exception, to the first four: it runs as root and privileged, which is why it is accepted only in pods of a sandbox RuntimeClass. No Pod Security level admits it, so with `containers.enabled` a namespace of their own is held by these admission rules alone, as session pods in the server's namespace always are;
  - no pod gains or loses a session label after it is created, not through `pods/status` either, and the spec of a session pod cannot change, ephemeral containers included.
- **NetworkPolicies**: everything denied by default for session pods; egress allowed to cluster DNS on port 53 and to the gateway port of the server's pods. `egress.extraCIDRs` adds TCP 443 destinations, such as a package mirror. Nothing may connect to a session pod. In a namespace of their own the policies select every pod there; in the server's namespace they select pods by the two labels. DNS is admitted to one address, `egress.clusterDNS`, and to the `egress.dns` peers (by default the `k8s-app: kube-dns` pods). See [Network policy enforcement](#network-policy-enforcement).
- **A ResourceQuota** (`quota`). In the server's namespace it is scoped to pods that set `spec.activeDeadlineSeconds` on the pod (`Terminating`). Session pods always do: the template sets `podActiveDeadlineSeconds` and admission requires it. The server, oauth2-proxy, the planner and a Job of your own set no deadline on their pods and are not counted; a pod of yours that sets one is, and must then request CPU and memory and limit memory. Kubernetes does not let a scoped quota count ephemeral storage, so `quota.ephemeralStorage` applies to a namespace of their own only.
- **RBAC**: a Role in the sessions namespace that lets the server create, read and delete Jobs, create Secrets, and read pods and events. RBAC cannot limit reads by name, so in the server's namespace the server can read every Job and pod there.
- **Job templates**: a ConfigMap in the server's namespace, named `<release name>-job-templates`, with `light.json` and `code.json`. The server mounts it and fills in the Job name, the Job's deadline, the gateway address and the token Secret for each session.

### Network policy enforcement

The NetworkPolicies of `helm-sessions`, `helm-planner` and the server chart hold only where the cluster enforces NetworkPolicy. On EKS Auto Mode that takes the network policy controller, which a ConfigMap turns on for the whole cluster ([AWS: Use Network Policies with EKS Auto Mode](https://docs.aws.amazon.com/eks/latest/userguide/auto-net-pol.html)):

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: amazon-vpc-cni
  namespace: kube-system
data:
  enable-network-policy-controller: "true"
```

The NodeClass field `networkPolicy` decides what happens to pods no policy selects (`DefaultAllow`, the default, or `DefaultDeny`), and `networkPolicyEventLogs: Enabled` makes each node log every verdict.

What the policies rely on:

- **DNS.** Pods send their queries to kubelet's `clusterDNS`, normally the `.10` address of the Service network (for example `10.100.0.10`). EKS Auto Mode answers there with CoreDNS on every node and has no `kube-dns` pods or Service, so a rule that selects `kube-dns` pods admits nothing; only an `ipBlock` of that address does. `egress.clusterDNS` is that address. Left empty, the chart finds it at install: the `kube-dns` Service's address or, without one, the `.10` address next to the `kubernetes` Service. Where the chart is rendered without the cluster, as Argo CD does, set it. The NOTES print the address in use. With neither an address nor `egress.dns` peers the render fails, because a DNS rule without peers would admit port 53 anywhere.
- **The gateway Service.** Session pods reach the gateway through its Service. The EKS network policy controller admits a Service address only when the Service's selector contains every label of the rule's pod selector, and only when the Service port equals the container port. Keep `orchestrator.podSelector` to the labels the gateway Service selects on (`app.kubernetes.io/name`, `app.kubernetes.io/instance`); the server chart keeps the ports equal.
- **The node.** The EKS network policy agent admits traffic from the node's address, so kubelet probes pass ([AWS re:Post](https://repost.aws/articles/ARq5x53--OSPihwF3Y8C50wg/troubleshooting-kubernetes-network-policies-enforcing-policies-in-amazon-eks)). Whether a session pod can reach services on its node's address is not documented, so run no unauthenticated service on a `hostPort` or the host network of the nodes session pods use.
- **The load balancer.** An ALB with `target-type: ip` connects from its own addresses in the VPC, health checks included, not from the node. The bundled oauth2-proxy pods, which it reaches, are selected by no policy; a policy that selects them, or an ALB that skips the proxy (`console.authProxy.bypass`), needs the load balancer's subnets as `ipBlock` peers (`networkPolicy.consoleFrom` for the console port).

After enforcement starts, a session that checks in proves DNS and the gateway (a `session checked in` line of the `gateway` component in the server log), and `kubectl --namespace arbetern get policyendpoints` lists one object per policy the controller applied.

`sizes.light` and `sizes.code` set the resources of the two pod sizes, and `runtimeClassName` in each the RuntimeClass its pods run under: empty is the cluster's default runtime, and a sandbox runtime gives each pod a kernel of its own. `containers` adds a container engine to code sessions and needs such a RuntimeClass for them ([CONTAINERS.md](CONTAINERS.md)). `nodeSelector`, `tolerations` and `affinity` place session pods; a non-empty `nodeSelector` is also enforced by admission. `podActiveDeadlineSeconds` (one day) is each pod's own deadline, a backstop behind the Job's; keep it above the longest session.

## How the server chart fits

The two releases must agree on five values. The server chart's NOTES print them after an install. With session pods in the server's namespace, the first two rows name that one namespace:

| Server chart (`helm/`) | `helm-sessions` |
|---|---|
| `sessions.namespace` | `namespace` |
| the release namespace | `orchestrator.namespace` |
| `serviceAccount.name` | `orchestrator.serviceAccount` |
| `sessions.gateway.port` | `orchestrator.gatewayPort` |
| `sessions.jobTemplates.configMap` | `<helm-sessions release name>-job-templates` |

Also:

- `orchestrator.podSelector` must match the server's pods, and `sessions.podSelector` of the server chart must match the labels of session pods (the default does). In the server's namespace it must include `app.kubernetes.io/name: arbetern-session` or `app.kubernetes.io/component: session`, the labels admission keeps to session pods; the render fails otherwise.
- The server's NetworkPolicy admits the gateway port only from session pods in the sessions namespace, and the console port only from `networkPolicy.consoleFrom`, or from the bundled oauth2-proxy when that is empty. With neither, the console port admits every source. Traffic from the pod's own node, kubelet probes included, is always admitted. It needs a CNI that enforces NetworkPolicy ([Network policy enforcement](#network-policy-enforcement)).
- The server pods stay in `ContainerCreating` until the Job-templates ConfigMap exists.
- A different service account name or namespace on either side makes every session fail to start, because admission accepts Jobs from exactly one account.

## Reading a session in the console

**Sessions** lists the sessions open now and, per UTC day, the ones that ended. You see your own and, under **Shared with you**, the ones other people [shared](#shared-sessions) with you; a `state_viewer` sees everyone's. When a dashboard names its `viewers`, its render sessions are shown only to them and to state viewers, even to someone who has a session's address.

A session's page shows:

- **Under the title**: the state in words, such as starting, working on a request, waiting for an approval or ready for the next request, and for an ended session when and why it ended. The detail the cluster gave when something went wrong is shown below it.
- **This session**: who opened it and when, where it comes from (a thread, a workflow, a project), the sessions it [draws on](#sessions-that-know-each-other) and the Slack threads it wrote in, who sent the request in progress or the last one, when it closes, the requests and steps so far and the step limit, **Model use** (calls, tokens in, out and read from the cache), about how many tokens of every call are instructions and tool definitions, how often the conversation was [summarised](#what-every-model-call-carries), the cost, and the **Pod**, which is the Job name. No pod means no Job was created.
- **Files**: what the session [handed over](#attachments), and what it [had not pushed](#changes-that-were-not-pushed) when it ended, each with its size and the time it is kept until. A file whose time is over stays listed, without its link.
- **People**: the opener, who has the session open now and, on a shared session, everyone it is shared with and what they are doing.
- **What it can reach**: each integration with **Read** or **Read and write** (the ceiling), and under it whether the session has read or written there.
- **How it was set up**: whether the planner, the skills the request named, the default or the run's descriptor produced it, and notes on why something was left out, for example a planner that did not answer in time. What was put together for this request (the model, the pod size, the context about the asker, the brief, the skills and tools offered) is shown apart from the built-in instructions every session of its kind gets. The model is shown by name with how it was chosen: picked by the planner, chosen by the person, named by the run's descriptor, or the default.
- **The transcript**: every request with its steps and answers, and any write waiting for an approval. A subagent of a workflow task is one line among the steps, with its state and time, and opens to what it was asked, its own steps and its answer. Under the opening request of a thread or console session, the console calls the planner the inference model and shows its two calls, the one that picked the model and the pod size and the one that prepared the request: how each went, how long it took, what it read, what it answered and the text the session was given. Only the opener and a `state_viewer` see this part, since it carries the opener's earlier requests from other conversations.

A step of the transcript opens to what it ran: the arguments the tool was called with, and for a shell command its exit status, next to the tool's name and its times. The line of a tool that runs in the session's workspace says the command, search pattern, file or address without being opened. What is kept of a call:

- At most 16 arguments, each as text cut at 2,000 characters. Credentials and personal data in them are replaced by placeholders, as in the [audit log](ACCESS.md#audit-log).
- The arguments of a tool the gateway serves are kept by the rules of the audit log: content by its shape, SQL by its fingerprint. A value of that kind longer than 2,000 characters reaches the gateway shortened, so it shows as `<over 2000 chars redacted>` in place of a shape or fingerprint that would not be its own. These are the arguments the session's pod reported: the audit log stays the record of what the gateway served.
- A [sensitive](SENSITIVE.md) tool's arguments are not kept, and neither is any argument once the session has read sensitive data.
- What a tool returned is not kept, apart from the error of a call that failed.

A session whose pod runs an older session image shows only the tool and its times.

The box that starts a session, on the **Overview** and **Sessions** pages, has a model picker. **Auto model**, the default, leaves the choice to the planner; any other entry starts the session on that model. Inside a session the box you write in names the model the session runs on, which cannot be changed. In Slack the model is named in small print under each answer.

The opener, or the person a request runs for, can stop a running request from here. On a shared session the page also lists everyone it is shared with, those who have it open first with what they are doing, shows the requests waiting for their turn, names who must approve a write that waits for an answer, and offers the box to write in to the opener and collaborators.

## A session pod's log

After its check-in, a session pod writes a line when a turn starts and ends, when a subagent does, for each tool call and its result, and for each note the session records, such as a refused permission, a command stopped for memory, a model call that is tried again or a conversation that was summarised. The model's text is not written there; the transcript keeps it. Each line is one JSON object, as [LOGGING.md](LOGGING.md) describes, and carries the session's id, so the pod's lines and the server's lines about the same session are found by one search.

```json
{"time":"2026-01-12T09:14:03.118Z","level":"INFO","msg":"session checked in","component":"supervisor","session":"arb_5f0c…"}
{"time":"2026-01-12T09:14:04.902Z","level":"INFO","msg":"turn started","component":"supervisor","session":"arb_5f0c…","turn":"task-1"}
{"time":"2026-01-12T09:14:09.310Z","level":"INFO","msg":"tool called","component":"supervisor","session":"arb_5f0c…","turn":"task-1","tool":"arbetern_get_pull_request"}
{"time":"2026-01-12T09:14:10.004Z","level":"INFO","msg":"tool done","component":"supervisor","session":"arb_5f0c…","turn":"task-1","tool":"arbetern_get_pull_request"}
{"time":"2026-01-12T09:14:31.557Z","level":"INFO","msg":"note","component":"supervisor","session":"arb_5f0c…","turn":"task-1","detail":"the model call failed (...); attempt 2 is scheduled"}
{"time":"2026-01-12T09:15:02.740Z","level":"INFO","msg":"turn ended","component":"supervisor","session":"arb_5f0c…","turn":"task-1","outcome":"succeeded","steps":4}
```

A line about a subagent of the turn carries its number in `subagent`. A failed tool call is a `tool failed` line at `WARN` with the error in `detail`. An `engine output` line is one of opencode's own warnings and errors, in `line`, for example `mcp connect failed` when it could not reach the gateway's tools. opencode logs nothing about turns at any level. In a code session with a container engine, the `containers` container logs the engine's own lines, also as JSON.

Read it with `kubectl --namespace arbetern logs job/arbetern-session-<id>` while the Job exists; a finished Job is removed after `ttlSecondsAfterFinished`. The chart's `logging` block sets the format and the level.

## When a session does not start

Work from the outside in. The commands assume session pods run in `arbetern`, next to the server; with a namespace of their own, use its name (for example `arbetern-sessions`) for the Jobs, pods and events.

1. **What the person saw.** "I can't start another session right now" is a limit (`SESSIONS_MAX_OPEN` or `SESSIONS_MAX_PER_PERSON`). "I couldn't start a session for this" followed by a detail is a start failure; the detail is the cluster's own message with addresses removed.
2. **The session's page.** No **Pod**, or "Not started yet" there: the Job was not created. Look at the detail and at the server log.
3. **The server log.**

   ```sh
   kubectl --namespace arbetern logs deployment/arbetern | jq -c 'select(.component == "sessions" or .component == "gateway")'
   ```

   A `session checked in` line of the `gateway` component means the pod reached the gateway. No such line for a session means the pod never got that far.
4. **Is the server allowed to create Jobs?**

   ```sh
   kubectl auth can-i create jobs.batch --namespace arbetern \
     --as system:serviceaccount:arbetern:arbetern
   ```

   `no` means the `helm-sessions` RBAC names a different service account or namespace.
5. **Did admission refuse the Job?** The refusal text is in the session's detail and names the rule, for example "session Jobs must run exactly one container, with the image ...". The usual cause is that the server and `helm-sessions` disagree about the service account or its namespace.
6. **Is there a Job without a pod?**

   ```sh
   kubectl --namespace arbetern get jobs,pods -l app.kubernetes.io/component=session
   kubectl --namespace arbetern describe job arbetern-session-<id>
   kubectl --namespace arbetern get events --sort-by=.lastTimestamp
   ```

   `exceeded quota` is the ResourceQuota. A refusal saying that pods are created only by the Job controller means `jobControllerUser` does not match your cluster.
7. **Is the pod pending?** `ImagePullBackOff`: the nodes cannot pull the session image, or its digest or tag is wrong. `Pending` with no node: nothing fits the size's requests, or the `nodeSelector` matches no node. A pending pod keeps its session for the start deadline plus the start grace.
8. **Is the pod running but not checked in?**

   ```sh
   kubectl --namespace arbetern logs job/arbetern-session-<id>
   ```

   `ARBETERN_GATEWAY_URL is not set` or a connection error means the pod cannot reach the gateway: check `sessions.gateway.url`, the egress NetworkPolicy's `orchestrator.podSelector` and `gatewayPort`, and the server's NetworkPolicy. A `lookup ...` error that ends in `i/o timeout` means DNS is blocked: the egress NetworkPolicy's DNS rule must name the address in kubelet's `clusterDNS` (`egress.clusterDNS`, [Network policy enforcement](#network-policy-enforcement)). An `unauthorized` answer means the session had already ended when the pod arrived.
9. **Does the pod wait at check-in?** It is held while the harness is compiled, at most the plan timeout plus 15 seconds. A planner that is down costs nothing here; a planner that is slow costs up to `PLANNER_PLAN_TIMEOUT`.
10. **Is there a session without a Job?** A person's session gets its Job only once the planner's route answered, so for up to `PLANNER_ROUTE_TIMEOUT` (15 seconds) a `starting` session shows **Pod** as "Not started yet". The `planner call` lines of the server whose `kind` is `route` say how long routes take, in `duration`.

Finished Jobs are removed after `ttlSecondsAfterFinished` (300 seconds), so look soon after the failure or raise that value while you debug.
