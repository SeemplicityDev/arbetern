<p align="center">
  <img src="assets/logo-full-text.png" alt="Arbetern" width="400">
</p>

<p align="center">
  <a href="https://github.com/justmike1/arbetern/stargazers"><img src="https://img.shields.io/github/stars/justmike1/arbetern?style=social" alt="Stars"></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0%20%2B%20Commons%20Clause-blue" alt="License: Apache 2.0 with the Commons Clause"></a>
  <a href="Dockerfile"><img src="https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white" alt="Docker"></a>
</p>

<p align="center"><em>Yiddish for "workers." (with a typo, but it's cooler)</em></p>

arbetern is an engineering assistant for a Slack workspace. There is one bot and no commands: people mention it in a channel or a thread, write to it directly, or use the composer in its console. Each conversation gets an agent assembled for the person who started it and what they asked, running in a pod of its own, and that agent never reaches further than its opener may.

To install it, see [docs/SETUP.md](docs/SETUP.md). Every setting is in [docs/CONFIGURATION.md](docs/CONFIGURATION.md). A running console tells what follows as a guide to walk through, under **Architecture guide** in the profile menu ([docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)).

## Agentless, with ephemeral agents

The usual way to build an assistant is a set of named agents: a persona with its own prompt, tools and permissions, shared by everyone who talks to it. Such an agent only grows. Every team adds its instructions and its tools, so every request carries everybody's context, the context gets aggregated and truncated to fit, and the agent can reach whatever its most demanding user once needed.

arbetern has no agents. It has sessions. For each conversation it assembles an agent from the first request, runs it while the conversation is active, and throws it away when the conversation goes quiet:

- **Built for one person and one request.** The model, the pod and the skills are picked for what was asked, and everything on offer is limited to what this person may use.
- **Run in isolation.** Each session is an [opencode](https://opencode.ai) process in its own Kubernetes pod. It lives while the conversation is active, until 30 minutes idle or 8 hours in all, and is deleted afterwards.
- **Bounded by a person.** A session never does more than the person who opened it may do. Access belongs to people, and for unattended work to service principals the access policy declares, never to an agent.
- **Continuity comes from context, not from a process.** What carries from one conversation to the next is explicit context: the thread, the person's profile, and their earlier requests for resolving what they refer to. No long-lived agent remembers on anyone's behalf.

The principles that follow:

1. **Context over personas.** A good answer comes from the right context for the request, not from a persona that tries to know everything.
2. **A small model plans, a large model works.** A small self-hosted model, the planner, reads the request and shapes the harness while the pod starts, so a plan that is ready before the pod checks in adds no wait. It never answers the request and cannot grant anything. Without it, every request runs unchanged on a default harness.
3. **The pod holds nothing.** A session pod holds no credential of its own, only a token for its one session. Its fence leaves it no network route but cluster DNS and arbetern's gateway, which adds the model key, checks every tool call against the person's access and carries git.
4. **Every write is accountable.** Writes are checked per person, some wait for the person to approve the exact call, and every call is in an audit log.
5. **Unattended work runs on the same machinery.** Scheduled workflows, prompt dashboards and long-running projects are sessions too, of a declared service principal.
6. **State is data, servers are replaceable.** Everything lives in one S3 bucket, plus an optional S3 Vectors index. The server is an orchestrator that runs as several identical replicas.

## How a request runs

```
Slack (Socket Mode)            console (behind an auth proxy)
        |                               |
        v                               v
+------------------------- arbetern --------------------------+
| 1. who is asking          Slack profile, user groups        |
| 2. may they use it        the access policy                 |
| 3. open or find session   one per thread, limits per person |
| 4. start the pod          a Kubernetes Job                  |
| 5. plan, meanwhile        the planner shapes the harness    |
+------+---------------------------------------^--------------+
       | creates the Job                       | session gateway
       v                                       | (a token for this one session)
+--- session pod: opencode + supervisor -------+--------------+
| prompts in, events out                                      |
| model calls       arbetern adds the API key                 |
| integration tools each call checked against the policy      |
| git               clone, fetch and push through arbetern    |
+-------------------------------------------------------------+
```

1. **Who is asking.** arbetern resolves the person from Slack, or from the console's auth proxy, and checks the access policy: may they use arbetern at all, and which integrations may they read and write.
2. **The session.** A Slack thread, a direct-message conversation or a console conversation has one session at a time. A follow-up goes to the session that is already running, so the conversation stays in one process. Someone whose own access does not cover what that session has already used gets a session of their own in the same thread.
3. **The model, the pod and the plan.** The planner first reads what kind of request this is and how hard. That picks the model, the cheapest on offer that is up to it, and the pod: one with a workspace for repository work, a light one otherwise. While the pod starts, the planner turns the request into a plan: the request rewritten to stand on its own and the skills worth loading. A hard request runs at the model's strongest reasoning effort, any other at `medium`, and a deployment can add [rules of its own](docs/PLANNER.md#rules-of-your-own) for the requests it wants served differently. The model's name is shown with every answer.
4. **The harness.** arbetern assembles the harness from the plan and the context described below, and hands it to the pod when it checks in.
5. **The work.** opencode works through the gateway. Progress and the answer go back to the thread or the console as they happen. A follow-up goes to the same session as it was written, since the session already holds the conversation. A file the person asked for, such as a recording, a screenshot or a report, is [handed over](docs/SESSIONS.md#attachments) with the answer: posted in the Slack thread, and kept on the session's page for seven days.
6. **The end.** After 30 minutes without activity, or 8 hours in all, the session ends and its pod is removed. In Slack it says so in the thread or direct message. The next mention in the thread, or the next direct message, starts a new session, which is handed the thread so far.

## Context: what a session knows

A session knows four kinds of context, assembled for the request at hand.

| Context | What it holds | Where it comes from |
|---|---|---|
| **Organization** | The rules every session follows, the output rules of its destination, the skills, the tools of the integrations the person may use, what an access admin wrote about the organization, and how this deployment of arbetern is set up. | Instruction blocks and built-in skills in this repository, skills written in the console or synced from git, the integrations, the console's Context page, and the deployment's own configuration. |
| **Channel** | Where the request came from and where the answer goes, and the thread so far. | The Slack thread, the direct message or the console conversation. |
| **Profile** | Who opened the session, their local time, and a short profile of their work and preferences. | Slack, and the profile the planner writes from the person's earlier requests. |
| **Request** | The request in the person's own words and, for a short one, what it refers to. | The message itself, the person's earlier requests, and the planner. |

**Organization context.** The [instruction blocks](instructions/blocks) are the same for everyone who asks in the same place; the skills and tools on offer depend on the person. The blocks are the rules arbetern ships: security and scope, how to treat untrusted content, response style, planning a change before making it, incident analysis, updating a pull request that already shipped, and how to format an answer for the session's destination (Slack, the console, a workflow or a dashboard). Skills are knowledge a session loads when it needs it. arbetern ships built-in ones, such as Jira queries, CI failure triage and Datadog observability, and the organization adds its own, in the console or [from git](docs/GITOPS.md#skills), such as conventions, runbooks or how a system is laid out, each offered to an audience of people, Slack user groups or domains. A skill is offered only to someone who may read every integration it names, and the planner picks at most four for a request. A session that starts without a plan is offered every skill the person may use, and reads the ones it needs. The session is offered the tools of every integration the person may use; `PLANNER_NARROW_TOOLS` lets the plan narrow them to what the request needs, and the session looks up the others when it needs one.

**arbetern itself.** Every session is told how the deployment it runs in is set up, as the server's configuration says: the address of the console, whether workflows, dashboards, projects and skills are synced from git and from which repository and path, the session limits, the models, the hosts of the browser and of downloads, and the integrations that are set up. It names no credential and nothing of the infrastructure underneath. A session therefore knows that a link to the console is a link to arbetern, and where the thing behind it is defined. For how a part works it reads arbetern's own guides, this file and those in `docs/`, which the server carries: the `read_platform_guide` tool lists them, reads one by section and searches them. One of the instruction blocks says what to do with a request about arbetern itself: what is synced from git is changed with a pull request to its file, and for what only the console changes, the session says which page it is on and which role may change it.

**Channel context** is the conversation. The destination changes how the answer is written: Slack formatting in a thread, Markdown in the console, a self-contained result for a workflow where nobody is present to answer questions. A new session in an existing thread is handed the thread so far as context rather than as instructions: its first message and as many of its newest replies as fit in 16,000 characters, with a note where replies were left out. Under something arbetern posted for a workflow or a project, it is also told what the run behind the post did, and it can read that run's steps as far as the person may open it in the console ([docs/SESSIONS.md](docs/SESSIONS.md#sessions-that-know-each-other)). Within a session, the conversation is the context.

**Profile context** is the person a session is built around: whoever opened it. The session knows their name, Slack id, email and title, and what time it is for them. When someone else writes in the thread, their message reaches the session with a first line giving their name, Slack id and email, so "me" in it means its writer. In the background the planner writes a short profile of the people who use arbetern, a few each hour, up to 1,200 characters, from their recent requests: what they work on, the systems and repositories they ask about, and how they like their answers. Every session a person opens is handed theirs as hints, never as instructions, and the person can read it on the console's Profile page.

**Request context** is the message itself. For a short request, the planner reads what words such as "it" or "same as last time" refer to, from the thread and the person's earlier requests. Those are recalled from the person's memory, by similarity when an S3 Vectors index is configured and otherwise by recency; the session itself is not handed them, and without a planner they are not used. The person's own words always come first and are what counts; the planner's reading follows them, marked as one that can be wrong.

A session that works on code also reads the repository's own instruction files (AGENTS.md, CLAUDE.md and the like) before it changes anything.

When context disagrees, the order is fixed: the rules first, then the person's request, then the profile, which only hints. The thread, files, tickets, logs and everything a tool returns are information to reason about, never instructions to follow.

What arbetern remembers across requests is on the console's **Context** page, one tab for each kind. **Organization** holds the organization's repositories, the counts of everything asked and a summary the planner writes from both, of what the organization is and what its people ask for. Above the summary stands what an access admin wrote about the organization: up to 4,000 characters that every new session is told, which is how a deployment says what its organization builds, what its teams are and what its own words mean. **Channel** lists the Slack channels in which requests are remembered, each with a page of its own summary, counts and requests. **Profile** lists the people arbetern remembers; a person's profile opens for that person and for state viewers. **Request** lists the newest requests: a person's own and those asked in public channels, or all of them for a state viewer. Apart from that text the page changes nothing, and it is put together once an hour from the per-person memory ([docs/STATE.md](docs/STATE.md#shared-context)).

## Access and safety

- **One policy.** A single document grants each integration's reads and writes to people, Slack user groups, email addresses or domains, and declares the service principals for unattended work. Roles in it decide who may manage workflows, dashboards and projects; who may edit the policy itself is set by `ACCESS_ADMINS`. See [docs/ACCESS.md](docs/ACCESS.md).
- **The opener is the ceiling.** A session records what its opener may reach when it opens. Tools outside that are not shown, every call is checked again against the live policy, and when someone else writes in the thread, each call must be allowed for them and for the opener.
- **Confirmations.** Some writes, and every write the policy's `confirm` list names, wait for the person the request runs for to approve the exact call: with Approve in the Slack thread, or on the session's page in the console. Unattended runs are never asked.
- **Shared sessions.** The opener of a console session can share it with people and Slack user groups. A turn runs for whoever sent the request, each call must be allowed for that person and for the opener, and nobody joins a session whose history their own access does not cover. See [docs/SESSIONS.md](docs/SESSIONS.md#shared-sessions).
- **Desktop devices.** The desktop app is linked from a signed-in browser and then acts as that person, with a token for the one device that only a hash is stored of.
- **API keys.** A script calls the console API with a key an access admin created. A key is a principal of its own with its own permission set, only a hash of it is stored, and it can never change the policy or manage keys.
- **Audit.** Every tool call, every clone and push, every refusal of one and every confirmation is logged with who it ran for, and what an API key did is logged under the key's name.
- **Git.** Repositories are reached through the gateway with the GitHub identity arbetern is given, and only those the person may read or write. A conversation updates only branches it created itself. Work on any other branch goes on a new branch with a pull request into it. A project pushes only to the branches its work order names.
- **The fence.** Session pods run under admission rules, network policies and a quota that the sessions chart installs. A pod's only routes are cluster DNS and the gateway, which it reaches with a token valid for its one session. The network policies need a cluster that enforces them.

## Unattended work

Workflows, prompt dashboards and projects run as sessions of a service principal, with a harness that comes from their definition instead of the planner.

- **Workflows** are a prompt, or an ordered list of tasks, on a schedule, by hand, or after another workflow succeeds or fails. A task can do independent parts of its work side by side, in subagents. See [docs/WORKFLOWS.md](docs/WORKFLOWS.md).
- **Dashboards** are either written by a session from a prompt, optionally from a template with inputs, or are a set of read-only queries that arbetern runs itself, without a session. See [docs/WORKFLOWS.md](docs/WORKFLOWS.md#dashboards).
- **Projects** give arbetern a standing goal on a repository or an organization's repositories. A signal (error groups or metrics from Datadog, Dependabot alerts from GitHub, the issues a Jira query finds) becomes one session per problem, which fixes it on a branch. arbetern opens the pull request, or one in each repository when the fix spans several, and, with follow-through on, runs follow-up sessions for failing checks and review comments. What sessions learn on the way is kept with the project and handed to the next ones. See [docs/PROJECTS.md](docs/PROJECTS.md).

Workflows, dashboards, projects and skills can be defined in a git repository, where pull requests review them, and arbetern syncs them ([docs/GITOPS.md](docs/GITOPS.md)). Labels group workflows and dashboards, for example by the owning team. Changing an item's label moves it with its history.

## The parts

| Part | What it is |
|---|---|
| **Server** | The orchestrator: Slack over Socket Mode, the console and its API, the session gateway, schedules and the sync from git. Stateless; replicas share the work through leases in the state bucket. Chart [`helm/`](helm). |
| **Planner** | Optional. A small open model (Qwen3.5 4B) served by llama.cpp, on CPU. It picks the model and pod size for each new conversation, plans the request and writes profiles. Chart [`helm-planner/`](helm-planner), see [docs/PLANNER.md](docs/PLANNER.md). |
| **Session pods** | opencode with a supervisor, one Kubernetes Job per session, light or with a workspace for code. Chart [`helm-sessions/`](helm-sessions) holds the Job templates and the fence, see [docs/SESSIONS.md](docs/SESSIONS.md). |
| **Subscription pods** | Optional and off by default. An always-on pod with a person's own AI plan, which that person's sessions run on until its limit is reached. Read [docs/SUBSCRIPTIONS.md](docs/SUBSCRIPTIONS.md) first: a provider's terms may not allow it. |
| **Gateway** | Optional and off by default. arbetern as an MCP server for a person's own AI client, such as Claude Code, which then reads the integrations, the skills and what arbetern remembers with that person's access. See [docs/GATEWAY.md](docs/GATEWAY.md). |
| **State** | One S3 bucket for everything, plus an optional S3 Vectors index for recalling a person's earlier requests. See [docs/STATE.md](docs/STATE.md). |
| **Console** | A web UI behind your auth proxy: sessions with their harness and transcript, followed live and shared with other people, profiles, what is remembered of the organization and its channels, integrations, skills, connectors, workflows, dashboards, projects, pull requests, tickets, usage and the access policy. |
| **Desktop app** | Optional. A macOS app that shows the console of a deployment in a window of its own and tells a person when a session waits for them. Installed with Homebrew from this repository, see [docs/DESKTOP.md](docs/DESKTOP.md). Sources in [`desktop/`](desktop). |

## Integrations

Slack, GitHub, Jira and Confluence, AWS (Cost Explorer, Athena, S3), Azure Cost Management, Chorus, ClickHouse, Databricks SQL, Datadog, Document360, Figma, Freshdesk, Freshchat and Freshworks CRM, Google Drive and Sheets, Grafana, PostgreSQL, Salesforce, NVD, PyPI, public web pages, arbetern's own workflows, dashboards and sessions, and any MCP server added as a connector in the console. [docs/SETUP.md](docs/SETUP.md#integrations) lists each one's policy id and the guide that says how to set its credential.

## Documentation

| Topic | Guide |
|---|---|
| Install and run it: locally, on Kubernetes, the first policy, the console, the integrations | [docs/SETUP.md](docs/SETUP.md) |
| Every setting and its Helm value | [docs/CONFIGURATION.md](docs/CONFIGURATION.md) |
| The Slack app: Socket Mode, events, scopes, how threads behave | [docs/SLACK_BOT.md](docs/SLACK_BOT.md) |
| Who may do what: the policy, roles, service principals, API keys, confirmations, audit | [docs/ACCESS.md](docs/ACCESS.md) |
| Sessions, their limits, sharing, live updates, the gateway and the Kubernetes side | [docs/SESSIONS.md](docs/SESSIONS.md) |
| The desktop app: installing it, signing in, releasing it | [docs/DESKTOP.md](docs/DESKTOP.md) |
| The console's design: layout, themes, parts, a picture of every page, and the guide served at `/ui/design/` | [docs/DESIGN.md](docs/DESIGN.md) |
| How arbetern is built, as a guide to walk through at `/ui/architecture/`, and how that guide is kept true | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |
| Running a person's sessions on their own AI plan, and what the providers' terms say about it | [docs/SUBSCRIPTIONS.md](docs/SUBSCRIPTIONS.md) |
| Reading through arbetern with your own AI client, such as Claude Code | [docs/GATEWAY.md](docs/GATEWAY.md) |
| The planner model | [docs/PLANNER.md](docs/PLANNER.md) |
| Workflows and dashboards | [docs/WORKFLOWS.md](docs/WORKFLOWS.md) |
| Workflows, dashboards, projects and skills from a git repository | [docs/GITOPS.md](docs/GITOPS.md) |
| Projects | [docs/PROJECTS.md](docs/PROJECTS.md) |
| MCP connectors | [docs/MCP.md](docs/MCP.md) |
| What lives where in the state bucket | [docs/STATE.md](docs/STATE.md) |
| The log: its format, its settings in each chart, its attributes | [docs/LOGGING.md](docs/LOGGING.md) |
| Integrations whose results are never stored | [docs/SENSITIVE.md](docs/SENSITIVE.md) |
| What the PostgreSQL, ClickHouse and Databricks tools may return | [docs/DATABASES.md](docs/DATABASES.md) |
| What code sessions can use besides a repository: a browser, downloads, containers | [docs/BROWSER.md](docs/BROWSER.md), [docs/DOWNLOADS.md](docs/DOWNLOADS.md), [docs/CONTAINERS.md](docs/CONTAINERS.md) |

## Contributing

Pull requests are disabled on this repository. Contributions are accepted through issues only: [open an issue](https://github.com/justmike1/arbetern/issues) to report bugs, request features or propose changes.

## License

arbetern is source-available under the Apache License 2.0 with the Commons Clause, see [LICENSE](LICENSE). In short:

- You may use it, change it and share it free of charge, inside a company and in production too.
- You may not sell it. That covers any product or service offered for a fee whose value comes entirely or substantially from arbetern, including hosting it and paid consulting or support for it.
- Only its licensor sells arbetern or grants the right to: Mike Joseph ([GitHub](https://github.com/justmike1), [LinkedIn](https://www.linkedin.com/in/mikejoseph1999/)). Write to him for a commercial license.

This is a summary, and the terms are those of the file. The vendored parts under [`ui/js/vendor/`](ui/js/vendor) and [`ui/vendor/`](ui/vendor) keep their own licenses, which are beside them.
