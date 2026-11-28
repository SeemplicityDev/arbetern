<p align="center">
  <img src="assets/logo-full-text.png" alt="Arbetern" width="400">
</p>

<p align="center">
  <a href="https://github.com/justmike1/arbetern/stargazers"><img src="https://img.shields.io/github/stars/justmike1/arbetern?style=social" alt="Stars"></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/justmike1/arbetern" alt="License"></a>
  <a href="Dockerfile"><img src="https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white" alt="Docker"></a>
</p>

<p align="center"><em>Yiddish for "workers." (with a typo, but it's cooler)</em></p>

arbetern is an engineering assistant for a Slack workspace. A person mentions the bot. arbetern checks who they are and what they may reach, a small self-hosted model (the planner) shapes a harness for that one request, and the request runs as a session: an opencode process in its own Kubernetes pod. The pod reaches the model, the integrations and git only through arbetern, and never further than the person who opened it may.

- **One bot, no commands.** Mention it, reply in a thread it answers in, send it a direct message, or use the composer in the console.
- **A harness per request.** The planner rewrites the request and picks the skills, the model tier and the pod size. Without a planner the request runs unchanged on a default harness.
- **A pod per session.** Follow-ups in the same thread go to the same session until it is done or idle.
- **Access per person.** One policy document grants each integration's reads and writes to people, Slack user groups, addresses or domains. Some writes ask the person to confirm in Slack first. Every call is in an audit log.
- **Unattended work.** Workflows, dashboards and projects run as sessions of a service principal that the policy declares.

## Request path

```
Slack (Socket Mode)            console (behind an auth proxy)
        |                               |
        v                               v
+------------------------- arbetern --------------------------+
| 1. who is asking          Slack profile, user groups        |
| 2. may they use it        access policy: use                |
| 3. open or find session   one per thread, limits per person |
| 4. plan (optional)        planner: prompt, skills, model,   |
|                           pod size                          |
| 5. start the pod          a Job in the sessions namespace   |
+------+---------------------------------------^--------------+
       | creates Job                           | session gateway, port 8081
       v                                       | (token of that one session)
+--- session pod: opencode + supervisor -------+--------------+
| /v1/session/*   prompts in, events out                      |
| /anthropic      model calls; arbetern adds the API key      |
| /mcp            integration tools, each call checked        |
|                 against the policy for the person           |
| /git            clone, fetch and push through arbetern      |
+-------------------------------------------------------------+
```

The pod has no credentials of its own and no network route except cluster DNS and the gateway. Answers go back to the Slack thread or the console as events arrive. All state lives in one S3 bucket.

## Quick start

### Local

A local run keeps state in memory and runs each session as a child process instead of a pod. It needs Go 1.27 and an `opencode` binary of the version the session image pins (`OPENCODE_VERSION` in [runner/Dockerfile](runner/Dockerfile)).

```sh
export SLACK_BOT_TOKEN=xoxb-...        # see docs/SLACK_BOT.md
export SLACK_APP_TOKEN=xapp-...
export ANTHROPIC_API_KEY=sk-ant-...
export S3_BACKEND_ARN=memory           # state in process memory, lost on exit
export SESSIONS_RUNNER=local
export SESSIONS_LOCAL_ROOT=/tmp/arbetern-sessions
export SESSIONS_OPENCODE_BIN=/path/to/opencode   # default: opencode on PATH
export ACCESS_ADMINS=email:you@example.com
export TRUSTED_PROXY_CIDRS=127.0.0.1/32          # local only, see below
go run .
```

The console is at `http://localhost:8080`, the session gateway at `127.0.0.1:8081`.

A new state has no access policy, so every request is denied until one is saved. The console API takes the signed-in person from the `X-Auth-Request-Email` header and believes it only from `TRUSTED_PROXY_CIDRS`. With `127.0.0.1/32` any local process can claim any address, which is acceptable on a workstation and nowhere else:

```sh
curl -s -H 'X-Auth-Request-Email: you@example.com' localhost:8080/api/me
curl -s -X PUT -H 'X-Auth-Request-Email: you@example.com' \
  --data @policy.json localhost:8080/api/access/policy
```

The address must belong to a member of the Slack workspace. [docs/ACCESS.md](docs/ACCESS.md) has an example `policy.json`.

To run without Slack or Anthropic, point `SLACK_API_URL` and `ANTHROPIC_BASE_URL` at stubs that speak those APIs. No stub ships with the repository.

### Kubernetes

Three charts, installed in this order. The examples run everything in the namespace `arbetern`: session pods run next to the server, fenced by their labels. They can also have a namespace of their own ([docs/SESSIONS.md](docs/SESSIONS.md#the-helm-sessions-chart)).

1. **Build the two images.** The server image from [Dockerfile](Dockerfile), the session image from [runner/Dockerfile](runner/Dockerfile):

   ```sh
   docker buildx build --platform linux/arm64,linux/amd64 -t registry.example.com/arbetern/server:1.0.0 --push .
   docker buildx build -f runner/Dockerfile --platform linux/arm64,linux/amd64 -t registry.example.com/arbetern/session:1.0.0 --push .
   ```

2. **`helm-sessions`**: the fence around session pods (admission rules, network policy and quota) and the Job templates. Install it into the server's namespace, and set `namespace` to that namespace; any other `namespace` is one it creates for session pods. The session image is pinned by digest.

   ```sh
   kubectl create namespace arbetern
   helm upgrade --install arbetern-sessions ./helm-sessions --namespace arbetern \
     --set namespace=arbetern \
     --set image.repository=registry.example.com/arbetern/session \
     --set image.digest=sha256:<digest of the session image>
   ```

3. **`helm-planner`** (optional): the planner model. Its NOTES print the address to give the server.

   ```sh
   helm upgrade --install arbetern-planner ./helm-planner --namespace arbetern
   ```

4. **`helm`**: the server. Start from [deploy.example.values.yaml](deploy.example.values.yaml).

   ```sh
   cp deploy.example.values.yaml deploy.local.values.yaml   # fill in; never commit it
   helm dependency build ./helm
   helm upgrade --install arbetern ./helm --namespace arbetern -f deploy.local.values.yaml
   ```

The server chart's NOTES print the values the other two releases must agree on and the commands that check the result. [docs/SESSIONS.md](docs/SESSIONS.md) explains each piece.

## Guides

| Topic | Guide |
|---|---|
| The Slack app: Socket Mode, events, scopes, how threads behave | [docs/SLACK_BOT.md](docs/SLACK_BOT.md) |
| Who may do what: the policy, roles, service principals, confirmations, audit | [docs/ACCESS.md](docs/ACCESS.md) |
| Sessions, their limits, the gateway and the Kubernetes side | [docs/SESSIONS.md](docs/SESSIONS.md) |
| The planner model | [docs/PLANNER.md](docs/PLANNER.md) |
| Workflows and dashboards | [docs/WORKFLOWS.md](docs/WORKFLOWS.md) |
| Workflows and dashboards from a git repository | [docs/GITOPS.md](docs/GITOPS.md) |
| Projects | [docs/PROJECTS.md](docs/PROJECTS.md) |
| MCP connectors | [docs/MCP.md](docs/MCP.md) |
| What lives where in the state bucket | [docs/STATE.md](docs/STATE.md) |

Integrations. Each guide says how to obtain and set the credential; who may use an integration is granted in the access policy under the id in the second column.

| Integration | Policy id | Guide |
|---|---|---|
| Slack | `slack` | [docs/SLACK_BOT.md](docs/SLACK_BOT.md) |
| GitHub | `github` | [docs/GITHUB_APP.md](docs/GITHUB_APP.md), or a token: [docs/GITHUB_PAT.md](docs/GITHUB_PAT.md) |
| Jira and Confluence | `atlassian` | [docs/ATLASSIAN.md](docs/ATLASSIAN.md) |
| AWS Cost Explorer, Athena, S3 objects | `aws` | [docs/AWS.md](docs/AWS.md) |
| Azure Cost Management | `azure` | [docs/AZURE.md](docs/AZURE.md) |
| Chorus | `chorus` | [docs/CHORUS.md](docs/CHORUS.md) |
| ClickHouse | `clickhouse` | [docs/CLICKHOUSE.md](docs/CLICKHOUSE.md) |
| Databricks SQL | `databricks` | [docs/DATABRICKS.md](docs/DATABRICKS.md) |
| Datadog | `datadog` | `DD_API_KEY_US` / `DD_APP_KEY_US`, `DD_API_KEY_EU` / `DD_APP_KEY_EU` |
| Document360 | `document360` | [docs/DOCUMENT360.md](docs/DOCUMENT360.md) |
| Freshdesk, Freshchat, Freshworks CRM | `freshworks` | [docs/FRESHWORKS.md](docs/FRESHWORKS.md) |
| Google Drive and Sheets | `google` | [docs/GOOGLE.md](docs/GOOGLE.md) |
| Grafana | `grafana` | [docs/GRAFANA.md](docs/GRAFANA.md) |
| Salesforce | `salesforce` | [docs/SALESFORCE.md](docs/SALESFORCE.md) |
| NVD (CVE lookups) | `nvd` | `NVD_API_KEY`, optional |
| PyPI release lookups | `pypi` | no credential |
| Fetching a public URL | `web` | no credential |
| arbetern's own workflows and dashboards | `arbetern` | no credential |
| An MCP connector | `mcp:<connector id>` | [docs/MCP.md](docs/MCP.md) |

## Console

The console is served on `PORT` and shows Overview, Sessions, Profile, Integrations, Skills and instructions, Connectors, Workflows, Dashboards, Projects, Pull requests, Tickets, Usage, Changelog and Admin. It is served with a strict Content-Security-Policy and makes no third-party request.

arbetern has no login of its own. An auth proxy in front signs people in and sets `X-Auth-Request-Email`; arbetern believes that header only from the address ranges in `TRUSTED_PROXY_CIDRS`. Without that setting every console request is anonymous and the console API answers 401. See [docs/ACCESS.md](docs/ACCESS.md#console-identity).

## Settings

Every setting is an environment variable. The Helm chart sets most of them from its own values; the last column names the value, and the render refuses a chart-owned name under `env`. Durations are Go durations (`90s`, `30m`, `8h`).

### Required

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `SLACK_BOT_TOKEN` | Bot token of the Slack app. | none, required | `secretValues.slack-bot-token` |
| `SLACK_APP_TOKEN` | App-level token for Socket Mode. | none, required | `secretValues.slack-app-token` |
| `ANTHROPIC_API_KEY` | The session gateway adds it to every model call. Pods never see it. | none, required | `secretValues.anthropic-api-key` |
| `S3_BACKEND_ARN` | State bucket with an optional key prefix: `arn:aws:s3:::bucket[/prefix]`, `s3://bucket[/prefix]` or `bucket[/prefix]`. `memory` keeps state in the process, for local runs. | none, required | `state.s3.arn` |

### Server and console

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `PORT` | Console and API listener. | `8080` | `env.PORT` (must equal `containerPort`) |
| `APP_URL` | Public base URL of the console, used for links in Slack messages and Jira stamps. | empty | `env.APP_URL` |
| `UI_HEADER` | Title shown in the console header. | `arbetern` | `env.UI_HEADER` |
| `TRUSTED_PROXY_CIDRS` | Comma-separated ranges whose `X-Auth-Request-Email` and `X-Forwarded-For` headers are believed. Empty: every console request is anonymous. | empty | `console.trustedProxyCIDRs` |
| `UI_ALLOWED_CIDRS` | Comma-separated ranges that may reach the console and API at all. `/healthz` is exempt. | empty, no restriction | `env.UI_ALLOWED_CIDRS` |
| `ACCESS_ADMINS` | Comma-separated subjects who may edit the access policy: `group:<id>`, `user:<id>`, `email:<address>`, `domain:<domain>`. | empty, nobody | `access.admins` |
| `SLACK_API_URL` | Slack API endpoint to call instead of Slack's own. | Slack's API | `env.SLACK_API_URL` |
| `ANTHROPIC_BASE_URL` | Anthropic-compatible endpoint the gateway sends model calls to. | `https://api.anthropic.com` | `env.ANTHROPIC_BASE_URL` |
| `SOCKET_MODE_DEBUG` | `1` logs the Socket Mode connection at wire level. | off | `env.SOCKET_MODE_DEBUG` |
| `MCP_ALLOWED_ENV` | Comma-separated variables an MCP connector header may expand with `${NAME}`, besides `MCP_*`. | empty | `env.MCP_ALLOWED_ENV` |

### Sessions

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
| `SESSIONS_IDLE_TIMEOUT` | A session without activity ends. | `30m` | `sessions.idleTimeout` |
| `SESSIONS_MAX_LIFETIME` | Hard cap on one session. | `8h` | `sessions.maxLifetime` |
| `SESSIONS_START_DEADLINE` | How long a request waits for its pod to check in. | `2m` | `sessions.startDeadline` |
| `SESSIONS_START_GRACE` | How long past the start deadline a session may still start while its pod is pending or running. | `8m` | `sessions.startGrace` |
| `SESSIONS_MAX_OPEN` | Sessions open at once, across everyone. | `40` | `sessions.maxOpen` |
| `SESSIONS_MAX_PER_PERSON` | Sessions one person may have open. | `4` | `sessions.maxPerPerson` |
| `SESSIONS_MAX_STEPS` | Model steps in one request of a session. | `200` | `sessions.maxSteps` |
| `SESSIONS_MAX_TOKENS` | Model tokens one session may spend, cached input included. `0` removes the cap. | `60000000` | `sessions.maxTokens` |

### Planner and models

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `PLANNER_URL` | Base URL of the planner. Empty: requests run unplanned. | empty | `planner.url` |
| `PLANNER_MODEL` | Model name sent to the planner. | `planner` | `planner.model` |
| `PLANNER_SLOTS` | Planner calls in flight at once; match the planner's `parallel`. | `2` | `planner.slots` |
| `PLANNER_PLAN_TIMEOUT` | Longest wait for the plan of a new session. | `20s` | `planner.planTimeout` |
| `PLANNER_REWRITE_TIMEOUT` | Longest wait for the rewrite of a follow-up. | `4s` | `planner.rewriteTimeout` |
| `PLANNER_NARROW_TOOLS` | `true` lets the plan cut down the tools a session is offered. | `false` | `planner.narrowTools` |
| `PLANNER_PROFILES_PER_HOUR` | Profiles the planner may write in one hourly pass; `0` writes none. | `6` | `planner.profilesPerHour` |
| `MODEL_FAST` | Model of the fast tier: a label (`haiku`, `sonnet`, `opus`, `fable`) or an Anthropic model ID. | `haiku` | `models.fast` |
| `MODEL_GENERAL` | Model of the general tier. | `sonnet` | `models.general` |
| `MODEL_CODE` | Model of the code tier. | `sonnet` | `models.code` |
| `MODEL_HEAVY` | Model of the heavy tier. | `opus` | `models.heavy` |
| `LLM_PRICE_OVERRIDES` | JSON object of model prices laid over the fetched price table. | empty | `env.LLM_PRICE_OVERRIDES` |
| `PRICE_SOURCE_URL` | Where the model price table is fetched from. Set it empty to use only the built-in table and the overrides. | the LiteLLM price file on GitHub | `env.PRICE_SOURCE_URL` |

### State and memory

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `S3_VECTORS_INDEX_ARN` | S3 Vectors index that makes per-person memory semantic. | empty, recency only | `state.vectors.indexArn` |
| `EMBEDDING_MODEL` | Bedrock embedding model for the index. | `amazon.titan-embed-text-v2:0` | `state.vectors.embeddingModel` |
| `EMBEDDING_DIMENSIONS` | Vector size; must equal the index dimension. | per model | `state.vectors.dimensions` |
| `BEDROCK_REGION` | Region of the embedding model. | empty | `env.BEDROCK_REGION` |
| `AWS_BEARER_TOKEN_BEDROCK` | Bedrock API key for the embedding calls, instead of SigV4 credentials. | empty | `secretValues.bedrock-api-key` |

### Workflows, dashboards and projects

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

### Integration credentials

All optional. An integration without its credential is not offered to any session. In the chart each is a key of the Secret, named like the variable in lower case with dashes (`ATLASSIAN_API_TOKEN` is `secretValues.atlassian-api-token`).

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
| `AWS_REGION` | Region that signs Cost Explorer calls. | `us-east-1` |
| `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET` | Service principal for Azure Cost Management. | none |
| `AZURE_BILLING_ACCOUNT_ID` | EA enrollment number; queries use the billing-account scope. | none |
| `AZURE_MANAGEMENT_GROUP_ID` | Management group scope. | the tenant root group |
| `AZURE_AUTHORITY_HOST`, `AZURE_MANAGEMENT_HOST` | Sovereign-cloud endpoints. | the public cloud |
| `DATABRICKS_HOST`, `DATABRICKS_CLIENT_ID`, `DATABRICKS_CLIENT_SECRET` | Workspace URL and service principal. | none |
| `DATABRICKS_WAREHOUSE_ID` | SQL warehouse that runs statements. | one the principal can use |
| `DATABRICKS_ALLOWED_HOSTS` | Comma-separated extra workspace URLs a query may name. | empty |
| `CLICKHOUSE_KEY_ID`, `CLICKHOUSE_KEY_SECRET`, `CLICKHOUSE_ORGANIZATION_ID` | ClickHouse Cloud API key, for usage cost. | none |
| `CLICKHOUSE_QUERY_ENDPOINT`, `CLICKHOUSE_QUERY_USER`, `CLICKHOUSE_QUERY_PASSWORD` | A read-only database user, for SQL. | none |
| `FRESHDESK_DOMAIN`, `FRESHDESK_API_KEY` | Freshdesk. | none |
| `FRESHCHAT_URL`, `FRESHCHAT_API_TOKEN` | Freshchat. | none |
| `FRESHWORKS_CRM_DOMAIN`, `FRESHWORKS_CRM_API_KEY` | Freshworks CRM. | none |
| `DOCUMENT360_API_KEY` | Document360 API key. | none |
| `DOCUMENT360_PROJECT_ID` | Project, when the key sees several. | discovered |
| `DOCUMENT360_REGION` | API region: `eu`, `us` or `ca`. | `eu` |
| `GRAFANA_URL`, `GRAFANA_SERVICE_ACCOUNT_TOKEN` | Grafana instance and token. | none |
| `GOOGLE_CREDENTIALS_JSON` | Service-account key, base64 or raw JSON. | none |
| `GOOGLE_DRIVE_FOLDER_IDS` | Comma-separated folders to confine the connector to. | every shared folder |
| `GOOGLE_SCOPES` | OAuth scopes of the service account. | spreadsheets and read-only Drive |

## Contributing

Pull requests are disabled on this repository. Contributions are accepted through issues only: [open an issue](https://github.com/justmike1/arbetern/issues) to report bugs, request features or propose changes.

## License

Apache License 2.0, see [LICENSE](LICENSE).
