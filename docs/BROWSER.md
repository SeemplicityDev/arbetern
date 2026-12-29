# Browser

Code sessions can drive a headless Chromium browser to check a web app the way a person would: open pages, click, type, read what a page shows and take screenshots. The browser runs inside the session's pod. Its only way out is the session gateway, which lets it reach the hosts the deployment lists, and only while a request runs. When an account is set up, the gateway signs the browser in to the app: the pod gets short-lived tokens, never the password.

## How it works

- The session image carries Chromium's headless shell and Playwright (the `playwright` tool in [runner/tools.yaml](../runner/tools.yaml)). The supervisor starts the Playwright MCP server next to opencode, so a session drives the browser with the `playwright_browser_*` tools.
- The browser's proxy is the session gateway, with the session token as the proxy password. Each connection is a `CONNECT` to the gateway, which checks, in this order:
  - the session is a code session that is still serving;
  - a request is in progress, and it is not a read-only task;
  - the session's ceiling and the access policy give `browser` write access to the person the request runs for, and to the person who opened the session;
  - the host and port are listed.

  It then opens a TLS tunnel to the host. It cannot see the traffic inside.
- A tunnel ends within 15 seconds of its request ending, after 10 minutes in which neither side sends anything, or when the session closes. One session may have 24 tunnels open at once.
- Each tunnel is in the [audit log](ACCESS.md#audit-log) as a `tool` entry for `browser`: the host and port, the bytes sent and received, and how long it was open. Each refusal is a `deny` entry with the reason.
- The first tunnel of a session records a write to `browser` before it opens, as a write tool does, so a run that used the browser and was interrupted is not resumed as if it had changed nothing.
- With `browser` in `SENSITIVE_INTEGRATIONS`, a session that opens a tunnel stores no transcript text ([SENSITIVE.md](SENSITIVE.md)).

## Who gets it

All of these:

- The deployment lists hosts (`BROWSER_HOSTS`). Without hosts there is no browser.
- The session is a code session: a coding request, a project, or a workflow with `size: code` ([WORKFLOWS.md](WORKFLOWS.md)). A light session has no shell and too little memory for Chromium.
- The access policy gives `browser` write access: `integrations.browser.write` for people, `browser` in a service's `write` list ([ACCESS.md](ACCESS.md)). It is write access because a browser can change data through the app it opens. For the same reason a read-only task cannot use it. The policy's `confirm` list does not apply: a tunnel cannot wait for a person.

## Hosts

`BROWSER_HOSTS` lists where the browser may connect:

| Entry | Allows |
|---|---|
| `app.example.com` | `app.example.com` on port 443 |
| `*.example.com` | every subdomain of `example.com` on port 443, not `example.com` itself |
| `admin.example.com:8443` | that host on port 8443 |
| `api.example.com=api.example.com:8443` | `api.example.com` on port 443, which the gateway dials at the address after `=` |

The form with `=` is for a host the server pods reach another way than its public address, such as a PrivateLink endpoint that listens on another port. TLS still runs end to end between the browser and the host, so the host's certificate must match the name the browser asked for.

The gateway resolves names the way the server pods do, so a private hosted zone in their VPC applies. Whatever a name resolves to, it never connects to a loopback, link-local (which includes the cloud metadata address), multicast or unspecified address.

List what the app cannot work without: its own origin, its API, and services such as feature flags or translations that change what the pages show. A request to any other host fails at once, and pages usually go on without analytics, chat widgets or error reporting.

## Signing in

arbetern signs in to apps that use an Amazon Cognito user pool through the Amplify JavaScript library and keep their tokens in local storage, which is the library's default.

- The gateway signs in as one test account with SRP (`USER_SRP_AUTH`), the flow the library itself uses. The account must have no MFA, and the app client no client secret.
- The pod gets a Playwright storage state for the app's origin with what the library reads: the ID token, the access token and the user record it caches. It never gets the password or the refresh token.
- The tokens last as long as the pool's app client says, an hour by default. After that the app shows its sign-in page.
- The supervisor fetches a sign-in at the start of each request, and again before the current one has 15 minutes left. The browser loads a new sign-in when it is opened again, and the session's instructions tell the model to close and reopen the browser when the app shows its sign-in page.
- The gateway keeps one sign-in for all sessions and signs in again when it has less than 20 minutes left.
- The sign-in is refused when a tunnel would be: outside a request, in a read-only task, or for a person without `browser`.

Use an account made for this, in a test tenant, with only the access the checks need. Anyone the policy gives `browser` acts as that account.

## Settings

| Variable | What it does | Chart value |
|---|---|---|
| `BROWSER_HOSTS` | Comma-separated hosts the browser may reach, as above. Empty turns the browser off. | `sessions.browser.hosts` |
| `BROWSER_LOGIN_ORIGIN` | The app's origin, such as `https://app.example.com`, whose local storage receives the sign-in. | `sessions.browser.login.origin` |
| `BROWSER_LOGIN_COGNITO_POOL` | The user pool id, such as `eu-central-1_AbCdEf123`. | `sessions.browser.login.cognitoPool` |
| `BROWSER_LOGIN_COGNITO_CLIENT` | The app client id the app signs in with. | `sessions.browser.login.cognitoClient` |
| `BROWSER_LOGIN_USERNAME` | The test account. | `sessions.browser.login.username` |
| `BROWSER_LOGIN_PASSWORD` | Its password. | `secretValues.browser-login-password` |

The five sign-in settings go together: set all of them or none. arbetern refuses to start, and the chart to render, with only some of them, or with them and no hosts.

```yaml
sessions:
  browser:
    hosts:
      - app.example.com
      - api.example.com=api.example.com:8443
    login:
      origin: https://app.example.com
      cognitoPool: eu-central-1_AbCdEf123
      cognitoClient: REPLACE
      username: qa@example.com
secretValues:
  browser-login-password: "REPLACE"
```

## The session image

The `playwright` tool in [runner/tools.yaml](../runner/tools.yaml) fetches Playwright from the npm registry, checks it against the integrity strings in the file, and runs `playwright install --with-deps --only-shell chromium`. That installs the headless shell and the system libraries this Playwright version expects. It adds about 700 MiB to the image, about 280 MiB more to pull, and the one image serves light and code sessions alike. An image without the tool still runs: a session that would get the browser is told it was left out.

To move to another Playwright version, change `version` and both integrity strings together, and the `version` of the `python-checks` tool with them, so scripts drive the same browser. Each string is `dist.integrity` of `https://registry.npmjs.org/<package>/<version>`. The `python-checks` tool adds about 200 MiB.

## What the model sees

- The `playwright_` tools, and a Browser section added to its instructions. The section lists the hosts and says whether the browser starts signed in.
- Page snapshots and screenshots are files in the workspace, under `browser/`, which the tool results link to.

## Scripts

A workflow's [run task](WORKFLOWS.md#run-tasks) drives the same browser from a script, without the model: a check passes or fails on what the page does, the same way on every run. The session image has pytest, pytest-playwright and Playwright for Python in `/opt/checks`, at the `playwright` tool's version, so they use its browser.

The rules are the model's: the listed hosts, `browser` write access in the policy, and no browser in a read-only task. The script gets:

| Variable | Use |
|---|---|
| `ARBETERN_BROWSER_PROXY` | The proxy every browser launch needs; without it the browser reaches nothing. Its password is `ARBETERN_SESSION_TOKEN`, and any user name will do. |
| `ARBETERN_BROWSER_STATE` | The Playwright storage state file with the session's sign-in, when the deployment sets one up. It is renewed in place while the task runs, so a new browser context loads the current sign-in. |

A `conftest.py` that gives every pytest-playwright test both:

```python
import os

import pytest


@pytest.fixture(scope="session")
def browser_type_launch_args(browser_type_launch_args):
    proxy = {"server": os.environ["ARBETERN_BROWSER_PROXY"], "username": "session", "password": os.environ["ARBETERN_SESSION_TOKEN"]}
    return {**browser_type_launch_args, "proxy": proxy}


@pytest.fixture(scope="session")
def browser_context_args(browser_context_args):
    return {**browser_context_args, "storage_state": os.environ["ARBETERN_BROWSER_STATE"]}
```

```sh
/opt/checks/bin/pytest -q --junitxml=results.xml --screenshot=only-on-failure --output=browser tests/
```

Packages a deployment's checks import besides these go in requirements files, `runner-inputs/python-checks/*.txt`, which the build installs into `/opt/checks`. They cannot move a pinned package ([SESSIONS.md](SESSIONS.md#tools)).

## Troubleshooting

| What you see | Where to look |
|---|---|
| Session note "the browser was left out: this session's image has no playwright-mcp" | The image was built without the `playwright` tool. |
| `ERR_TUNNEL_CONNECTION_FAILED` in a tool result | The gateway refused the tunnel. The `deny` entry in the audit log says why: a host that is not listed, no request in progress, a read-only task, or a person without `browser`. |
| Session note "the browser could not be signed in: …" | The gateway's sign-in failed. The server log has a `browser sign-in failed` line of the `gateway` component with the session and Cognito's error. |
| The app shows its sign-in page | The tokens ran out or the sign-in failed. The model reopens the browser after a renewal; look for the note above. |
| `the host could not be reached` (HTTP 502 to the browser) | The gateway could not connect: name resolution from the server pods, or the network path, such as a PrivateLink endpoint or a security group. The server log has the address it dialled. |

## Security

- Session pods still reach nothing but the gateway and cluster DNS. The browser adds no egress to them.
- Anything in the pod that holds the session token can use the proxy, within the same rules: what is enforced is the rules, not which program connects.
- The gateway cannot see inside a TLS tunnel, so it cannot tell a read from a write. That is why `browser` takes write access and read-only tasks cannot browse.
- The sign-in's tokens stay in the pod while they last. A session can read them, since it has a shell. They expire within the token lifetime and belong to the test account.
