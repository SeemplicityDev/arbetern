# Gateway

A person can connect their own AI client, such as Claude Code, Cursor or anything else that speaks the [Model Context Protocol](https://modelcontextprotocol.io) (MCP), and have it read through arbetern: the integrations, the skills, what arbetern remembers and what its sessions did. The client reads with the access of the person who connected it, and changes nothing.

Two other things have a similar name. The [session gateway](SESSIONS.md) is what session pods call, and [MCP connectors](MCP.md) are the opposite direction: other people's MCP servers whose tools arbetern calls.

![The Gateway page: your clients and what they read, then how to connect one and what it can read](../assets/design-gateway.png)

## Connect a client

Open **Gateway** in the console, in a browser.

**Claude Code.** Press **Copy the command**, paste it into a terminal and run it. It adds arbetern to all your projects, and replaces what an earlier command added. `claude mcp list` then says that `arbetern` is connected.

**Another client.** Pick **Another client**, press **Copy the configuration** and put it into the MCP settings of the client. A client that asks for each part by itself needs the address, `https://<console address>/api/gateway/mcp`, the transport HTTP (also called Streamable HTTP), and one header, which **Copy only the header** copies.

Gemini CLI takes the configuration as it is, in `~/.gemini/settings.json`. These want the same parts in a form of their own:

| Client | Where | What |
|---|---|---|
| Codex | `~/.codex/config.toml` | `[mcp_servers.arbetern]` with `url = "<address>"` and `http_headers = { "Cookie" = "<value>" }` |
| opencode | `~/.config/opencode/opencode.json` | Under `mcp`: `"arbetern": {"type": "remote", "url": "<address>", "headers": {"Cookie": "<value>"}}` |
| VS Code | Its user `mcp.json` | The configuration, with `servers` in place of `mcpServers` |

**Again when your sign-in has expired.** With the bundled auth proxy that is a week after you signed in. The client then cannot connect. Claude Code says why, others may only show arbetern as not connected. Sign in to the console, and copy the command or the configuration again.

**Tools on request.** A client usually puts every tool it is offered in front of the model, and with many integrations that is a lot to read for a small one. With **Tools on request** the client gets two tools that find and call the others instead. Claude Code does not need it: it looks tools up by itself.

## What a client can read

| What | How |
|---|---|
| The integrations | The tools that only read, of every integration and [connector](MCP.md) the [access policy](ACCESS.md) lets the person read. They are the tools a session has, with the same checks: a Slack channel, for example, is read only by its members |
| The skills | Every [skill](GITOPS.md) the person's own sessions would be offered. The tool `read_skill` lists and reads them in any client. A client that knows the [Skills extension](https://modelcontextprotocol.io/extensions/skills/overview) of the protocol also shows them as skills of its own, as `/arbetern:<skill>` in Claude Code where [MCP skills](https://code.claude.com/docs/en/mcp#use-skills-from-mcp-servers) are on: on a Team or Enterprise plan an administrator decides that |
| What arbetern remembers | `read_context`: the organization, its repositories and channels, and the person themselves, exactly as far as the **Context** page shows them |
| Sessions, workflows, dashboards and guides | `find_sessions` and `read_session` for what arbetern did, as far as the person may open the session in the console, the lists of workflows and dashboards, and arbetern's own guides |

A client is also told in a few lines what arbetern is and where to look first.

**What it never gets:**

- A tool that changes something. To have something done, ask arbetern in Slack or in the console, where a write is confirmed and recorded as usual.
- An integration or connector marked [sensitive](SENSITIVE.md), whatever the policy lets the person read. What a client reads goes to the model provider that person uses, on whatever terms they have with it, and not to the one the deployment has an agreement with. The page names what was left out.
- A session that read such an integration, or that was shown the answer of one that did, like a later one of the same Slack thread. `read_session` says so, and that the session can be opened in the console.

An answer that arbetern posted in Slack is text of Slack from then on: a client finds it there like any other message, whatever it was made from, in the channels its person is in.

The same holds for everything else a client reads: it leaves arbetern for the person's own model provider. Turn the gateway on only if that is fine for the data your integrations hold, and mark what must not go there as sensitive.

## The OAuth header

A client signs in with the header of a browser that is signed in to the console: the cookie of the auth proxy, sent as `Cookie: _oauth2_proxy=…`. It is the only way in for now. An [API key](ACCESS.md#api-keys) and the [desktop app](DESKTOP.md)'s own token are refused.

**It is the person's whole sign-in, not a key for the gateway.** Whoever holds it can do in the console and its API what that person can, writes included. Treat it like a password: keep it out of shared files, repositories and chats. Claude Code stores it in its own settings in your home folder, and your shell keeps the command in its history.

**It lasts as long as the sign-in it was copied from.** With the bundled oauth2-proxy that is 7 days, or what `cookie_expire` in `oauth2-proxy.config.configFile` says. Signing out of the console does not end it sooner, because the proxy keeps no list of sign-ins. What does:

- Taking the person out of `use` in the access policy, which refuses every request of theirs within 30 seconds. An access admin is let in regardless, so take them out of `ACCESS_ADMINS` as well.
- A new cookie secret for the proxy (`oauth2-proxy.config.cookieSecret`), which signs everybody out.

**Where it is handed out.** A browser hides this cookie from the scripts of a page, so the console asks the server for it: `POST /api/gateway/header` answers a signed-in browser with the cookie it just sent, and with nothing else from the request. The **Gateway** page and **Copy the OAuth header** in the [API reference](SETUP.md#the-console-api) use it, only when the button is pressed. Another site cannot ask for it, the answer is never cached, and arbetern stores and logs the header nowhere. The [audit log](ACCESS.md#audit-log) records that it was copied, and by whom.

With an auth proxy of your own there is no such cookie to hand out. Clients can still connect with whatever header that proxy takes, as long as it sets `X-Auth-Request-Email` ([ACCESS.md](ACCESS.md#console-identity)).

## Who is connected

**Gateway** shows a person their own clients at the top of the page: the name and version each one gave, when it was first and last used, how many calls it made and what it read in the last 30 days. A client shows up there with its first request. The page looks again every half a minute, and for up to a minute the counts can differ from one look to the next, until every server has heard of the calls.

Access admins see everyone's under **Access**, on the tab **Gateways**, and every single call in the audit log.

![Everyone who connected a client, with what it read](../assets/design-access-gateways.png)

The protocol has no lasting connection, so **In use** means that the client asked for something in the last five minutes. What a client calls itself is its own word and is only shown, never used to decide anything.

## What is kept

| What | Where |
|---|---|
| The clients of a person, and their calls by day, client and integration | `gateway/<person>.json` in the [state bucket](STATE.md). Calls are kept for 30 days, and the record goes once no client was used for that long |
| Each call, and each skill a client loads: who, the client, the tool, its arguments and how long it took, or why it was refused | The audit log, as `gateway`. The arguments are kept the way a session's are, with secrets removed |
| What a call returned | Nowhere in arbetern |

## Limits

| Limit | Value |
|---|---|
| Calls of one person on one replica | 8 at the same time, and 10 a second after the first 30; further ones wait |
| How long a call may take | The tool's own limit, 5 minutes at most |
| Size of a request | 1 MB |

## How it works

The address is one more path of the console, `/api/gateway/mcp`, so the auth proxy, `UI_ALLOWED_CIDRS` and the access policy apply to it as to everything else. It serves the current revision of the protocol, 2026-07-28, in which every request stands for itself and names its client, and the revisions before it, which begin with a handshake. It uses the protocol's [official Go SDK](https://github.com/modelcontextprotocol/go-sdk), and keeps nothing between requests, so any replica can answer any of them. What the person may read is worked out again for each request: a change to the access policy reaches a client that is already connected.

A request that is turned away is answered 400 with the reason, where the rest of the API answers 401 or 403. Clients take those two for a call to sign in at an OAuth server of the MCP server's own, and never show the reason.

While a call runs, a line is sent every 30 seconds so that a load balancer does not take the connection for idle.

## Turn it on

The gateway is off by default. One value of the server's chart turns it on:

```yaml
gateway:
  enabled: true
```

People reach it from their own computers at the console's address, so they need the same network access as for the console: your VPN, or a place in `UI_ALLOWED_CIDRS`. The bundled oauth2-proxy needs no change. A `configFile` of your own has to keep `"^/api/"` among the paths that skip sign-in ([ACCESS.md](ACCESS.md#keys-and-the-auth-proxy)); the proxy still signs in every request that carries the header.

To turn it off again, remove the value. Clients are refused at once, the page and the tab go, and nothing hands out the header any more. The records stay in the bucket until they are deleted.
