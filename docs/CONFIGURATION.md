# Configuration

Every setting is an environment variable. The Helm chart sets most of them from its own values; the last column names the value, and the render refuses a chart-owned name under `env`. Durations are Go durations (`90s`, `30m`, `8h`).

How to install arbetern is in [SETUP.md](SETUP.md); the guide of each subject explains its settings in context.

## Required

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `SLACK_BOT_TOKEN` | Bot token of the Slack app. | none, required | `secretValues.slack-bot-token` |
| `SLACK_APP_TOKEN` | App-level token for Socket Mode. | none, required | `secretValues.slack-app-token` |
| `ANTHROPIC_API_KEY` | The session gateway adds it to every model call. Pods never see it. Required with `MODEL_PROVIDER=anthropic` only. | none | `secretValues.anthropic-api-key` |
| `S3_BACKEND_ARN` | State bucket with an optional key prefix: `arn:aws:s3:::bucket[/prefix]`, `s3://bucket[/prefix]` or `bucket[/prefix]`. `memory` keeps state in the process, for local runs. | none, required | `state.s3.arn` |

## Server and console

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `PORT` | Console and API listener. | `8080` | `env.PORT` (must equal `containerPort`) |
| `APP_URL` | Public base URL of the console, used for links in Slack messages and in the line that marks [what arbetern writes](SESSIONS.md#what-arbetern-writes-is-marked). | empty | `env.APP_URL` |
| `UI_HEADER` | Title shown in the console header. | `arbetern` | `env.UI_HEADER` |
| `TRUSTED_PROXY_CIDRS` | Comma-separated ranges whose `X-Auth-Request-Email` and `X-Forwarded-For` headers are believed. Empty: every console request is anonymous. | empty | `console.trustedProxyCIDRs` |
| `TRUSTED_PROXY_SECRET` | The secret the auth proxy sends in `X-Arbetern-Proxy-Secret`. When set, those headers are believed only from a peer in `TRUSTED_PROXY_CIDRS` that sends it exactly once. Empty: the ranges alone are trusted, and startup warns. See [ACCESS.md](ACCESS.md#console-identity). | empty | `console.proxySecret`; with the bundled oauth2-proxy the chart generates it and keeps it in the Secret `<release>-proxy-secret` |
| `UI_ALLOWED_CIDRS` | Comma-separated ranges that may reach the console and API at all. `/healthz` is exempt. | empty, no restriction | `env.UI_ALLOWED_CIDRS` |
| `ACCESS_ADMINS` | Comma-separated subjects who may edit the access policy: `group:<id>`, `user:<id>`, `email:<address>`, `domain:<domain>`. | empty, nobody | `access.admins` |
| `SLACK_API_URL` | Slack API endpoint to call instead of Slack's own. | Slack's API | `env.SLACK_API_URL` |
| `ANTHROPIC_BASE_URL` | Anthropic-compatible endpoint the gateway sends model calls to. | `https://api.anthropic.com` | `env.ANTHROPIC_BASE_URL` |
| `SOCKET_MODE_DEBUG` | `1` logs the Socket Mode connection at wire level. | off | `env.SOCKET_MODE_DEBUG` |
| `LOG_FORMAT` | How the log is written: `json`, one JSON object a line, or `text`. Session pods read the same variable. See [LOGGING.md](LOGGING.md). | `json` | `logging.format` |
| `LOG_LEVEL` | The least severe level written: `debug`, `info`, `warn` or `error`. | `info` | `logging.level` |
| `SHUTDOWN_GRACE` | How long the server may take to [stop](STATE.md#shutting-down), as a Go duration. All but the last minute is for answers, tool calls and deferred tasks in progress. | `2m` | `terminationGracePeriodSeconds` less `preStopDelaySeconds` |
| `MCP_ALLOWED_ENV` | Comma-separated variables an MCP connector header may expand with `${NAME}`, besides `MCP_*`. | empty | `env.MCP_ALLOWED_ENV` |
| `MCP_<NAME>` | A credential an MCP connector header reads as `${MCP_<NAME>}`. See [MCP.md](MCP.md). | none | `secretValues.mcp-<name>` |

## Sessions

See [SESSIONS.md](SESSIONS.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `SESSIONS_RUNNER` | `kubernetes` runs each session as a Job, `local` as a child process. | `kubernetes` | set by the chart |
| `SESSIONS_NAMESPACE` | Namespace the Jobs are created in. Required for `kubernetes`. | none | `sessions.namespace` |
| `SESSIONS_JOB_TEMPLATE_LIGHT` | File with the Job template of a light session. Required for `kubernetes`. | none | `sessions.jobTemplates` |
| `SESSIONS_JOB_TEMPLATE_CODE` | File with the Job template of a code session. | none | `sessions.jobTemplates` |
| `SESSIONS_GATEWAY_URL` | How session pods reach the gateway. Required for `kubernetes`. | none | `sessions.gateway.url` (empty: the gateway Service) |
| `SESSIONS_GATEWAY_PORT` | Port of the session gateway listener. Must differ from `PORT`. | `8081` | `sessions.gateway.port` |
| `SESSIONS_LOCAL_ROOT` | Directory for the files of local sessions. Required for `local`. | none | not set by the chart |
| `SESSIONS_OPENCODE_BIN` | The opencode binary of local sessions. | `opencode` | not set by the chart |
| `SESSIONS_IDLE_TIMEOUT` | A session without activity ends, and says so in its Slack thread or direct message. | `30m` | `sessions.idleTimeout` |
| `SESSIONS_MAX_LIFETIME` | Hard cap on one session. | `8h` | `sessions.maxLifetime` |
| `SESSIONS_START_DEADLINE` | How long a request waits for its pod to check in. | `2m` | `sessions.startDeadline` |
| `SESSIONS_START_GRACE` | How long past the start deadline a session may still start while its pod is pending or running. | `8m` | `sessions.startGrace` |
| `SESSIONS_MAX_OPEN` | Sessions open at once, across everyone. | `40` | `sessions.maxOpen` |
| `SESSIONS_MAX_PER_PERSON` | Sessions one person may have open. | `4` | `sessions.maxPerPerson` |
| `SESSIONS_MAX_STEPS` | Model steps in one request of a session. | `200` | `sessions.maxSteps` |
| `SESSIONS_MAX_TOKENS` | Model tokens one session may spend, cached input included; the last tenth is [for wrapping up](SESSIONS.md#lifecycle). `0` removes the cap. | `60000000` | `sessions.maxTokens` |
| `SESSIONS_MAX_CONTEXT` | Tokens a session's conversation may hold before the engine summarises it: `200000` or more, or `0` for as many as the model takes. A model whose tokens cost more in a prompt of 200,000 tokens or more is kept under that length as well; see [Limits](SESSIONS.md#limits). | `400000` | `sessions.maxContext` |
| `SESSIONS_MAX_TOOL_TOKENS` | About how many tokens the definitions of the tools a session lists may take, and never more than half of what its conversation may hold. It looks up the ones that do not fit: see [Tools on request](SESSIONS.md#tools-on-request). `0` removes the limit. | `100000` | `sessions.maxToolTokens` |
| `SESSIONS_MAX_SUBAGENTS` | [Subagents](WORKFLOWS.md#subagents) a workflow task may run at once, for a task that asks for them: at most `6`. `0` turns them off. | `6` | `sessions.maxSubagents` |
| `SESSIONS_ATTACHMENT_MAX_MB` | The largest file a code session may [hand over](SESSIONS.md#attachments), in megabytes. `0` turns attachments off, and with them the keeping of [changes a session had not pushed](SESSIONS.md#changes-that-were-not-pushed). | `100` | `sessions.attachments.maxSizeMB` |
| `SESSIONS_ATTACHMENT_DAYS` | How many days a handed-over file is kept and served: `1` or more. The bucket's lifecycle rule should name the same days. | `7` | `sessions.attachments.retentionDays` |
| `SESSIONS_SHARE_DM` | A Slack direct message tells a person that a console session was shared with them. Needs `APP_URL` for the link. | `true` | `sessions.shareDM` |

## Desktop app

See [DESKTOP.md](DESKTOP.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `DESKTOP_ENABLED` | Lets people link the desktop app to their sign-in. `false` refuses new sign-ins and every device token already issued. | `true` | `desktop.enabled` |
| `DESKTOP_MIN_VERSION` | The oldest app version accepted, such as `1.2.0`. An older app is told to update. | any | `desktop.minVersion` |
| `DESKTOP_REFRESH_IDLE` | How long a device stays signed in without the app being used. | `720h` | `desktop.refreshIdle` |
| `DESKTOP_REFRESH_MAX` | How long a device stays signed in at most; then the person signs in again. | `2160h` | `desktop.refreshMax` |

## Browser

A browser for code sessions; see [BROWSER.md](BROWSER.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `BROWSER_HOSTS` | Hosts the browser may reach through the gateway: host names, `*.` suffixes, optional ports, and `host=other:port` to dial another address for a host. Empty turns the browser off. | none | `sessions.browser.hosts` |
| `BROWSER_LOGIN_ORIGIN`, `BROWSER_LOGIN_COGNITO_POOL`, `BROWSER_LOGIN_COGNITO_CLIENT`, `BROWSER_LOGIN_USERNAME` | Sign the browser in to the app at the origin, through its Cognito user pool and app client, as the test account. All of them with the password, or none. | none | `sessions.browser.login` |
| `BROWSER_LOGIN_PASSWORD` | The test account's password. | none | `secretValues.browser-login-password` |

## Downloads

Downloads for the commands of code sessions; see [DOWNLOADS.md](DOWNLOADS.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `DOWNLOAD_HOSTS` | Hosts commands may download from through the gateway, with `GET` and `HEAD` only, written like `BROWSER_HOSTS`. Empty turns downloads off. | none; the chart lists Docker Hub, PyPI and the Python builds `uv` installs | `sessions.downloads.hosts` |
| `DOWNLOAD_CREDENTIALS` | One `host=username:password` per line, which the gateway sends to that listed host. Session pods never hold it. | none | `secretValues.download-credentials` |

## Subscriptions

People's own plans at AI providers; see [SUBSCRIPTIONS.md](SUBSCRIPTIONS.md), above all for [what the providers' terms say](SUBSCRIPTIONS.md#read-this-before-you-turn-it-on).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `SUBSCRIPTIONS_ENABLED` | Lets people connect a plan that their sessions run on. | `false` | `subscriptions.enabled` |
| `SUBSCRIPTIONS_MAX` | Subscriptions connected at once, across everyone. Each is an always-on pod. | `25` | `subscriptions.max` |
| `SUBSCRIPTIONS_NAMESPACE` | Namespace of their pods. | none | the release's namespace |
| `SUBSCRIPTIONS_TEMPLATES` | Folder with the pod template of each provider. | none | set by the chart |

## Gateway

arbetern as an MCP server for people's own AI clients; see [GATEWAY.md](GATEWAY.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `GATEWAY_ENABLED` | Lets people connect their own MCP client, which reads with their access, and lets the console copy their OAuth header for it. | `false` | `gateway.enabled` |

## Planner and models

See [PLANNER.md](PLANNER.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `PLANNER_URL` | Base URL of the planner. Empty: requests run unplanned, on the default model and a `code` pod. | empty | `planner.url` |
| `PLANNER_MODEL` | Model name sent to the planner. | `planner` | `planner.model` |
| `PLANNER_SLOTS` | Planner calls in flight at once; match the planner's `parallel`. | `2` | `planner.slots` |
| `PLANNER_ROUTE_TIMEOUT` | Longest wait for the route of a new session, which picks its model and pod size. The pod is not started before it. | `15s` | `planner.routeTimeout` |
| `PLANNER_PLAN_TIMEOUT` | Longest wait for the plan of a new session. | `1m` | `planner.planTimeout` |
| `PLANNER_PROFILES_PER_HOUR` | Profiles of people the planner may write in one hourly pass, and as many again of channels and the organization; `0` writes none. | `6` | `planner.profilesPerHour` |
| `PLANNER_RULES` | Your own cases of how a request is routed to a model and an effort, as a JSON list; see [Rules of your own](PLANNER.md#rules-of-your-own). | none | `planner.rules` |
| `MODEL_PROVIDER` | Where the session gateway sends model calls: `anthropic` (the Anthropic API with `ANTHROPIC_API_KEY`) or `databricks` (the AI Gateway of `DATABRICKS_HOST`, signed as the `DATABRICKS_CLIENT_ID` service principal; see [DATABRICKS.md](DATABRICKS.md#model-provider)). | `anthropic` | `models.provider` |
| `DATABRICKS_MODEL_PREFIX` | With `MODEL_PROVIDER=databricks`, what goes before a model ID: `system.ai.` for Databricks' own model services, `databricks-` for its serving endpoints, `<catalog>.<schema>.` for model services of your own. An ID that already starts with the prefix or with `databricks-` is sent as it is. | `system.ai.` | `env.DATABRICKS_MODEL_PREFIX` |
| `MODELS` | The models sessions run on, as a JSON list; see [Models](#models). | the built-in Claude lineup, each family on its newest release | `models.lineup` |
| `LLM_PRICE_OVERRIDES` | JSON object of model prices laid over the fetched price table: `{"<model ID>": {"in": 2, "out": 10}}`, in US dollars per million tokens. An entry may add `cache_read` and `cache_write`, the rates of prompt tokens read from and written to the provider's cache, `cache_write_hour`, the rate of those [written to be kept for an hour](SESSIONS.md#what-every-model-call-carries), and `long_prompt` with `long`: the prompt length in tokens above which a whole request is priced by the rates under `long`. A model takes the price of the longest name its own name contains, an override before a fetched one. An override is the model's whole price: what it leaves out is not taken from the fetched table. | empty | `env.LLM_PRICE_OVERRIDES` |
| `PRICE_SOURCE_URL` | Where the model price table is fetched from: each model's rates for tokens read, written, read from the cache and written to it, and the rates of a long prompt where the model has them. A model without cache rates is priced at a tenth of its input rate for a cache read, at 1.25 times that rate for a cache write and at twice that rate for a write that is kept for an hour. Set it empty to use only the overrides. | the LiteLLM price file on GitHub | `env.PRICE_SOURCE_URL` |

### Models

`MODELS` lists the models sessions may run on, in order of preference. In the chart it is `models.lineup`, written as YAML. Each entry:

| Field | What it is | Default |
|---|---|---|
| `id` | A model family or one model's ID. A family is a model's name without its version: `claude-sonnet`, `gpt-astra`, `gemini-helium`; `haiku`, `sonnet`, `opus` and `fable` are short for the Claude families. It runs on [the newest release the provider serves](#model-families). An ID with a version in it, or one written in the provider's own form, is called exactly as written. | required |
| `name` | The name people see in the console and under Slack answers. | the release's name as the provider lists it, else read from its ID, as in `Claude Sonnet 5.6` |
| `api` | `messages` for the Anthropic Messages API, `chat` for an OpenAI-compatible Chat Completions API. Only the Databricks provider serves `chat`, and only it serves `messages` for another family than Claude; [Other models](DATABRICKS.md#other-models) says which to choose. | `messages` for a Claude model, `chat` for any other |
| `level` | The hardest request the model is picked for: `1` quick, `2` standard, `3` hard. | none: the model runs only when a person or a descriptor names it |
| `work` | The kinds of work it is picked for: `code`, `other`. | both |
| `effort` | The strongest reasoning effort the model accepts: `low`, `medium`, `high`, `xhigh` or `max`. Another family's model on the `messages` API takes `high` at most. | the Claude model's ceiling; none for any other model, which then runs at its own default |
| `usual_effort` | The effort for a request that is not hard, no stronger than `effort`. | `medium`, or `effort` where that is weaker |
| `context`, `output` | The model's context window and its longest answer, in tokens, which the session engine is told. Set both or neither. | what the provider's list gives, else the price table's entry for exactly this model, else the session engine's own figures, which are small for a model it does not know |

```yaml
models:
  lineup:
    - {id: haiku, level: 1, work: [other]}
    - {id: sonnet, level: 2}
    - {id: opus, level: 3}
    - {id: fable}
```

That example is the built-in lineup, which applies when `MODELS` is empty. At least one model with a level must take `code` work and one `other` work, and with `MODEL_PROVIDER=anthropic` every model must use the `messages` API; arbetern refuses to start otherwise.

#### Model families

An entry that names a family needs no change when the provider ships a new version. When arbetern starts, and every hour after, it:

1. Lists the models the provider serves the account: `GET /v1/models` on the Anthropic API; on Databricks the model services of the schema `DATABRICKS_MODEL_PREFIX` names, or the workspace's serving endpoints when the prefix is `databricks-`.
2. Orders each family's releases by the numbers in their names, read as a version: `claude-opus-5-6` is later than `claude-opus-5-5`, and `gpt-6-3-astra` later than `gpt-6-2-astra`. A dated snapshot of a version comes before the undated name of that version.
3. Sends the newest release one short request and takes the first of the three newest that answers. A listed model can still be refused, because the region does not serve it or the account lacks what the model requires. A release whose check could not be finished, as with a rate limit or a provider error, runs only when no other answers.

The server log says what was found:

```json
{"level":"INFO","msg":"a model runs on a release","component":"llm","model":"claude-sonnet","release":"claude-sonnet-5-6"}
{"level":"WARN","msg":"a model release did not pass its check","component":"llm","model":"claude-opus-5-6","detail":"is listed but does not run: refused: HTTP 400: …"}
{"level":"INFO","msg":"a model moved to another release","component":"llm","model":"claude-opus","previous_release":"claude-opus-5-5","release":"claude-opus-5-6"}
{"level":"WARN","msg":"a model is left out: the provider serves no release of it that runs","component":"llm","model":"claude-fable","provider":"databricks"}
```

- A family without a release that runs is left out of the lineup until one does.
- arbetern refuses to start when the provider's list cannot be read while an entry names a family, or when the families left out leave `code` or `other` work without a model that has a level. An hourly pass that fails keeps the releases in use.
- A release that answered is not asked again while the server runs. One that did not is asked again every hour and taken up once it answers.
- A session keeps the model it started on; a new release reaches the sessions that start after it.
- To hold a family at one version, write that model's ID. A model whose name has no version is held by writing it in the provider's form, as in `system.ai.example-model`. A lineup of model IDs alone asks the provider nothing.
- A family and one release of it may both be listed. While that release is the family's newest they are one model: it takes the place of the first of the two, with a level if either entry has one.

How a session gets its model:

- **A person's session** (a Slack thread or a console conversation): the [planner's route](PLANNER.md#the-route-model-and-pod-size) names the kind of work and the level, and the cheapest model that takes both runs it. In a thread that had a session before, the level is at least that one's. Cheapest is by the price table (`PRICE_SOURCE_URL`, `LLM_PRICE_OVERRIDES`) for a session's usual mix of five tokens read for each one written, at the rates of a prompt that is not long. A release the table does not list yet ranks at the price of the release before it, and a model without any price ranks after every priced one. Prices within 1% of each other count as equal, and equal prices fall to the lower level, then to the order of the list. When no model reaches the level, the strongest that takes the work runs it. In the console a person can pick any model of the list for a new session instead; `GET /api/models` lists them.
- **A workflow, dashboard or project**: the model its descriptor names, as a family, a model ID or an `id` of the list. A family, and any release of it that is not later than the lineup's, runs on the lineup's model of that family, so an old ID follows its family. A Claude release later than the lineup's runs as written, and so does one of a Claude family the lineup does not list; such a family named without a version runs on its newest listed release. Without a model, or with a name that is not on offer, it runs on the cheapest model for standard requests.

A person's session runs at its model's `effort` when the route calls the opening request hard and at its `usual_effort` otherwise, unless one of your [rules](PLANNER.md#rules-of-your-own) asks for another. Workflows, dashboards and projects run at the model's own default.

## State and memory

See [STATE.md](STATE.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `S3_VECTORS_INDEX_ARN` | S3 Vectors index that makes per-person memory semantic. | empty, recency only | `state.vectors.indexArn` |
| `EMBEDDING_MODEL` | Bedrock embedding model for the index. | `amazon.titan-embed-text-v2:0` | `state.vectors.embeddingModel` |
| `EMBEDDING_DIMENSIONS` | Vector size; must equal the index dimension. | per model | `state.vectors.dimensions` |
| `BEDROCK_REGION` | Region of the embedding model. | empty | `env.BEDROCK_REGION` |
| `AWS_BEARER_TOKEN_BEDROCK` | Bedrock API key for the embedding calls, instead of SigV4 credentials. | empty | `secretValues.bedrock-api-key` |
| `SENSITIVE_INTEGRATIONS` | Comma-separated access-policy ids of the integrations whose results are kept in memory only. See [SENSITIVE.md](SENSITIVE.md). | none | `state.sensitiveIntegrations` |

## Workflows, dashboards, projects and skills

See [WORKFLOWS.md](WORKFLOWS.md), [GITOPS.md](GITOPS.md) and [PROJECTS.md](PROJECTS.md).

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `WORKFLOWS_GITOPS_REPO` | Repository with workflow descriptors. Setting it enables the sync. | empty, off | `workflows.gitops.repo` |
| `WORKFLOWS_GITOPS_OWNER` | Owner of that repository. | the GitHub identity's owner | `workflows.gitops.owner` |
| `WORKFLOWS_GITOPS_BRANCH` | Branch to read. | the default branch | `workflows.gitops.branch` |
| `WORKFLOWS_GITOPS_BASE_PATH` | Directory of the descriptors. | `arbetern/workflows` | `workflows.gitops.basePath` |
| `WORKFLOWS_GITOPS_INTERVAL` | Poll interval, at least `30s`. | `5m` | `workflows.gitops.interval` |
| `WORKFLOWS_GITOPS_PRUNE` | `true` deletes synced workflows that disappear from git. | `false` | `workflows.gitops.prune` |
| `DASHBOARDS_GITOPS_REPO`, `_OWNER`, `_BRANCH`, `_BASE_PATH`, `_INTERVAL`, `_PRUNE` | The same for dashboards. Base path `arbetern/dashboards`. | as above | `dashboards.gitops.*` |
| `WORKFLOW_RUN_HISTORY` | Past runs each workflow keeps. | `20` | `env.WORKFLOW_RUN_HISTORY` |
| `PROJECTS_ENABLED` | `true` turns projects on. Needs GitHub access. | `false` | `projects.enabled` |
| `PROJECTS_GITOPS_REPO`, `_OWNER`, `_BRANCH`, `_BASE_PATH`, `_INTERVAL`, `_PRUNE` | The same as for workflows. Base path `arbetern/projects`. Needs `PROJECTS_ENABLED`. | as above | `projects.gitops.*` |
| `SKILLS_GITOPS_REPO`, `_OWNER`, `_BRANCH`, `_BASE_PATH`, `_INTERVAL`, `_PRUNE` | The same as for workflows. Base path `arbetern/skills`. | as above | `skills.gitops.*` |

## Integration credentials

All optional. An integration without its credential is not offered to any session. In the chart each is a key of the Secret, named like the variable in lower case with dashes (`ATLASSIAN_API_TOKEN` is `secretValues.atlassian-api-token`). Which guide covers each integration, and its policy id, is listed in [SETUP.md](SETUP.md#integrations).

| Variable | What it does | Default |
|---|---|---|
| `GITHUB_APP_ID`, `GITHUB_APP_PRIVATE_KEY` | GitHub access as a GitHub App. Set together. The key is PEM, raw or base64. | none |
| `GITHUB_APP_INSTALLATION_ID` | Which installation to use when the App has several. | the only installation |
| `GITHUB_TOKEN` | GitHub access with a token, when no App is set. | none |
| `ATLASSIAN_URL` | Atlassian site URL. | none |
| `ATLASSIAN_EMAIL`, `ATLASSIAN_API_TOKEN` | Basic authentication. | none |
| `ATLASSIAN_CLIENT_ID`, `ATLASSIAN_CLIENT_SECRET` | OAuth 2.0 client credentials, instead of email and token. | none |
| `JIRA_PROJECT` | Default Jira project key. | none |
| `NVD_API_KEY` | NVD API key for CVE lookups. | none |
| `SF_CONSUMER_KEY`, `SF_CONSUMER_SECRET` | Salesforce connected app. | none |
| `SF_LOGIN_URL` | Salesforce login host. | `https://login.salesforce.com` |
| `CHORUS_API_TOKEN` | Chorus API token. | none |
| `CHORUS_BASE_URL` | Chorus API host. | `https://chorus.ai` |
| `DD_API_KEY_US`, `DD_APP_KEY_US` | Datadog US site. | none |
| `DD_API_KEY_EU`, `DD_APP_KEY_EU` | Datadog EU site. | none |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, `AWS_PROFILE`, `AWS_ROLE_ARN`, `AWS_WEB_IDENTITY_TOKEN_FILE`, `AWS_SHARED_CREDENTIALS_FILE` | The standard AWS credential chain. Any of them present turns the AWS tools on. | none |
| `AWS_INTEGRATION_ACCESS_KEY_ID`, `AWS_INTEGRATION_SECRET_ACCESS_KEY`, `AWS_INTEGRATION_SESSION_TOKEN` | Static keys for Cost Explorer and Athena alone, ahead of the chain, which the S3 tools, state bucket and vector index keep using. The chart sets them instead of `AWS_ACCESS_KEY_ID` when the pod has a role of its own. | none |
| `AWS_REGION` | Region that signs Cost Explorer calls. | `us-east-1` |
| `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET` | Service principal for Azure Cost Management. | none |
| `AZURE_BILLING_ACCOUNT_ID` | EA enrollment number; queries use the billing-account scope. | none |
| `AZURE_MANAGEMENT_GROUP_ID` | Management group scope. | the tenant root group |
| `AZURE_AUTHORITY_HOST`, `AZURE_MANAGEMENT_HOST` | Sovereign-cloud endpoints. | the public cloud |
| `DATABRICKS_HOST`, `DATABRICKS_CLIENT_ID`, `DATABRICKS_CLIENT_SECRET` | Workspace URL and service principal. | none |
| `DATABRICKS_WAREHOUSE_ID` | SQL warehouse that runs statements. | the smallest serverless one the principal can use |
| `DATABRICKS_ALLOWED_HOSTS` | Comma-separated extra workspace URLs `databricks_query` may name. Workspaces that hold customer data belong in `DATABASE_POLICY` instead. | empty |
| `CLICKHOUSE_KEY_ID`, `CLICKHOUSE_KEY_SECRET`, `CLICKHOUSE_ORGANIZATION_ID` | ClickHouse Cloud API key, for usage cost. | none |
| `CLICKHOUSE_QUERY_DSNS` | Comma-separated `http(s)://user:password@host:port/database` URLs of ClickHouse servers, each with a read-only user, for SQL. | none |
| `POSTGRES_DSNS` | Comma-separated `postgres://user:password@host:port/database` URLs, each with a read-only role. | none |
| `DATABASE_MASKING_KEY` | At least 32 random bytes keying the hashes that PostgreSQL and ClickHouse lookups and configuration reads mask with; without it neither is offered. See [DATABASES.md](DATABASES.md#masking). | none |
| `DATABASE_POLICY` | JSON data policy for the database tools: shared schemas, lookup and masking additions, configuration tables, Databricks data workspaces. Set from the chart's `databases.policy`. See [DATABASES.md](DATABASES.md#the-data-policy). | defaults |
| `FRESHDESK_DOMAIN`, `FRESHDESK_API_KEY` | Freshdesk. | none |
| `FRESHCHAT_URL`, `FRESHCHAT_API_TOKEN` | Freshchat. | none |
| `FRESHWORKS_CRM_DOMAIN`, `FRESHWORKS_CRM_API_KEY` | Freshworks CRM. | none |
| `DOCUMENT360_API_KEY` | Document360 API key. | none |
| `DOCUMENT360_PROJECT_ID` | Project, when the key sees several. | discovered |
| `DOCUMENT360_REGION` | API region: `eu`, `us` or `ca`. | `eu` |
| `GRAFANA_URL`, `GRAFANA_SERVICE_ACCOUNT_TOKEN` | Grafana instance and token. | none |
| `FIGMA_API_TOKEN` | Figma personal or plan access token. | none |
| `FIGMA_TEAM_IDS` | Comma-separated Figma team ids or links, listed when a request names no team. | none |
| `GOOGLE_CREDENTIALS_JSON` | Service-account key, base64 or raw JSON. | none |
| `GOOGLE_DRIVE_FOLDER_IDS` | Comma-separated folders to confine the connector to. | every shared folder |
| `GOOGLE_SCOPES` | OAuth scopes of the service account. | spreadsheets and read-only Drive |
