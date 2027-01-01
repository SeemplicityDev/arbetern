# Logging

Every container of the three charts writes its log as one JSON object a line, so that a log collector can index it without parsing rules. This guide covers what a line looks like, how to change the format and the level, what each container logs, and the rules the code follows.

## A line

```json
{"time":"2026-01-12T09:14:03.118204Z","level":"WARN","msg":"push refused","component":"gateway","session":"arb_5f0c1e0a4b7d3c559f2c1e0a4b7d3c55","repo":"acme/orders-api","reason":"this task is read-only, so nothing can be pushed: a later task does the writing"}
```

| Key | What it holds |
|---|---|
| `time` | When the event happened, in UTC with nanoseconds. |
| `level` | `DEBUG`, `INFO`, `WARN` or `ERROR`. |
| `msg` | What happened, in words that are the same every time the event occurs. Everything that varies is an attribute. |
| `component` | The part of arbetern the event comes from, such as `gateway`, `sessions`, `projects` or `access`. |
| anything else | An attribute of the event. See [Attributes](#attributes). |

A line never holds a credential, a prompt or the text of a model's answer. A statement sent to PostgreSQL, ClickHouse or Databricks is logged as its fingerprint, never as its text ([DATABASES.md](DATABASES.md#audit)). What a tool searched for elsewhere, such as a Jira query or a code search, is logged as `query`.

## Settings

Each process reads two variables. Each chart sets them from its `logging` block, so a deployment changes them in its values.

| Variable | Chart value | Default | What it does |
|---|---|---|---|
| `LOG_FORMAT` | `logging.format` | `json` | `json` writes the line above. `text` writes `time=… level=… msg=… key=value`, which is easier to read in a terminal. |
| `LOG_LEVEL` | `logging.level` | `info` | The least severe level that is written: `debug`, `info`, `warn` or `error`. |

A value that is neither stops the process at startup, with the reason on a line in the default format.

```yaml
# values of helm, helm-sessions and helm-planner alike
logging:
  format: json
  level: info
```

What `logging` reaches in each chart:

| Chart | Container | With `format: json` |
|---|---|---|
| `helm` | `arbetern`, the server | Writes JSON itself. The Go standard log of the libraries it uses goes through the same writer, at `INFO`. |
| `helm` | `oauth2-proxy`, when enabled | The proxy has no JSON switch: `oauth2-proxy.extraArgs` gives its three kinds of line (standard, sign-in, request) a JSON template. Set `oauth2-proxy.extraArgs: []` for the proxy's own format. |
| `helm` | `cli`, the pod of a [subscription](SUBSCRIPTIONS.md) | Writes one JSON line when it is ready for calls, or when the token is no sign-in. The settings do not reach it. |
| `helm-sessions` | `session` | The supervisor writes JSON itself and wraps each line opencode prints in one, at the level the line names. |
| `helm-sessions` | `containers`, the container engine of a code session | Starts the engine with `--log-format json` and the level. |
| `helm-planner` | `planner` | Starts llama.cpp with `--log-jsonl`, and the weights fetch before it writes JSON lines too. `level` sets llama.cpp's verbosity: `error` 1, `warn` 2, `info` 3, `debug` 4. See [PLANNER.md](PLANNER.md#the-planners-own-log). |

The three third-party programs keep their own keys. llama.cpp writes `{"type":"log","time":…,"level":…,"msg":…}` with `time` counted from its start, the container engine writes `time`, `level` and `msg`, and the proxy's lines carry `time`, `msg`, `component` and, for a request, `method`, `path`, `http_status`, `bytes`, `duration_seconds`, `user`, `client`, `request_id`, `upstream` and `user_agent`.

Two of them write one line in their own format each time they start, before they have read these settings: the proxy's notice that it runs on its alpha configuration, and the notice of the container engine's containerd about the version of its configuration.

## Attributes

An attribute key means the same thing in every line. These are the ones more than one part of arbetern logs:

| Key | Value |
|---|---|
| `component` | The part of arbetern the event comes from. |
| `error` | The error the event is about. |
| `reason` | Why something was refused, skipped or ended. |
| `detail` | What a third party said about the event, in its own words. |
| `duration` | How long something took, in nanoseconds. |
| `count` | How many things the event covers. |
| `attempt` | Which try of a repeated call, counted from one. |
| `user` | The person the event ran for, by Slack user id. |
| `principal` | Who an access decision was about: a person, `svc:<name>` or `key:<id>`. |
| `channel`, `thread` | A Slack channel id, and the timestamp that names a thread in it. |
| `session`, `session_kind`, `turn` | A session id, what the session was opened for, and the key of one request in it. |
| `tool`, `integration`, `connector`, `skill`, `model` | The name of a tool, and the id of an integration, an MCP connector, a skill or a model. |
| `read_tokens`, `cached_tokens`, `output_tokens` | The prompt tokens a model read that did not come from its prompt cache, the ones that did, and the tokens it wrote. |
| `repo`, `branch`, `pull_request` | A repository as `owner/name`, a branch, and the number of a pull request. |
| `project`, `task` | A project id and the id of one of its tasks. |
| `workflow`, `dashboard` | A workflow or a dashboard as `label/id`. |
| `ticket` | The key of a ticket in its tracker. |
| `object` | The key of an object in the state bucket. |
| `path`, `url`, `target` | A file or request path, an address, and the host a connection goes to. |
| `http_status` | The status code of an HTTP answer. |
| `instance` | The id of one replica of the server. |

These are the most common of the shared keys; `internal/logs/attrs.go` has them all, each with what it holds. A part of arbetern adds attributes of its own where it logs something the others do not, such as `cron` for a workflow or `round` for a project's task.

No attribute is called `host`, `hostname`, `service`, `source`, `status`, `message`, `timestamp` or `trace_id`: collectors give those names a meaning of their own.

## Reading the log

```sh
kubectl --namespace arbetern logs deployment/arbetern | jq -c 'select(.component == "gateway")'
kubectl --namespace arbetern logs deployment/arbetern | jq -c 'select(.session == "arb_5f0c1e0a4b7d3c559f2c1e0a4b7d3c55")'
kubectl --namespace arbetern logs deployment/arbetern | jq -r 'select(.level == "ERROR") | [.time, .component, .msg, .error] | @tsv'
```

A collector that reads container output as JSON takes `level` as the severity and `msg` as the message without further rules. Datadog does, and it dates an event by the moment it received the line unless `time` is added to the date attributes of its JSON preprocessing. To find everything about one session across the server and its pod, search for its id in `session`: the supervisor in the pod logs under the same key. What a session used, in tokens and in cost, is on [the line it ends with](SESSIONS.md#the-log-line-of-an-ended-session).

## Rules for the code

These hold for the server and for the session supervisor. `.golangci.yml` checks the ones a linter can.

- **One logger a component.** A package makes its logger once, `var logger = logs.For("gateway")`, and logs through it. Nothing calls the standard `log` package or prints to the standard streams.
- **The message is a constant.** It says what happened in a few lower-case words and never contains a value: `logger.Warn("push refused", …)`, not a formatted string.
- **Values are attributes, made by a constructor.** `logs.SessionAttr(id)`, `logs.RepoAttr(owner, name)`, `logs.ErrAttr(err)`. The constructors of `internal/logs` are the keys more than one package logs. A key only one package logs has its constructor in that package, in `logattrs.go`. A key is written in one constructor and nowhere else, so two lines cannot disagree about its name or its type.
- **Levels.** `Error`: something failed and was lost or left wrong. `Warn`: something was refused, retried, skipped or fell back, and the work went on. `Info`: something happened that an operator wants on record. `Debug`: detail for a person tracing one case.
- **Nothing that must not be stored.** No credential, prompt, model answer, database statement or request body. An error that may carry a token is redacted before it is logged.
