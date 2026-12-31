# Access

Who may use arbetern, and what a request may reach, is decided per person by one document: the access policy. Anything the policy does not list is denied. This guide covers the policy, how arbetern knows who is asking, service principals for unattended work, API keys for scripts, confirmations, the audit log and how the first policy gets installed.

## Principals

Every request acts for a principal.

- **A person** is a member of the Slack workspace, identified by their Slack user id. arbetern reads the profile, the email address and the user-group memberships from Slack. In Slack the person is whoever wrote the message. In the console the person is the Slack member whose email address equals the signed-in address (see [Console identity](#console-identity)).
- **A service principal** is a name the policy declares under `services`, for work nobody is present for: workflow runs, dashboard renders, project rounds. Its id is `svc:<name>`.
- **An API key** is a credential an access admin creates for a script that calls the console API. It acts as itself, never as a person, and holds only what its own permission set lists: the policy's `use`, `integrations` and `roles` do not apply to it. Its id is `key:<id>`. See [API keys](#api-keys).

Bots, guests, people from other workspaces and deactivated accounts are **external**. In Slack their messages are ignored. Elsewhere `*`, `group:` and `domain:` subjects never match them; only a `user:` or `email:` subject that names them does. A deactivated account is denied everything.

Profiles and group memberships are cached for five minutes, so a change in Slack takes up to that long to arrive.

## The policy document

The policy is one JSON object stored in the state bucket at `policy/guardrail.json`. Unknown fields are rejected.

Access admins edit it in the console under **Access → Policy**, without writing JSON:

- **People and groups** is a grid of checkboxes with one column per audience (everyone, a domain, a Slack group picked by name, an email address or a Slack user): whether it may use the assistant, its console roles, the services whose runs it may start, and read (R) or write (W) on each integration.
- **Service principals** has one column per service, with the Slack channels it may post in, how many workflows, dashboards and projects run as it, and read or write on each integration. Services that runs name but the policy does not declare are listed with an **Add** button.
- **Confirm first** lists the write tools this deployment offers, per integration; the tools that always ask are shown apart.

Changes are staged until **Save policy**, and the bar above the grids lists them. A save writes the same document, rebuilding only the parts you changed and keeping the rest exactly as it was stored.

```json
{
  "version": 7,
  "use": ["domain:example.com", "group:S0123456789"],
  "integrations": {
    "slack":      { "read": ["*"], "write": ["*"] },
    "github":     { "read": ["*"], "write": ["group:S0123456789"] },
    "atlassian":  { "read": ["*"], "write": ["*"] },
    "datadog":    { "read": ["group:S0123456789", "email:oncall@example.com"] },
    "aws":        { "read": ["group:S0234567890"] },
    "salesforce": { "read": ["group:S0345678901"] },
    "web":        { "read": ["*"] },
    "arbetern":   { "read": ["*"], "write": ["user:U0123456789"] },
    "mcp:acme-wiki": { "read": ["*"], "write": ["group:S0123456789"] }
  },
  "confirm": ["open_pull_request", "post_slack_message"],
  "roles": {
    "project_admin":   ["group:S0123456789"],
    "connector_admin": ["email:admin@example.com"],
    "state_viewer":    ["email:admin@example.com"],
    "workflow_admin":  ["group:S0123456789"],
    "dashboard_admin": ["group:S0234567890"],
    "skill_admin":     ["email:admin@example.com"]
  },
  "services": {
    "projects": {
      "read":  ["github", "atlassian", "datadog"],
      "write": ["github", "atlassian"]
    },
    "reports": {
      "read":  ["aws", "datadog", "slack"],
      "write": ["slack"],
      "channels": ["C0123456789"],
      "trigger": ["group:S0123456789"]
    }
  }
}
```

| Field | Meaning |
|---|---|
| `version` | Set by the server: it goes up by one on every save. A save must carry the version it was edited from, or it is refused as a conflict. |
| `updated_at`, `updated_by` | Set by the server on every save. |
| `use` | Subjects who may use the assistant at all. Someone outside this list gets "You are not enabled to use this assistant; ask an access admin." whatever else the policy grants. An empty list admits nobody. |
| `integrations` | Per integration id, the subjects who may `read` and who may `write`. Write includes read. An integration that is not listed is denied to every person. |
| `confirm` | Tool names whose writes ask the person to confirm first, in addition to the tools that always ask. See [Confirmations](#confirmations). |
| `roles` | Console roles and the subjects who hold them. See [Roles](#roles). |
| `services` | Service principals: the integration ids each may `read` and `write`, plus `channels` (Slack channel ids it may post in) and `trigger` (subjects). See [Service principals](#service-principals-and-run_as). |
| `derived` | Per integration `off`, `shadow` or `enforce`: whether the person must also hold the access in the integration itself. No integration ships such a check yet. Leave it out; `enforce` on an integration without a check denies every call to it. |

### Subjects

| Subject | Matches |
|---|---|
| `*` | Every full member of the workspace. Never an external principal. |
| `group:S0123456789` | Members of that Slack user group. |
| `user:U0123456789` | That Slack user. |
| `email:a@example.com` | The person whose Slack profile carries that address. |
| `domain:example.com` | Full members whose address is in that domain. |

Group and user ids are Slack ids: a group id starts with `S`, a user id with `U` or `W`. The console lists the workspace's groups by name; elsewhere, open the user group in Slack and copy its link to find its id.

### Integration ids

Some databases split their reads into ids of their own, such as `postgres-lookup` and `databricks-data` ([DATABASES.md](DATABASES.md#capabilities)). Otherwise the ids are the ones the tools are filed under: `slack`, `github`, `atlassian`, `datadog`, `aws`, `azure`, `databricks`, `clickhouse`, `grafana`, `salesforce`, `chorus`, `freshworks`, `google`, `document360`, `figma`, `postgres`, `nvd`, `pypi`, and five that are not external products:

- `web` is fetching a public URL. It reaches no system of yours, but a fetch can carry what a session has read in its address, so it is granted like any other integration.
- `arbetern` is the tools that act on arbetern itself: listing and finding workflows and dashboards, reading its guides, and [finding and reading sessions](SESSIONS.md#sessions-that-know-each-other) (read), creating and deleting a dashboard (write). Which sessions a person's session may read follows from what that person may open in the console.
- `browser` is the browser of code sessions ([BROWSER.md](BROWSER.md)). It takes write access, since a browser can change data through the app it opens; a read-only task cannot use it, and the `confirm` list does not apply to it.
- `downloads` is what the commands of code sessions may download through the gateway, such as packages and container images ([DOWNLOADS.md](DOWNLOADS.md)). It takes read access, since a download changes nothing, so a read-only task may use it; the `confirm` list does not apply to it.
- `mcp:<connector id>` is one MCP connector. A tool its server marks read-only is a read; every other tool is a write that the person confirms.

`aws` covers Cost Explorer, the Athena tools and the S3 object tools. The bucket that holds arbetern's own state is out of reach of every tool, whatever the policy says.

For `slack`, a call that names a channel also requires the person to be a member of that channel.

For `github`, a session may read a repository when the person has `github` read, and push when the person has `github` write. A push may create a branch of any name, but it updates only branches its conversation created: the Slack thread or direct-message conversation, the console conversation or the workflow, in any of its sessions. Any other branch is never written to: the work goes on a new branch cut from it, with a pull request into it, and the file tools do that on their own. Deleting a ref and pushing a tag are refused. A clone or a push counts as a use of `github`, as a tool call does, when arbetern decides who may join or see the session. Only a push from a [project](PROJECTS.md)'s session does not, so `github` read is enough to see one that pushed.

## Roles

| Role | Allows |
|---|---|
| `access_admin` | Reading and saving the policy, managing API keys, reading the audit log, writing what every session is told about the organization on the **Context** page, seeing and removing anybody's [subscription](SUBSCRIPTIONS.md), and seeing who connected an MCP client to the [gateway](GATEWAY.md). Holds every other role. Comes only from `ACCESS_ADMINS`; the policy cannot grant it and a save that tries is refused. |
| `project_admin` | Creating, changing, running, pausing and deleting projects, and starting their GitOps sync. A project from git is changed in git. |
| `connector_admin` | Creating and changing MCP connectors. |
| `state_viewer` | The **Stored state** page, reading every session and every dashboard, not only one's own or those whose `viewers` include them, and on the **Context** page what arbetern remembers of every person and of the channels that are not public. |
| `workflow_admin` | Creating, changing, pausing, deleting and running workflows, and starting their GitOps sync. A workflow from git is changed in git. |
| `dashboard_admin` | Changing, deleting, rendering and refreshing dashboards, and starting their GitOps sync. Dashboards are created from git or by a session's `create_dashboard` tool. A dashboard that names its `viewers` is shown only to them, whatever the role. |
| `skill_admin` | Creating, changing and deleting stored skills, and starting their GitOps sync. A skill from git is changed in git. |

A role does not stand in for `use`: the console answers a person `use` does not list with 403 on every call but `/api/me` and `/api/settings`, whatever roles they hold. Only access admins get in without `use`.

## ACCESS_ADMINS

`ACCESS_ADMINS` (chart value `access.admins`) is a comma-separated list of subjects: `group:`, `user:`, `email:` or `domain:`. `*` is refused. These people are the only ones who may edit the policy, and they reach the console even when `use` does not list them, so that somebody can always install or repair a policy.

It is a deployment setting on purpose: a policy that could appoint its own editors could be widened by anyone it let in. When it is empty the server logs a warning and nobody can change the policy.

## Console identity

arbetern has no login. An auth proxy in front of the console signs people in and sets the header `X-Auth-Request-Email` on each request. arbetern believes that header, and `X-Forwarded-For`, only from the auth proxy: a request whose direct peer is inside `TRUSTED_PROXY_CIDRS` (chart value `console.trustedProxyCIDRs`) and that carries the proxy secret, `TRUSTED_PROXY_SECRET` (chart value `console.proxySecret`), in the header `X-Arbetern-Proxy-Secret`. The identity header must appear exactly once, and so must the secret.

Without `TRUSTED_PROXY_CIDRS` no request carries an identity. Every console API call except `/api/me`, `/api/settings` and the desktop app's token exchange answers 401, and the console shows that nobody is signed in. This is why the console is closed by default: a header from an unknown peer is a claim anyone can make, and every allow-list in the policy would hang on it.

Set it to the address range the auth proxy connects from. For a proxy that runs as pods this is the pod network. A CIDR cannot tell the proxy's pods from other pods in the same network: without more, any pod there, a session pod included, could reach the console port, claim to be anyone, an access admin too, and name its own client address in `X-Forwarded-For` to pass `UI_ALLOWED_CIDRS`. Two things close that:

- **The proxy secret.** A request from inside the range that does not carry it is anonymous, and its `X-Forwarded-For` is ignored, so `UI_ALLOWED_CIDRS` judges it by its own address. The value is compared in constant time, a request with two copies counts as having none, and arbetern never logs it. When `TRUSTED_PROXY_SECRET` is empty, the range alone is trusted as before, and startup logs a warning that any peer in it can claim an identity.
- **A NetworkPolicy** that admits only the proxy to the console port, which the server chart installs. It holds only where the cluster's network plugin enforces NetworkPolicy.

The signed-in address is then matched to a Slack member by email, which is what the `users:read.email` scope is for. An address no member has is treated as anonymous.

State-changing console calls are also refused when a browser reports them as cross-site.

A script does not sign in. It sends an [API key](#api-keys), which arbetern checks itself and which needs no header from the proxy.

### The bundled oauth2-proxy

The chart bundles oauth2-proxy. It runs on its alpha configuration, which is the only form that sends both headers to the upstream and removes the copies a client sent:

```yaml
oauth2-proxy:
  alphaConfig:
    configData:
      injectRequestHeaders:
        - name: X-Auth-Request-Email
          values:
            - claimSource:
                claim: email
        - name: X-Arbetern-Proxy-Secret
          values:
            - secretSource:
                fromEnv: ARBETERN_PROXY_SECRET
  extraEnv:
    - name: ARBETERN_PROXY_SECRET
      valueFrom:
        secretKeyRef:
          name: "{{ .Release.Name }}-proxy-secret"
          key: proxy-secret
```

The chart generates the secret on the first install and keeps it across upgrades in the Secret `<release>-proxy-secret`, key `proxy-secret`. Both the proxy (`ARBETERN_PROXY_SECRET`) and arbetern (`TRUSTED_PROXY_SECRET`) read that one key. The value is in no ConfigMap and not in the proxy's configuration, which names only the variable. Session pods cannot read it: they run without a service account token, and the admission rules of helm-sessions refuse a session pod that mounts or reads any Secret but its own. The proxy does not start without the variable.

Set `console.proxySecret` only where the chart is rendered without access to the cluster, as Argo CD does: there a generated value would change with every render. It takes 32 or more printable characters without spaces, for example the output of `openssl rand -hex 32`. Once set, the value stays in the Secret even after the setting is removed. Setting or changing it on a running release replaces the value in the Secret, so restart both Deployments afterwards, as for a rotation.

To rotate the secret, delete the Secret, run `helm upgrade`, then restart both Deployments: `kubectl rollout restart deployment/<release>-oauth2-proxy deployment/<server Deployment>`. Each reads the value only when its pods start, so until both have restarted, requests that pass an old proxy pod to a new arbetern pod, or the reverse, are anonymous; where `UI_ALLOWED_CIDRS` is set, it judges them by the proxy pod's own address and refuses them with 403 on every page.

The render fails when either header entry or the `extraEnv` entry is missing, when `preserveRequestValue` is set on either header, when `oauth2-proxy.config.configFile` sets options that belong in `alphaConfig` (`upstreams`, `set_xauthrequest`, `provider` and the like), and when `console.authProxy.bypass` sends the console around the bundled proxy without a `console.proxySecret` for the load balancer to send.

### An auth proxy of your own

Point `console.authProxy.service` at it, or set `console.authProxy.bypass` for a load balancer that signs people in itself. It must set `X-Auth-Request-Email` and remove a copy the client sent. Set `console.proxySecret` and have the proxy send that value in `X-Arbetern-Proxy-Secret`, removing a client's copy as well. arbetern reads the value only when its pods start, so after setting or changing it on a running release, restart the server Deployment. A proxy that cannot send it leaves only the NetworkPolicy (`networkPolicy.consoleFrom`) between other pods and the console port.

## Service principals and run_as

Unattended work runs as a service principal, never as the person who set it up.

- A workflow or a dashboard runs as its `run_as`. When that is empty it runs as its label.
- A project runs as its `run_as`. When that is empty it runs as `projects`.

The name must be declared under `services` in the policy. A service reaches exactly the integration ids in its `read` and `write` lists (write includes read); the `integrations` section does not apply to it. A run whose service is not declared fails with `no service principal "<name>" in the access policy: add it under services, or set run_as to one that exists`.

A service is never asked to confirm anything, because nobody is present to answer. Its rule is what was reviewed when the policy was saved, so keep each service's lists as short as its work needs.

`channels` limits where a service with `slack` write may post: a Slack write that names no channel, or a channel the list does not hold, is refused. Each entry is a channel id (`C…`, `G…` or `D…`), not a name. Without `channels` the service may post wherever the Slack app is a member. Reading is not limited by it.

`trigger` lists the people who may start runs of the service's workflows and dashboards from the console without the `workflow_admin` or `dashboard_admin` role: **Run now** on a workflow, **Render a report** on a prompt dashboard and **Refresh now** on a dashboard. It lets them start a run and nothing else; changing, pausing and deleting stay with those roles. Projects do not read it: who may change or run a project is the `project_admin` role.

## API keys

An API key lets a script call the console API without a person's sign-in. It is a principal of its own: it does what its permission set lists and nothing else, and what it does is recorded under its name.

Only a signed-in access admin manages keys, in the console under **Access → API keys** or over `/api/access/keys`. A key can never do that itself, whatever it is granted: the policy, the audit log and the keys are closed to every key.

### Creating and sending one

Creating a key answers with its token, once:

```
arbk_9f2c1e0a4b7d3c55.<43 more characters>
```

The part before the dot is the key's id and is not a secret; the rest is 32 random bytes. arbetern stores the SHA-256 of the token in `api-keys/<id>.json` and never the token, so it cannot be shown again, by the console or from the bucket. A lost key is deleted and replaced.

A script sends it as a bearer token:

```sh
curl -H "Authorization: Bearer $ARBETERN_API_KEY" https://ai.example.local/api/me
```

A request that carries a key acts as that key. When the key is unknown, disabled or deleted, the request is refused with 401; it never falls back to the person whose sign-in came with it. A key is read from that header only, never from the URL.

### The permission set

```json
{
  "name": "ci-deploy",
  "description": "Starts the nightly report from the deploy pipeline",
  "enabled": true,
  "permissions": {
    "api": { "workflows": "read", "usage": "read", "sessions": "write" },
    "start": ["reports"],
    "integrations": { "read": ["github"], "write": ["slack"] },
    "channels": ["C0123456789"]
  }
}
```

| Field | Meaning |
|---|---|
| `name` | 1 to 64 letters, digits, spaces and `. _ -`, unique among the keys. Its work is attributed to it as "ci-deploy API key". |
| `description` | Free text, up to 240 characters: what it is for and who holds it. |
| `enabled` | A disabled key is refused until it is enabled again. |
| `permissions.api` | Per area of the console API, `read` or `write`. Write includes read. An area that is not listed is closed. |
| `permissions.start` | Service principals whose workflows the key may run and whose dashboards it may render or refresh, without `write` on either area. The run acts as the service, not as the key. |
| `permissions.integrations` | The integration ids that the sessions the key opens may `read` and `write`. Write includes read. |
| `permissions.channels` | Slack channel ids those sessions may post in. Empty: wherever the Slack app is a member. |

Unlike a person `use` lists, a key reads nothing it was not granted. The areas:

| Area | Paths | `read` | `write` |
|---|---|---|---|
| `console` | `/api/integrations`, `/api/instructions`, `/api/changes` | The integration catalogue, the global instructions and the changelog. | |
| `sessions` | `/api/sessions`, `/api/models` | The sessions it opened, and the models a new one can run on. | Opening sessions, sending them requests and stopping them. |
| `workflows` | `/api/workflows` | Workflows, their run history and their GitOps status. | What `workflow_admin` allows. |
| `dashboards` | `/api/dashboards` | Dashboards with their data, and their GitOps status. | What `dashboard_admin` allows. |
| `projects` | `/api/projects` | Projects with their tasks and notes, the list of their sessions, and their GitOps status. | What `project_admin` allows. |
| `skills` | `/api/skills` | The built-in and the stored skills, and their GitOps status. | What `skill_admin` allows. |
| `connectors` | `/api/mcp` | Connectors, with their secrets masked. | What `connector_admin` allows. |
| `activity` | `/api/pulls`, `/api/tickets` | Open pull requests and Jira tickets, and the figures of every pull request arbetern opened. | |
| `usage` | `/api/billing`, `/api/metrics` | Estimated spend and response times. | |
| `state` | `/api/backend` | What `state_viewer` allows: the state view and, together with `sessions`, every session rather than only its own. | |

Every enabled key may call `/api/me`, which answers with what the key resolves to, `/api/settings` and `/api/openapi.json`. Everything under `/api/access` is closed to keys, and so are the paths under `/api/me/`, which hold what belongs to a person (their memory, their notices, the questions that wait for their answer, their console theme), the paths under `/api/context`, which hold what is remembered of everyone, the paths under `/api/subscriptions`, which hold a person's own [plans](SUBSCRIPTIONS.md), the paths under `/api/gateway`, where people connect their own [MCP clients](GATEWAY.md), and any path that belongs to no area. The API reference in the console says what a key needs for each endpoint.

### Sessions a key opens

With `write` on `sessions` a key can ask the assistant (`POST /api/sessions`) and read the answer from the session's events. Such a session is unattended work, like a service principal's:

- It reaches exactly the integrations in the key's `integrations`; the policy's `integrations` section does not apply to it. Every tool call is checked against the key's permissions at the time of the call.
- Nobody is asked to confirm its writes, because nobody is present to answer. Keep the `write` list as short as the work needs.
- It may read [sensitive integrations](SENSITIVE.md) the key was granted. Once it reads one, its events are stored without their text, so ask it to deliver the answer through a tool, such as a pull request comment.
- It has no per-person memory, and of the stored skills it is offered only those with an empty audience.
- A script that knows which skills its request needs can name up to four by id: `{"text": "…", "skills": ["<skill id>"]}`. The session gets exactly those, whether or not the [planner](PLANNER.md) is up, since no plan is asked for. A skill that does not exist, or that the key may not use, is refused with a 400.
- A key may have as many sessions open at once as one person may (`SESSIONS_MAX_PER_PERSON`).

### Disabling, deleting and replacing

**Disable** refuses the key until it is enabled again; **Delete** removes it for good. Either takes effect at once on the replica that handled it and within 30 seconds on the others, which re-read the keys as often as they re-read the policy. A change to a key's permissions travels the same way. A session the key opened loses its tools with the key: its next call is refused.

A new key, or one that was enabled again, works on every replica right away: a replica that does not know a key, or knows it as disabled, reads the keys again before it refuses one, at most once every five seconds.

A token cannot be changed. To replace a key, create a new one, move the script over and delete the old one.

The console shows who created each key and when, and when it was last used. The last use is written at most every ten minutes per key, so it tells a key in use from a forgotten one; the audit log is the record of what a key did.

### Keys and the auth proxy

A key authenticates to arbetern, not to the auth proxy in front of it, and a script has no sign-in session. The proxy therefore has to pass API requests on without one. The bundled oauth2-proxy does: the chart's `oauth2-proxy.config.configFile` lists the API among the paths that skip sign-in.

```toml
skip_auth_routes = [
  "^/healthz$",
  "^/favicon\\.svg$",
  "^/api/"
]
```

A request to `/api/` without a sign-in reaches arbetern, which answers it 401 unless it carries a valid key. For people the route changes nothing: the proxy still sets `X-Auth-Request-Email` from their session, still removes any copy a client sent, and still adds the proxy secret, and the pages under `/ui/` go through sign-in. On a path that skips sign-in, oauth2-proxy does not hold an existing session against `email_domains` on every request; arbetern's own check, that the address belongs to a workspace member the policy lets in, runs on every request.

`configFile` is one string, so a copy of it in your own values replaces the chart's block: keep `"^/api/"` in it. Leaving the route out keeps the whole API behind the proxy's sign-in, and API keys then cannot be used.

`UI_ALLOWED_CIDRS` applies to a request with a key like to any other, so it can confine keys to the networks your scripts call from.

An auth proxy of your own has to do the same: pass a request to `/api/` that has no session on to arbetern, without an identity header.

## Desktop devices

The [desktop app](DESKTOP.md) calls the console API as the person who linked it. It has no permissions of its own: every request is that person, with their roles and whatever the policy grants them at that moment.

**Linking.** The app opens the console page `/ui/desktop/link` in the person's default browser, behind the same sign-in as the rest of the console. The page names the device and asks to allow it. On **Allow** arbetern issues a one-time code and sends the browser to the app, which listens on `127.0.0.1`; the app exchanges the code at `POST /api/desktop/token`, proving with PKCE that it is the app that started the sign-in. The app never sees a password or the proxy's cookie. A code lives 60 seconds, works once, and is bound to the app's challenge and its port.

**Tokens.** A device holds an access token (`arbd_…`, one hour) that it sends as `Authorization: Bearer`, and a refresh token (`arbr_…`) that is replaced at every use. Only their SHA-256 is stored, in `desktop/devices/<id>.json`. A device stays signed in for `DESKTOP_REFRESH_IDLE` (30 days) without use and for `DESKTOP_REFRESH_MAX` (90 days) at most; then the person signs in again. A refresh token that is presented again more than a minute after it was replaced removes the device, since only a copy of it can do that.

**What a device cannot do.** It cannot link another device: that takes a browser sign-in. A request that carries a device token is that device's person or nobody, whatever identity header came with it.

**Attempts.** `POST /api/desktop/token` and `POST /api/desktop/revoke` answer without a sign-in, so each replica allows one client address 30 of them a minute. The address is the one `TRUSTED_PROXY_CIDRS` lets arbetern believe, else the connection's own, and an IPv6 client counts as its /64. Past 4,096 addresses in a minute the rest are not counted, and the server log says so once: codes and refresh tokens cannot be guessed, so the limit only spares the server work and must not let one flood shut every app out.

**Removing one.** A person removes their own devices on the **Profile** page under **Your devices**, or the app's Sign out does it. Access admins see and remove everyone's under **Access → Devices**. A removed device stops at once on the replica that removed it and within 30 seconds on the others. `DESKTOP_ENABLED=false` refuses new sign-ins and every token already issued. At most 10 devices are linked per person.

**The auth proxy.** Like API keys, device tokens reach arbetern through the proxy's `^/api/` skip route ([Keys and the auth proxy](#keys-and-the-auth-proxy)). The console's own files are served to a device under `/api/desktop/ui/`, because the proxy guards `/ui/` and does not know device tokens.

Linking, signing out and removing a device are in the audit log as `device`.

## A session never reaches further than its opener

When a session opens, arbetern records what its opener may reach at that moment. That grant is the session's ceiling.

In practice:

- A tool the ceiling does not cover is not shown to the session at all.
- Every tool call is checked again, at the time of the call, against the live policy for the person the current request runs for. Access removed while a session is open is gone on the next call.
- When someone other than the opener writes in the thread, each call must be allowed for that person **and** for the opener. If the opener may not, the call is refused with "the person who opened it is not allowed to, and a session never reaches further than its opener."
- A person whose own access does not cover what the session has already used does not join it. Their message opens a session of their own in the same thread.
- A session that [reads another one](SESSIONS.md#sessions-that-know-each-other) takes, from everybody else who sees or joins it, the same access as that one does, and it reads none that is open to fewer people than itself. So nobody sees through it what they could not see there.
- A console session that its opener [shared](SESSIONS.md#shared-sessions) follows the same rule for collaborators, except that nobody gets a session of their own: a collaborator whose access does not cover what the session has used can only watch it, and is told what is missing.
- Access the opener gains later does not widen a session that is already open. A new session picks it up.
- Tool calls and pushes are refused outside a request in progress, so a pod cannot act on its own between requests.

## Confirmations

Some writes wait for the person the request runs for.

Tools that always ask a person: `rerun_workflow`, `close_pull_request`, `delete_branch`, `aws_s3_put_object`, `delete_dashboard`, and every tool of an MCP connector that its server does not mark read-only. A call that also writes to a second integration asks too, such as `upload_aggregate_csv` when it archives the file to S3 (`aws` write). The policy's `confirm` list adds more tool names; it applies to writes only.

How it works:

- The call is shown whole: the tool name and every argument, one per line, exactly as it will run. The model cannot word the request. A call too large to show whole is not asked about and does not run.
- In Slack the question is a message in the thread with **Approve** and **Deny** buttons. In the console it is shown on the Overview, which lists every question that waits for the person across their sessions, and on the session's page, with the same two buttons.
- Only the person the request runs for can answer. Anyone else who clicks is told so.
- The answer is bound to that one call with those exact arguments. The question carries the time it can be answered until, 10 minutes after it was asked, and the console shows that time. Without an answer by then it expires and the call does not run. An answer given later changes nothing, and the person is told so.
- After an approval the access check runs again before the call is made.

## Audit log

Every tool call a session makes is recorded, and so is every clone and push it makes with git, every call, clone and push that was refused, every confirmation, every policy save, every change to an API key, every change a key makes through the API, every change to what sessions are told about the organization, every subscription that is connected or disconnected, and everything people read with their own MCP clients.

| Kind | Recorded when |
|---|---|
| `tool` | A tool call ran, or git reached a repository through the gateway. Carries the session, the principal, the tool, the integration, read or write, the arguments and how long it took. A clone or a fetch is the tool `git_fetch`: its many requests to one repository are one entry, written once the repository has been quiet for 10 seconds, with the repository, the number of requests and the bytes received. A [file a session hands over](SESSIONS.md#attachments) is the tool `attach`, with the name it is kept under and its size, and the patch of [what it had not pushed](SESSIONS.md#changes-that-were-not-pushed) when it ended is `keep_unpushed`. A push is the tool `git_push`, one entry each, with the repository and the branches it named, a new one marked as such. The entry says that the gateway passed the push on. What the git host then did with it is in the detail: a branch it turned down, as a protected branch is, is marked `refused by the git host` with the host's reason, and an answer that was an error or could not be read is said so. Credentials in the arguments are redacted, the text is cut at 2,000 characters, and arguments that carry content rather than control data (sheet rows and ranges, Drive file names, knowledge-base search terms) are recorded as their shape only. SQL is recorded as its fingerprint, and a [sensitive](SENSITIVE.md) call, or any call after one in the same session, keeps none of its arguments. |
| `deny` | A tool call, a download, a [file a session handed over](SESSIONS.md#attachments), a browser sign-in, a host the browser asked for, a clone or a push was refused, with the reason. A refused push names the branches it asked for, and the reason is the one git printed to the session: a read-only task, a repository the person may not write, a branch another conversation created, a tag or a deleted ref. Repeated refused clones of one repository are one entry with their count. A model request the gateway did not forward is written to the server log, not to the audit log. |
| `confirm` | A confirmation was answered or expired. |
| `policy` | The policy was saved. |
| `key` | An API key was created, changed, enabled, disabled or deleted. Carries the admin, the key's name and id, and the permission set before and after a change. Never the token. |
| `api` | An API key changed something through the console API: the method and path of each accepted call that is not a read. |
| `device` | A desktop device was linked, signed out or removed, or was removed because an old refresh token was presented. Carries the person and the device's id and name. Never a token. |
| `share` | The opener of a console session changed who it is shared with. Carries the session and the new list. |
| `join` | A person other than the opener opened a session's live stream for the first time, with the role they hold. |
| `context` | An access admin wrote or removed what sessions are told about the organization. Carries the admin and the length of the text, never the text. |
| `subscription` | A person connected or disconnected a [subscription](SUBSCRIPTIONS.md), or an administrator removed one. Carries who did it, whose it was and the provider, never the token. |
| `gateway` | A person's own [MCP client](GATEWAY.md) called a tool, or was refused one. Carries the person, the client and its version, the tool, the integration, the arguments and how long it took, or the reason of the refusal. Also recorded when a person copies their OAuth header; never the header. |

An entry whose principal is an API key carries the key's name in `key`, next to its id in `principal`, as the key was called at that moment. The console shows it as "ci-deploy API key". A call a key was refused at the API is written to the server log, not to the audit log.

Entries are buffered in memory and written to the state bucket every 10 seconds as JSON-lines objects under `audit/<YYYY-MM-DD>/`. Access admins read them in the console under **Access → Audit**, one UTC day at a time, or from `GET /api/access/audit?day=YYYY-MM-DD`, which returns up to 500 entries.

The log is flushed on shutdown. If the bucket cannot be written for long enough that 4,096 entries pile up, the oldest are dropped and the next entry written carries the count in `dropped`.

## Installing the first policy

A state bucket without `policy/guardrail.json` denies everything, and the server logs `no policy is stored: everything is denied until one is saved`.

Set `ACCESS_ADMINS`, sign in to the console as one of those people, open **Access → Policy**, add your audiences and services, tick what each may do and save. Start small: your own domain allowed to use the assistant, the integrations you have configured, and the service principals your workflows and projects need. A prepared document can be installed with `PUT /api/access/policy` instead.

## Changing the policy

A save replaces the whole document. The replica that took the save uses it at once; the other replicas re-read the policy every 30 seconds. When two admins edit at the same time the second save is refused with a conflict. The console then reloads the stored policy with your changes on top, lists any it left out because the other admin changed the same permission, and you save again.

A stored document that fails validation is ignored: the server keeps the last valid version it loaded and logs `the stored policy was rejected, keeping the version in use`.

The policy can also be read and written over the API by an access admin: `GET /api/access/policy` and `PUT /api/access/policy`.

## Checking what someone has

`GET /api/me` returns what the signed-in person resolves to: their id, groups, roles, whether they may use the assistant, the integrations they may read and write, and under `start` the service principals whose runs they may start. The console's Profile page shows the same. Called with an API key, it returns the key's name and id, its levels per API area under `api`, the roles those stand for, and what its sessions may reach.

A person who may not use the assistant is told so in Slack in a message only they can see. A refused tool call is answered to the model with its reason, which it passes on in its answer; the same reason is in the audit log as a `deny` entry.
