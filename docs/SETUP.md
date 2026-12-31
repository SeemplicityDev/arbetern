# Setting up arbetern

This guide takes arbetern from nothing to a running deployment: a local trial first, then Kubernetes, the first access policy, the console and the integrations. What each setting does is in [CONFIGURATION.md](CONFIGURATION.md); how the pieces fit together is in the [README](../README.md).

## What you need

- A Slack app in Socket Mode, with its bot token and app-level token. [SLACK_BOT.md](SLACK_BOT.md) walks through it.
- An Anthropic API key, or a Databricks workspace whose Claude models a service principal may query ([DATABRICKS.md](DATABRICKS.md#model-provider)).
- An S3 bucket for state. A local trial can keep state in memory instead.
- For a deployment, a Kubernetes cluster: every session runs as a Job. A local trial runs sessions as child processes and needs Go 1.27 and an `opencode` binary of the version the session image pins (`OPENCODE_VERSION` in [runner/Dockerfile](../runner/Dockerfile)).
- Optional: somewhere to run the planner (CPU is enough, see [PLANNER.md](PLANNER.md)), an S3 Vectors index and Bedrock access for semantic memory ([STATE.md](STATE.md)), and the credentials of the integrations you want.

## Run it locally

A local run keeps state in memory and runs each session as a child process instead of a pod.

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

A new state has no access policy, so every request is denied until one is saved. The console API takes the signed-in person from the `X-Auth-Request-Email` header and believes it only from `TRUSTED_PROXY_CIDRS`. With `127.0.0.1/32` and no `TRUSTED_PROXY_SECRET` any local process can claim any address, which is acceptable on a workstation and nowhere else (startup warns about it):

```sh
curl -s -H 'X-Auth-Request-Email: you@example.com' localhost:8080/api/me
curl -s -X PUT -H 'X-Auth-Request-Email: you@example.com' \
  --data @policy.json localhost:8080/api/access/policy
```

The address must belong to a member of the Slack workspace. [ACCESS.md](ACCESS.md) has an example `policy.json`.

To run without Slack or Anthropic, point `SLACK_API_URL` and `ANTHROPIC_BASE_URL` at stubs that speak those APIs. No stub ships with the repository.

## Install on Kubernetes

Three charts, installed in this order. The examples run everything in the namespace `arbetern`: session pods run next to the server, fenced by their labels. They can also have a namespace of their own ([SESSIONS.md](SESSIONS.md#the-helm-sessions-chart)).

1. **Build the two images.** The server image from [Dockerfile](../Dockerfile), the session image from [runner/Dockerfile](../runner/Dockerfile):

   ```sh
   docker buildx build --platform linux/arm64,linux/amd64 -t registry.example.com/arbetern/server:1.0.0 --push .
   docker buildx build -f runner/Dockerfile --platform linux/arm64,linux/amd64 -t registry.example.com/arbetern/session:1.0.0 --push .
   ```

2. **`helm-sessions`**: the fence around session pods (admission rules, network policy and quota) and the Job templates. Install it into the server's namespace. Its defaults, `namespace` and `orchestrator.namespace` both `arbetern`, run session pods there; in another namespace set both to it. A `namespace` that differs from `orchestrator.namespace` is one the chart creates for session pods. The session image is pinned by digest, or follows a tag ([SESSIONS.md](SESSIONS.md#the-session-image)).

   ```sh
   kubectl create namespace arbetern
   helm upgrade --install arbetern-sessions ./helm-sessions --namespace arbetern \
     --set image.repository=registry.example.com/arbetern/session \
     --set image.digest=sha256:<digest of the session image>
   ```

3. **`helm-planner`** (optional): the planner model. Its NOTES print the address to give the server.

   ```sh
   helm upgrade --install arbetern-planner ./helm-planner --namespace arbetern
   ```

4. **`helm`**: the server. Start from [deploy.example.values.yaml](../deploy.example.values.yaml).

   ```sh
   cp deploy.example.values.yaml deploy.local.values.yaml   # fill in; never commit it
   helm dependency build ./helm
   helm upgrade --install arbetern ./helm --namespace arbetern -f deploy.local.values.yaml
   ```

The server chart's NOTES print the values the other two releases must agree on and the commands that check the result. [SESSIONS.md](SESSIONS.md) explains each piece, and [CONFIGURATION.md](CONFIGURATION.md) names the chart value of every setting.

## The first access policy

Until a policy is saved, everyone is denied. Set `ACCESS_ADMINS` (chart value `access.admins`) to the people who may edit it, sign in to the console as one of them, open **Access → Policy**, add your audiences and services, tick what each may do and save. Start small: your own domain allowed to use the assistant, the integrations you have configured, and the service principals your workflows and projects need. [ACCESS.md](ACCESS.md#installing-the-first-policy) has the details and an example.

## The console and its auth proxy

The console is served on `PORT`. Its menu holds Overview, Sessions, Pull requests, Tickets, Workflows, Projects, Dashboards, Skills, Connections, Context, Usage, Access and Stored state, with Subscription and Gateway where they are turned on ([SUBSCRIPTIONS.md](SUBSCRIPTIONS.md#turn-it-on), [GATEWAY.md](GATEWAY.md#turn-it-on)), and its profile menu opens Profile, What's new, the API reference, the [architecture guide](ARCHITECTURE.md) and, under the themes, the [design guide](DESIGN.md). It is served with a strict Content-Security-Policy and makes no third-party request.

arbetern has no login of its own. An auth proxy in front signs people in and sets `X-Auth-Request-Email`; arbetern believes that header only from the address ranges in `TRUSTED_PROXY_CIDRS`, and only from requests that also carry the proxy secret `TRUSTED_PROXY_SECRET` in `X-Arbetern-Proxy-Secret`. Without the ranges every console request is anonymous and the console API answers 401. Without the secret any pod in those ranges can claim any identity, so startup warns.

The server chart can run oauth2-proxy for you (`oauth2-proxy.enabled`, with `console.trustedProxyCIDRs` set to the pod network). It then generates the proxy secret on the first install, keeps it in the Secret `<release>-proxy-secret` across upgrades, and gives it to both the proxy and arbetern; nothing needs to be set. See [ACCESS.md](ACCESS.md#console-identity), which also covers an auth proxy of your own and rotating the secret.

### The console API

**API reference** in the profile menu opens a reference of every endpoint behind the console, served as OpenAPI 3.1 at `/api/openapi.json`, with a form to try each one with your own session. A script calls the same API with an [API key](ACCESS.md#api-keys), which an access admin creates under **Access → API keys** and which does only what its own permission set lists:

```sh
curl -H "Authorization: Bearer $ARBETERN_API_KEY" https://ai.example.local/api/me
```

The bundled oauth2-proxy lets `/api/` skip its sign-in for this, and arbetern answers 401 to an API request with neither a sign-in nor a valid key; [ACCESS.md](ACCESS.md#keys-and-the-auth-proxy) has the details. For a one-off, a script can also send the header your browser is signed in with. It acts as you, with your roles, until your sign-in expires. Where the [gateway](GATEWAY.md) is on, **Copy the OAuth header** at the top of the reference copies it:

```sh
ARBETERN_HEADER="$(pbpaste)"    # on Linux: wl-paste, or xclip -o -selection clipboard
curl -H "$ARBETERN_HEADER" https://ai.example.local/api/me
```

Without the gateway, copy the value of the cookie the proxy set (`_oauth2_proxy` with the bundled oauth2-proxy) from the browser's developer tools, and send it with `curl -b "_oauth2_proxy=$ARBETERN_COOKIE"`.

Startup logs a warning for any route the reference does not describe, and for any route outside access management that no API key could be granted.

The console keeps what it reads in memory, per tab: [`ui/js/cache.ts`](../ui/js/cache.ts) says how long each answer is served without asking, and which writes make which answers stale (in every open tab). An older answer is shown at once while it is asked for again with `If-None-Match`; the server tags each answer to a GET with an `ETag` and answers 304 when it has not changed. Nothing is written to the browser's disk cache: API answers stay `Cache-Control: no-store`.

The console's own files are the exception. The shell maps every module to a URL carrying a hash of its content (an import map, admitted by its hash in the shell's `Content-Security-Policy`), and a file asked for by its current hash is served `immutable`, so a browser loads each one once per deploy. The shell itself is never cached. Answers to GET requests and the console's files are gzip-compressed for clients that accept it; the desktop app does not ask for it and gets them as before.

On the server, lists that come from slower services (GitHub pull requests, Jira tickets, the changelog, Slack user groups) are served from memory while a fresher copy is fetched in the background, and are never served older than a bound of their own. Identity and membership lookups behind every request are shared by requests that need the same one at the same time, and are renewed in the background shortly before they expire, so nothing is served past its lifetime.

## Integrations

Each guide says how to obtain and set the credential. An integration without its credential is not offered to any session. Who may use an integration is granted in the access policy under the id in the second column.

| Integration | Policy id | Guide |
|---|---|---|
| Slack | `slack` | [SLACK_BOT.md](SLACK_BOT.md) |
| GitHub | `github` | [GITHUB_APP.md](GITHUB_APP.md), or a token: [GITHUB_PAT.md](GITHUB_PAT.md) |
| Jira and Confluence | `atlassian` | [ATLASSIAN.md](ATLASSIAN.md) |
| AWS Cost Explorer, Athena, S3 objects | `aws` | [AWS.md](AWS.md) |
| Azure Cost Management | `azure` | [AZURE.md](AZURE.md) |
| Chorus | `chorus` | [CHORUS.md](CHORUS.md) |
| ClickHouse | `clickhouse`, `clickhouse-lookup`, `clickhouse-diagnose` | [CLICKHOUSE.md](CLICKHOUSE.md), [DATABASES.md](DATABASES.md) |
| Databricks SQL | `databricks`, `databricks-data` | [DATABRICKS.md](DATABRICKS.md), [DATABASES.md](DATABASES.md) |
| Datadog | `datadog` | `DD_API_KEY_US` / `DD_APP_KEY_US`, `DD_API_KEY_EU` / `DD_APP_KEY_EU`. On the application key, `datadog_get_on_call` needs the On-Call Read scope (`on_call_read`), and Teams Read (`teams_read`) to find a team by its handle; `datadog_create_page` needs On-Call Page (`on_call_page`). Paging is the only Datadog tool that writes, so `datadog` write in the access policy means paging. |
| Document360 | `document360` | [DOCUMENT360.md](DOCUMENT360.md) |
| Figma | `figma` | [FIGMA.md](FIGMA.md) |
| Freshdesk, Freshchat, Freshworks CRM | `freshworks` | [FRESHWORKS.md](FRESHWORKS.md) |
| Google Drive and Sheets | `google` | [GOOGLE.md](GOOGLE.md) |
| Grafana | `grafana` | [GRAFANA.md](GRAFANA.md) |
| PostgreSQL | `postgres`, `postgres-lookup`, `postgres-config` | [POSTGRES.md](POSTGRES.md), [DATABASES.md](DATABASES.md) |
| Salesforce | `salesforce` | [SALESFORCE.md](SALESFORCE.md) |
| NVD (CVE lookups) | `nvd` | `NVD_API_KEY`, optional |
| PyPI release lookups | `pypi` | no credential |
| Fetching a public URL | `web` | no credential |
| A browser in code sessions | `browser` | [BROWSER.md](BROWSER.md) |
| Downloads in code sessions: packages, images | `downloads` | [DOWNLOADS.md](DOWNLOADS.md) |
| arbetern's own workflows and dashboards | `arbetern` | no credential |
| An MCP connector | `mcp:<connector id>` | [MCP.md](MCP.md) |

## Next steps

- Schedule work: [WORKFLOWS.md](WORKFLOWS.md), and keep the definitions in git with [GITOPS.md](GITOPS.md).
- Give arbetern a standing goal on a repository: [PROJECTS.md](PROJECTS.md).
- Add the organization's knowledge as skills, in the console or [from git](GITOPS.md#skills), offered to the people it is for. See the [README](../README.md#context-what-a-session-knows) for how a session uses them.
- Connect any MCP server: [MCP.md](MCP.md).
