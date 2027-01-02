# State backend (S3)

arbetern keeps no state on local disk. Everything a restart must survive
lives in one S3 bucket named by `S3_BACKEND_ARN`, and each server pod holds
only an in-memory cache of it. Any replica can serve any Slack event, console
request or session pod; a replica that dies loses nothing, and a new one is
ready as soon as it has loaded the bucket.

```
S3_BACKEND_ARN=arn:aws:s3:::acme-arbetern-state/prod
```

The value may be a bucket ARN, an `s3://bucket/prefix` URI or `bucket/prefix`.
The bucket's region is detected at boot. Credentials come from the default
AWS chain (IRSA on EKS, static keys, profile) — see [AWS.md](AWS.md) for the
IAM policy. The server refuses to start without the bucket.

`S3_BACKEND_ARN=memory` keeps the state in the process instead. It is for a
local run: everything is lost on exit and replicas would not share it.

No tool can reach this bucket: the S3 object tools refuse it by name, whatever
the access policy and the IAM role allow.

## Layout

| Prefix | Contents |
|---|---|
| `policy/guardrail.json` | The [access policy](ACCESS.md). One document; every save is a conditional write on the version it was edited from |
| `audit/<YYYY-MM-DD>/<instance>-<time>.jsonl` | The [audit log](ACCESS.md#audit-log): one JSON line per tool call, clone, push, refusal, confirmation, policy save and API key change, written every 10 seconds by each replica, grouped by UTC day |
| `api-keys/<id>.json` | One [API key](ACCESS.md#api-keys): its name, permission set, who created it and when, when it was last used, and the SHA-256 of its token. The token itself is stored nowhere |
| `sessions/<id>.json` | One [session](SESSIONS.md)'s record: kind, opener, state, the harness it runs with, its grant, usage (model calls, tokens and their cost, tool calls) and the SHA-256 of its token. The gateway admits a pod only while the token it presents hashes to this record |
| `sessions/<id>/events/<seq>.json` | The session's events in order (what was asked, model steps, tool calls, answers), in batches named by their first sequence number. The console's session page reads these |
| `sessions/<id>/inference/<time>-<id>.json` | One call the [planner](PLANNER.md) made for the opening request of the session, its route or its plan: what it read, what it answered, how long it took and the text the session was given. The console's session page reads these |
| `sessions/<id>/state/<name>` | Small values the tool calls of one session share, and the lease that makes its writes to repositories run one at a time |
| `sessions/<id>/confirm/<id>.json` | One confirmation asked of a person: the tool, the summary shown, a hash of the arguments, the time it can be answered until and the answer |
| `sessions/<id>/attachments/<name>` | A file the session [handed over](SESSIONS.md#attachments), such as a recording, a screenshot or a report, as it was sent, or the patch of [changes it had not pushed](SESSIONS.md#changes-that-were-not-pushed) when it ended. Carries the object tag `arbetern-retention=attachments`, by which the bucket [removes it](#what-the-bucket-removes). Only a session that has one of these has this folder |
| `sessions/<id>/presence/<instance>.json` | Who follows a [shared session](SESSIONS.md#shared-sessions) through one replica right now. That replica rewrites it every 10 seconds while someone is connected and deletes it when nobody is; one left behind by a replica that died is ignored after 30 seconds and removed after 5 minutes |
| `inbox/<person>.json` | The newest 50 notices of one person: a session shared with them, a write waiting for their approval, an answer to their request. The console and the desktop app read it as a stream |
| `desktop/devices/<id>.json` | One [desktop device](ACCESS.md#desktop-devices): the person it signs in as, its name and app version, when it was linked and last used, when its sign-in ends, and the SHA-256 of its two tokens. The tokens themselves are stored nowhere |
| `desktop/codes/<hash>.json` | A one-time sign-in code waiting for the desktop app to redeem it, stored under its hash with the person and the PKCE challenge. Removed when redeemed; one that was never redeemed is swept after 10 minutes |
| `session-keys/<hash>.json` | Maps a conversation key (a Slack thread, a console conversation) to its open session, so a follow-up reaches the same session from any replica. Written with a conditional write once the session's record exists, so replicas that open the same conversation at the same moment end up with one session |
| `session-branches/<hash>.json` | The branches a conversation created, at most 200: the only ones its sessions may push to or commit onto. Without it a later session of the conversation opens pull requests into them instead |
| `session-threads/<hash>.json` | The sessions of one Slack thread, at most 50: those that answered in it and those that posted there from elsewhere, which are kept longest. A new session in the thread is [told about them](SESSIONS.md#sessions-that-know-each-other). Holds ids and times, no text |
| `session-index/open.json`, `session-index/done/<YYYY-MM-DD>.json` | Summaries of the open sessions, and of the sessions that ended on each UTC day. The Sessions page lists from these |
| `session-asked/<person>/<session>/<id>.json` | One marker for each confirmation that waits for a person, holding the time it can be answered until. The console reads a person's folder to list everything they are asked, across their sessions. Removed when the confirmation is answered or its time runs out; one left behind by a replica that stopped is removed the next time the folder is read |
| `workflows/<label>/<id>.json` | Workflow descriptors including run history, and the items a workflow with `items.once` has started on |
| `dashboards/<label>/<id>.json` | Dashboard descriptors including the latest data or markdown |
| `projects/<id>.json` | [Project](PROJECTS.md) descriptors: goal, skills, repository (or owner and repository patterns), signal, session settings, limits, status and the latest statistics |
| `project-state/<id>/ledger.json` | A project's work record: scan cursors, tasks with their sessions, pull requests and follow-up rounds, candidate error groups or metric series with redacted samples, per-error history, totals and daily counters. Changed only by conditional read-modify-write, one transition at a time |
| `project-state/<id>/memory.json` | Project memory: notes from admins, sessions and pull request reviews that go into every work order |
| `skills/<id>.json` | Stored skills. The built-in skills are part of the binary and are not in the bucket |
| `mcp/<id>.json` | [MCP connectors](MCP.md), including literal header values |
| `user-context/assistant/<user>.json` | Per-person memory: the turns a person had with the assistant (`{"entries":[{id,at,c,q,a}]}`, `c` = channel), keyed by Slack user id |
| `user-profiles/<identity>.json` | The same person's turns merged across the identities they are recorded under, the counts taken from them and the profile the planner writes about the person. Safe to delete, rebuilt on the hour |
| `context/organization.json` | What arbetern remembers of the organization as a whole: the counts over everyone's turns, the people and the channels with remembered turns, the newest turns, the organization's repositories, and the summary the planner writes from those repositories and from what was asked in public channels. Safe to delete, rebuilt on the hour |
| `context/organization-about.json` | What an access admin wrote about the organization, with who wrote it and when. Every new session is told it. The rebuild reads it and never writes it, so deleting it removes the text for good |
| `context/channels/<channel>.json` | The same for one Slack channel: the turns asked in it, the counts taken from them and the summary the planner writes of the channel. Safe to delete, rebuilt on the hour |
| `subscriptions/<person>.<provider>.json` | One person's [subscription](SUBSCRIPTIONS.md) at an AI provider: its pod, the SHA-256 of its token, how far the plan is used as the provider last reported it, until when it is left alone and why, and its usage by day for 30 days. The token itself is only in the pod's Secret. Deleting the object disconnects the plan: its pod is removed within minutes |
| `gateway/<person>.json` | The [MCP clients](GATEWAY.md) one person connected: the name and version each gave, when it was first and last used, and how many calls it made by day and integration for 30 days. Never what was read, and never a sign-in. Removed once none of them was used for 30 days |
| `preferences/<person>.json` | What one person picked for the console: the theme, and light, dark or system. Written when they change the pick, read when the console opens, in a browser or in the desktop app |
| `billing/usage-YYYY-MM.json`, `billing/recent.json` | Usage ledger: tokens and cost by label, source, person, model and workflow, for the month and for each of its days |
| `metrics/perf-YYYY-MM.json`, `metrics/recent.json` | Performance series: latency histograms and outcome counts, for the month and for each of its days. Carries no identity |
| `pulls/YYYY-MM.json`, `pulls/sync.json` | The pull requests arbetern opened, by the month they were opened in: title, repository, whom or what each was opened for, its size and when it was merged or closed. `sync.json` says how far they follow GitHub. Safe to delete as a whole, read from GitHub again within minutes |
| `queue/<topic>/<task>.json` | Deferred work waiting to run (see below). A `user-context` task carries the turn it is about to write, so until it is processed the same conversation text lives here as well as under `user-context/` |
| `journal/<kind>/<target>.json` | Work that is running right now, one object per in-flight item, removed when it ends (see below) |
| `gitops/<kind>.json` | Status of the last GitOps reconcile, shared with every replica |
| `catalog/manifest.json` | What the catalog search index currently holds |
| `budgets/lookup-rows/<caller>/<hour>.json` | How many database rows one caller looked up in that hour, for the [lookup budget](DATABASES.md#lookup-budget). The caller is a hash, and the object holds a count only |
| `locks/scheduler`, `locks/workflows/…`, `locks/dashboards/…`, `locks/projects/…` | Leases (see below) |

## What the bucket removes

arbetern deletes what it has no more use for: finished queue tasks, journal
entries, markers of presence and of waiting confirmations, and the memory of a
person who has been silent for 30 days. It never deletes a session's record,
its events or the audit log. Everything else that leaves the bucket leaves
through its lifecycle rules, which S3 applies about once a day:

| Rule | What it removes | After | Chart value |
|---|---|---|---|
| `housekeeping` | In the whole bucket: the older versions of objects that were replaced or deleted, the delete markers nothing stands behind any more, and the parts of uploads that never finished | 14 days for a version, 7 for an upload | `crossplane.bucket.retention.noncurrentVersions`, `incompleteUploads` |
| `attachments` | The files sessions handed over: the objects under `sessions/` that carry the tag `arbetern-retention=attachments` | 7 days, and what is left of them as an older version a day later | `sessions.attachments.retentionDays` |
| `lookup-budgets` | `budgets/`: hourly counters, of no use once their hour is over | 7 days | `crossplane.bucket.retention.lookupBudgets` |
| `audit` | `audit/` | Never, until you set the days | `crossplane.bucket.retention.audit` |
| `sessions`, `session-index`, `session-threads` | `sessions/`, `session-index/done/` and `session-threads/`: the records and the events of sessions, the lists of ended ones, and which sessions belong to a Slack thread | Never, until you set the days | `crossplane.bucket.retention.sessions` |

A bucket that keeps versions needs the first rule more than it seems to:
arbetern deletes objects all day (queue tasks, leases, markers), every such
delete leaves a marker behind, and a listing has to pass every marker that was
never cleared.

With `crossplane.bucket.enabled` the server chart writes these rules itself,
through Crossplane, together with the bucket's other settings: no public access,
encryption at rest, versioning and, where you name a bucket for them, access
logs. A bucket that already exists is taken over as it is, and nothing is ever
deleted with the release. With `crossplane.bucket.lifecycleOnly` it writes the
rules alone, for a bucket that is managed elsewhere: see
[AWS.md](AWS.md#the-bucket-from-crossplane).

A bucket you manage yourself needs the rules from you. arbetern counts on two
of them. One removes the parts of uploads that never finished: a file of more
than 8 MB goes up in parts, and a server that stops under way leaves them
behind. The other is `attachments`, since a prefix alone cannot name the files
of every session:

```json
{
  "ID": "attachments",
  "Status": "Enabled",
  "Filter": {"And": {"Prefix": "prod/sessions/", "Tags": [{"Key": "arbetern-retention", "Value": "attachments"}]}},
  "Expiration": {"Days": 7},
  "NoncurrentVersionExpiration": {"NoncurrentDays": 1}
}
```

The server stops serving a file once its days are over, whether or not the
bucket has removed it yet, so without the rule the files only take up space.

## What is sensitive in the bucket

- `sessions/<id>/events/` holds what people asked, the model's text and answers,
  what each tool was called with ([shortened and redacted](SESSIONS.md#reading-a-session-in-the-console))
  and the error text of failed tool calls. Tool results themselves are not
  stored there.
- `sessions/<id>/inference/` holds what the planner read for the opening
  request, once for its route and once for its plan: the request, the newest
  part of its thread, up to three of the person's earlier requests from any
  conversation, its answer and the text the session was given. Records written after the
  session first reads a sensitive integration, and plans whose thread holds
  arbetern's own earlier messages, are kept without their text. The plan for a
  session's first request is usually made before any tool call, so it keeps
  its text.
- `sessions/<id>/attachments/` holds the files sessions handed over and the
  patches of what they had not pushed. A screenshot or a recording shows what
  the session saw, a report or a log holds what it read, and a patch holds
  source code. Of a session that has read a sensitive integration none is
  stored.
- `audit/` holds every tool call's arguments, cut at 2,000 characters with
  credentials redacted. Arguments that carry content rather than control data
  (sheet rows and ranges, Drive file names, knowledge-base search terms) are
  recorded as their shape only, for example `<3 items redacted>`.
- `mcp/` holds connector headers that were entered as literal values.
- `inbox/` holds the titles of sessions and the first 140 characters of answers.
- `user-context/`, `user-profiles/`, `context/` and `queue/user-context/` hold
  questions and answers. `user-profiles/` also holds what the planner wrote
  about each person, and `context/` what it wrote about each channel and about
  the organization.

Read access to the bucket is read access to all of that. Keep the bucket
private to the server's IAM role and encrypt it. The results of
[sensitive integrations](SENSITIVE.md), and the text of every session that read
them, are not in it.

## Browsing the state

The console's **Stored state** page is a read-only view of the state (API `/api/backend`):
the objects laid out as folders, an object viewer that masks secret-looking
values, and a sample of the vector index. It takes the `state_viewer` role
(access admins hold it too); everyone else gets 403. Reads are capped at 1 MiB
per object and served with `Cache-Control: no-store`.

It lists one folder at a time, 500 names to a page, so a large folder cannot
hide the others. S3 keeps no totals: how much a folder holds is counted in the
background by listing all of it, eight folders at once at most. Each replica
keeps a listing for 30 seconds and a count for ten minutes, for all viewers. A
count that fails partway or takes over five minutes is shown as a lower bound
(`12,000+`).

The object viewer masks fields whose name suggests a credential (token, secret,
password, API key, private key, cookie) or a stored hash, and every connector
header. The rest is shown as stored.

A person's own memory needs no role. The **Profile** page (API
`/api/me/context`) reads only the documents keyed to the identities the request
signed in as, so anyone can read their own remembered turns. What is remembered
across people is on the **Context** page, which shows each person as much of it
as [they may read](#shared-context).

## Per-person memory

Every finished turn of a person's request is appended to
`user-context/assistant/<user>.json`. When the person opens a session, arbetern
recalls three of their earlier requests to resolve the new one: the latest and,
with an S3 Vectors index, the two closest to the question; without one, the
latest three. The [planner](PLANNER.md) reads them, questions only and oldest
first, to resolve what the new request refers to; the session is not handed
them, and a follow-up in a running session needs none: it goes to the session
as written. The written profile below goes to every session the
person opens, with or without a planner. Without a planner the earlier requests
are recorded and shown on the Profile page but not used. A person's memory is
shown to that person and to state viewers, and never handed to another person's
session. What they asked in a public channel also counts into the
[shared context](#shared-context) of that channel and of the organization.

Limits: a document keeps 50 entries (200 with a vector index), questions are cut
at 800 characters and answers at 1,200, and a document that has had no new turn
for 30 days is removed by an hourly sweep on the replica holding the scheduling
lease.

`user-profiles/<identity>.json` merges a person's turns across the identities
they were recorded under (a Slack user id, an email address) and adds counts
taken from the turns: channels and repositories they keep touching, first and
last turn, active days. It is built in three layers:

| Layer | When | What it does |
|---|---|---|
| Incremental | On every recorded turn, in the `user-context` queue task | Merges the new turn into the cached profile inside a conditional write |
| Rebuild | At start and every hour, on the replica holding the scheduling lease | Re-derives every profile from the memory documents, writes only the ones that changed, asks the planner for the written profiles that are due and deletes the ones whose documents are gone |
| On read | A `/api/me/context` request that finds no cached profile | Builds the profile live and caches it in the background |

The written profile is up to 1,200 characters of plain text on what the person
works on and how they like their answers. The planner writes it from the one it
wrote before and up to 20 of the person's newest requests, each cut to 160
characters and without the answers. One rebuild asks for at most
`PLANNER_PROFILES_PER_HOUR` of them (6), rewrites one only when the person has
had new turns and it is at least six hours old, and stops asking after three
failures in a row. Without
a planner, or while the planner does not answer, none is written and the ones
already stored stay as they are. See [PLANNER.md](PLANNER.md#the-profile-of-a-person).

A profile holds at most 300 turns and 256 KiB, dropping the oldest. Deleting
the whole `user-profiles/` prefix is supported; it costs one rebuild, and the
written profiles start again from the stored turns.

## Shared context

The same rebuild then puts everyone's turns together, by where they were asked.
It runs when a replica takes the scheduling lease, so the first start after an
upgrade fills it in from everything that is remembered, and then every hour.

| Document | What it holds |
|---|---|
| `context/channels/<channel>.json` | One Slack channel: the turns asked in it, newest first, how many people asked, the counts taken from the turns (repositories named, first and last turn, active days, busiest hour) and a written summary of what the channel is for |
| `context/organization.json` | Everything together: the same counts over every turn, how many turns were asked in public channels, in other channels, in direct messages and in the console, the people and the channels with remembered turns, the newest turns, the organization's repositories and a written summary of what the organization is and what its people ask for |

A direct message is a person's own and gets no channel document. The counts are
written first, so they show before any summary is asked for. The planner then
writes the summaries that are due, the busiest channels first and the
organization's after them, under the same limits as a person's profile and with
a count of `PLANNER_PROFILES_PER_HOUR` of its own, one of which is kept back
for the organization in a pass that finds its summary due. A document keeps at most
300 turns and 256 KiB, a channel nobody's turns name any more loses its
document, and a pass that could not read every person leaves the shared
context as it stands. Deleting `context/organization.json` and
`context/channels/` costs one rebuild.

The organization's repositories are the ones arbetern's GitHub access reaches,
asked for once a day: the name, the description, the main language and the
last push of each, with how many turns in public channels link to it. Archived
repositories are left out, and a deployment without GitHub access lists none.

A summary of the organization written from its newest turns alone would retell
its busiest channel. It is written from four things instead:

- what an access admin wrote about the organization, when one has
- the repositories, the most asked about first, at most 30
- each public channel with a name, the busiest first, at most 10, with how much
  was asked in it and what its own summary says
- 20 turns asked in public channels, the newest of each channel in turn

Each of the two lists stops at 3,000 characters, on a whole line, so the last
repositories of a long list are left out.

It is written again, six hours after the last time at the earliest, once any of
the four changes. What the access admin wrote does not wait: the first pass
after the text is changed or removed writes the summary again, whatever its
age. Until then the **Context** page says the summary is written from things as
they stood then. A summary that rested on the removed text alone, with no
repository and no request in a public channel to write it from, is removed
with the text.

### What sessions are told about the organization

The summary is arbetern's own reading of what it was asked, and anyone who
writes in a public channel shapes it. So no session is told it. Sessions are
told what an access admin writes on the **Context** page under
**Organization**: up to 4,000 characters, kept in
`context/organization-about.json`, and put into the context of every new
session, whoever or whatever starts it, within a minute of the change. The form
starts from arbetern's summary, for the admin to correct. A change names the
text it was made from, and is refused when another admin has changed the text
since, so nobody overwrites what they have not seen. Writing and removing the
text are recorded in the [audit log](ACCESS.md#audit-log) without the text.

Every session is also told how the deployment is set up: the console's address,
where workflows, dashboards, projects and skills are defined, the session limits,
the models and the integrations. None of that is stored in the bucket. The server
writes it from its own configuration when it starts, so it changes with the
deployment's values and a restart, and it holds no credential and nothing of the
infrastructure. See the [README](../README.md#context-what-a-session-knows).

Whether everyone can read a channel is what Slack says of it, asked once a day.
When Slack cannot be asked, what it said of the channel before stands; a channel
it has never answered for counts as not public until it does.
From that follows what is shown, on the **Context** page and through
`/api/context`:

| What | Who reads it |
|---|---|
| The organization's summary and counts | Everyone who may use the console. The summary is written from the repositories and from what was asked in public channels only, and the repositories counted are those named there |
| The organization's repositories, with the description GitHub holds of each | Everyone who may use the console, whether or not the access policy grants them `github` |
| What an access admin wrote about the organization | Everyone reads it. Access admins write and remove it |
| A public channel: its summary, its counts and what was asked in it | Everyone |
| Any other channel | State viewers. Everyone else is told only how many such channels there are |
| The list of people arbetern remembers, with how much each asked | Everyone |
| A person's profile | That person, and state viewers |
| The newest requests | A person's own and those asked in public channels; all of them for state viewers |

## How the cache works

Object storage is the only source of truth, each replica keeps a hot copy in
memory, and ETags replace explicit invalidation.

- **Write-through.** Every mutation is written to the bucket first and only
  then applied to the cache, so a crash between the two leaves the bucket
  correct and the cache merely stale.
- **Conditional writes.** Writes carry the cached ETag (`If-Match`) and new
  documents use `If-None-Match: *`. A write that loses a race against another
  replica fails with a conflict; the registry re-reads the document and
  re-applies its change, so an edit made in the console while a workflow run
  was recording its log is never overwritten.
- **Reconciliation.** Every 30 seconds each replica lists its prefixes (one
  request per registry, ETags included), fetches only the documents whose
  ETag changed and evicts the ones that disappeared. A change made on one
  replica is visible on the others within that window. The console marks what
  it reads in the 45 seconds after its own change, and the replica answering
  such a read reconciles that registry first, so people see what they saved
  whichever replica answers. Objects whose key does
  not have the descriptor shape (`<label>/<id>.json` or `<id>.json`) are
  ignored, and an object that fails to decode is logged once and left alone
  until its ETag changes.
- **The access policy** is re-read every 30 seconds by each replica; the
  replica that took a save uses it at once. API keys are reconciled on the
  same interval, so a key disabled or deleted on one replica is refused by
  the others within that window.
- **Sessions are not cached.** A session's record is read from the bucket and
  changed by conditional write on every step, so any replica can serve any
  pod and two replicas cannot both apply the same transition.
- **Billing and metrics merges.** Usage events and performance samples are
  buffered in memory and merged into their stored month aggregate with a
  conditional write — every 15 seconds for usage, every 20 for performance.
  Several replicas recording at once fold their samples into the same object
  without losing each other's.
- **The pull request ledger** follows GitHub every two hours. The leader reads
  the pull requests that changed since the last sync began, and those of the
  day before it again, since GitHub's search can show a change late. The other
  replicas read the months it wrote within 30 seconds, and the console's Git
  tab is always answered from memory. A sync that fails is tried again after
  five minutes, and the tab says so.

## Replicas and leases

Scheduled work must run exactly once, so it is gated by a lease object held
with conditional writes:

- `locks/scheduler` — one replica at a time runs workflow schedules, dashboard
  syncs, project ticks, GitOps reconciles, the pull request sync, the session
  sweep (idle, lifetime and start-deadline rules, every 30 seconds), the
  memory sweep, the recovery sweep, the [catalog search](#catalog-search) sync,
  the upkeep of the [subscription](SUBSCRIPTIONS.md) pods and the removal of
  [MCP clients](GATEWAY.md) that are no longer used. The lease lasts 30 seconds
  and is renewed while the replica lives; when it stops renewing, another
  replica takes over, and a graceful shutdown releases the lease immediately.
- `locks/workflows/<label>/<id>` and `locks/dashboards/<label>/<id>` — taken
  for the duration of one run or sync, so a manual "Run now" handled by one
  replica cannot overlap a scheduled run on the leader. They expire 90
  seconds after a crash.
- `locks/projects/<id>` — the same for one project tick.

Followers still accept every write (a workflow edited in the console, a GitOps
`sync now`); the leader picks the change up on its next reconciliation and
starts or stops the corresponding schedule.

Slack events, the console and session pods are served by every replica.
Session pods reach the gateway through a Service, and nothing about a session
depends on which replica answered its last request. The chart therefore
defaults to two replicas.

The GitOps reconcile runs only on the leader; it writes its status to
`gitops/<kind>.json` after every run, and the status endpoint of every
replica serves that object. A `running` flag older than ten minutes is
treated as stale.

## Deferred work

Anything a requester should not wait for is handed to a queue kept in the same
bucket under `queue/<topic>/`. One task is one object; the key starts with the
enqueue timestamp, so a plain list is oldest-first.

A worker runs on **every** replica, not only the leader. Claiming a task is a
conditional write on the task object itself: the worker reads it, stamps its
own instance and a lease expiry, and writes it back with `If-Match`. Exactly
one replica's write can succeed, so the claim is the lock. A task whose lease
expires (the replica died mid-handler) becomes claimable again. Enqueuing also
nudges the local worker, so a task usually starts within milliseconds.

One listing covers the whole `queue/` prefix, and an idle queue backs its
polling off from 5 to 30 seconds. A task enqueued on another replica therefore
waits at most one poll. Each replica works on up to four tasks of a topic at a
time, and a long task delays neither the next listing nor the other topics.

| Topic | Mode | What it defers |
|---|---|---|
| `user-context` | at-least-once, 4 attempts | Writing a finished turn into the person's memory, indexing its vector, and folding it into their profile. Retries are safe: the entry id travels with the task, so a redelivered task recognises the write it already made |
| `workflow-run` | at-most-once | Manual "Run now", event-triggered (`on_success` / `on_failure`), catch-up and resumed runs. The task is dropped the moment it is claimed. The per-workflow lease still prevents two replicas running the same workflow at once |
| `project-tick` | at-most-once | A project's manual "Run now". A tick starts sessions, and a replayed tick could start a second one for the same task, so a lost tick is left to the next scheduled one |

A failed at-least-once task is rescheduled with exponential backoff (30s
doubling to 15 minutes) and dropped once its attempt budget is spent. A task
that cannot be decoded is dropped on sight, and a task for a topic this binary
does not know is left alone, so a rolling deploy hands it to the replica that
does.

## Recovering interrupted work

A lease says who *may* run something. It says nothing about what *was* running
when a server pod was killed.

**Sessions** need no recovery of their own: a session's pod is not part of the
server, its record is in the bucket, and its pod keeps polling the gateway,
which every replica serves. A server rollout does not end open sessions.

**Workflow runs** are tracked in `journal/workflow-run/<label>/<id>.json`. The
entry, which keeps the run's inputs and the item it took, is written when a run starts and deleted when it ends, and its holder
rewrites it every 20 seconds. An entry whose heartbeat has been silent for two
minutes is a run whose replica went away, and the replica holding the
scheduling lease sweeps for those once a minute and starts the run again
through the `workflow-run` queue topic. The lease of the interrupted run has
expired by then, a schedule that comes due in between gives way to the resumed
run, and workflows that follow this one wait for the resumed run's result. The
bounds:

- **Attempts.** A run is started at most twice. Past that it is abandoned and
  written into the workflow's history as interrupted.
- **Age.** A run is resumable for one hour from when it first started.
- **Volume.** One sweep resumes at most eight entries.

- **Changes already made.** A run that had already written something is never
  started again. The session of a workflow run records each integration it
  writes to on its own record before the write happens, `github` for a push
  included, and a resumed run first looks at the sessions of its earlier
  attempts: if one of them wrote, the run is written into the workflow's
  history as interrupted and left at that. An earlier session that is still open and has written nothing is
  closed before the new one starts, and a closed session can no longer write.

Claiming an entry is a conditional write, so two replicas sweeping at once
cannot both resume the same run. A resumed run is a new session and starts the
work from the beginning. An interrupted run is kept out of the workflow's
auto-disable budget.

**Projects** have no journal kind: their ledger already is the record of work
in flight, and the next tick reconciles whatever an interrupted one left
behind. An interrupted project tick is likewise kept out of the project's
auto-disable budget.

## Catching up after downtime

A schedule that came due while nothing was scheduling is handled when the
schedules start:

- **Workflows.** A workflow whose next fire is already in the past, measured
  from its last run (or from its creation, for one that has never run), fires
  one catch-up run through the queue. Only the most recent missed fire is made
  up: a week of downtime owes one daily report, not seven. A workflow whose
  next fire is still ahead waits for it, measured the same way, so an interval
  such as `@every 15m` goes on from its last run instead of starting again.
- **Dashboards.** A dashboard whose stored data is already older than its own
  sync interval refreshes once on boot. The catch-ups are staggered over 90
  seconds, by a hash of the dashboard, so a restart does not put every upstream
  under one burst.

## Shutting down

A pod that is told to stop goes on serving for `preStopDelaySeconds` (5 in the
chart), so that its Services send requests elsewhere first. With `SIGTERM` the
other replicas take over at once: the pod stops listening to Slack, taking queue
tasks and serving the console, lets waiting session polls answer, and hands the
scheduling lease over.

What it is in the middle of may finish: the model answers and tool calls of
sessions, the sessions it was starting, the workflow runs their schedules
started, and the queue tasks that were already running. A model that thinks hard can take ten minutes and more for one answer,
and an answer that is cut off is paid for and starts over. A pod with nothing in progress stops within
seconds. Whatever is not done a minute before the end is cut off, and the pod
writes the last of the audit log, the usage and the performance samples. A run
that was cut off is [interrupted work](#recovering-interrupted-work) for the
replica that schedules by then.

The chart sets `terminationGracePeriodSeconds: 900`, so work in progress has
about 14 minutes. The server learns the time from `SHUTDOWN_GRACE`, which the
chart derives from it. A rollout does not wait for pods that are finishing.

## Semantic memory (S3 Vectors)

Optionally, per-person memory becomes semantic:

```
S3_VECTORS_INDEX_ARN=arn:aws:s3vectors:eu-central-1:123456789012:bucket/acme-arbetern-vectors/index/user-context
EMBEDDING_MODEL=amazon.titan-embed-text-v2:0   # default when the index is set
EMBEDDING_DIMENSIONS=1024                      # defaults per model; must equal the index dimension
BEDROCK_REGION=eu-central-1                    # where the embedding model is called
```

Every completed turn is embedded and written to the index keyed
`assistant/<user>/<entry-id>`; the text itself stays in the person's document,
so the index carries no payload.

On the next request the question is embedded and the eight closest entries of
that person from the last 90 days are fetched. A match is kept only when it is
close enough to the question and to the best match, so an unrelated question
brings no stale context along. The latest entry is always recalled, then the
closest kept matches; a match that repeats a question already recalled is
skipped, and the newest entries fill what the matches leave. Any failure of the
embedding model or the index falls back to the latest three turns for that
request.

The scheduling replica repairs the index every hour: entries whose vector is
missing, or was stored without the `label` metadata recall filters on, are
embedded, and vectors whose entry no longer exists are deleted once they are an
hour old, so a turn whose entry is still being written keeps its vector. Only the
documents under `user-context/assistant/` count as existing. That needs
`s3vectors:GetVectors` and `s3vectors:ListVectors` on the index.

The embedding model must be an Amazon Titan model on Bedrock
(`amazon.titan-embed-text-v2:0`, 1024 dimensions, is the default). When
`BEDROCK_REGION` is empty the region is `AWS_REGION`, and failing that the
region of the index. Create the index with the cosine metric and the same
dimension as the model.

## Catalog search

The same index also holds one vector per workflow and dashboard, keyed
`registry/<kind>/<label>/<id>` and built from the name, description, schedule
and prompt or sources. The leader re-embeds changed descriptors every five
minutes (a manifest of hashes over each vector's text and metadata avoids
re-embedding unchanged ones) and removes deleted ones. Sessions get the
`find_workflow` and `find_dashboard` tools (integration `arbetern` in the
access policy), which search by meaning and fall back to plain text matching
without an index. `/api/workflows/_search` and `/api/dashboards/_search`
answer the same search to API clients, and 503 without an index. The
console's own lists do not ask the index: they search what the browser
already holds.
