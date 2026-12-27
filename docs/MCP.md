# MCP connectors

arbetern can call tools hosted on [Model Context Protocol](https://modelcontextprotocol.io)
servers. A registered server is a **connector**: it is tested once to discover
its tools, and from then on sessions are offered those tools next to the
built-in integrations, each only to a person the access policy allows.

Session pods never talk to a connector's server. The call is made by arbetern,
through the session gateway, like every other tool call. The gateway refuses a
model request that names a remote MCP server of its own.

## Registering a connector

Open **Connections → Connectors** in the console and press **Add connector** (or send `POST /api/mcp`), and provide:

| Field | Meaning |
|---|---|
| `name` | Display name; also the prefix of the tool names |
| `description` | Optional free text |
| `url` | The server's Streamable HTTP endpoint (absolute `http(s)` URL) |
| `headers` | Sent on every request, e.g. `Authorization: Bearer …` |
| `oauth` | Optional OAuth 2.0 client credentials instead of an `Authorization` header: `token_url`, `client_id`, `client_secret`, `scope` |
| `enabled` | Disabled connectors keep their configuration but offer no tools |
| `sensitive` | Keeps the connector's results out of the state bucket and offers its tools only in Slack threads, workflows and sessions an API key opens; see [SENSITIVE.md](SENSITIVE.md) |

Header values may reference environment variables as `${NAME}`. The value is
resolved when a request is made, so the token can live in the Helm Secret
instead of the stored document: each `secretValues` key `mcp-<name>` (lowercase
letters, digits and hyphens) is exported as `MCP_<NAME>`, so `mcp-docs-token`
is read by the header value `Bearer ${MCP_DOCS_TOKEN}`. Literal values are
stored in the state bucket and returned masked (`••••••••`) by the API; sending
the mask back on update keeps the stored value. A URL that moves to another
server drops the stored values (the response lists them in `cleared_headers`),
so enter them again.

Only two kinds of variable can be referenced: anything named `MCP_*`, and the
extra names listed in `MCP_ALLOWED_ENV` (comma-separated). Saving a connector
whose header names anything else is rejected with an error. The restriction
matters because a connector is an arbitrary URL plus arbitrary headers: without
it, `Authorization: ${SLACK_BOT_TOKEN}` on a connector pointing anywhere would
hand that credential to whoever runs the endpoint. Give each connector its own
`MCP_`-prefixed secret and do not reuse a platform credential.

The connector URL must resolve to a publicly routable address. Requests to
loopback, private and link-local ranges are refused at connect time — after DNS
resolution, so a public hostname pointing at an internal address is refused too,
and the cloud metadata endpoint is unreachable.

Connectors are stored at `mcp/<id>.json` in the state bucket (see
[STATE.md](STATE.md)).

### OAuth client credentials

A server that takes OAuth 2.0 tokens from a client-credentials grant, such as a
Databricks service principal, needs no long-lived token: set `oauth` instead of
an `Authorization` header. arbetern posts `grant_type=client_credentials` (and
`scope`, when set) to `token_url` with the client ID and secret as HTTP Basic
credentials, sends the access token as `Authorization: Bearer …` on every
request, and fetches a new one a minute before it expires. The token URL must be
an absolute `https` URL on a publicly routable address. `client_id`,
`client_secret` and `scope` may reference variables like a header value, and the
API returns the secret masked. A stored secret is not kept when the connector
URL or the token URL moves to another server: the save is refused until it is
entered again.

For a Databricks service principal, the token URL is
`https://<workspace-host>/oidc/v1/token` and the scope `all-apis`.

## Testing and discovery

**Test** (`POST /api/mcp/<id>/test`) runs `initialize`, `notifications/initialized`
and a paginated `tools/list`, then stores the server info, the tools and the
outcome (`last_check`, `last_error`). Only connectors whose last test succeeded
offer tools. Changing the URL, headers or OAuth settings clears the discovered
tools until the connector is tested again.

## Access

Each connector is its own integration in the access policy, with the id
`mcp:<connector id>`:

```json
"integrations": {
  "mcp:acme-wiki": { "read": ["*"], "write": ["group:S0123456789"] }
}
```

- A tool the server marks read-only (`readOnlyHint`) is a **read**.
- Every other tool is a **write**, and the person is asked to confirm each call
  before it runs.
- A service principal needs the id in its own `read` or `write` list. A service
  is never asked to confirm.

A connector the policy does not list is offered to nobody. See
[ACCESS.md](ACCESS.md).

A [project](PROJECTS.md) names the connectors its sessions may use; its service
principal still needs each one in the policy.

## How sessions see the tools

Each discovered tool is offered under the name `mcp_<connector-slug>_<tool>`
(non-alphanumeric characters replaced, 64 characters at most, made unique when
two tools would share a name). The server's `inputSchema` is passed through
unchanged. A call opens a fresh MCP session (`initialize` + `tools/call`),
flattens the text content blocks and returns up to 32 KiB of output to the
model. A tool-side `isError` result is returned as text prefixed with
`Error from <connector>` so the model can react.

## Current scope

- Transport: Streamable HTTP with JSON or SSE responses. stdio and legacy
  HTTP+SSE servers are not supported.
- Authentication: static headers, or OAuth 2.0 client credentials. Flows that
  need a person to sign in in a browser are not supported.
- Only `tools` are used. Resources, prompts and sampling are ignored.
- One MCP session per call; no long-lived sessions or server-initiated requests.
- The server is reached from where arbetern runs, so it must be routable from
  the server pods (not from session pods) and is trusted as much as any other
  integration.

## Who can change connectors

Everyone who can sign in to the console can see connectors and their tools.
Adding, editing, testing and deleting them takes the `connector_admin` role,
which the access policy grants under `roles` (access admins hold it too):

```json
"roles": {
  "connector_admin": ["group:S0123456789"]
}
```

Everyone else gets a read-only page, and the API answers 403 to every verb but
GET.
