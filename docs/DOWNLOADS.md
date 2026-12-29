# Downloads

Code sessions can download what a repository's own tooling needs: packages from a package index, a language runtime, container images. A session pod still has no network route of its own. Its commands reach the hosts the deployment lists through the session gateway, which passes downloads and nothing else: a request that sends data is refused, so nothing can be published, pushed or uploaded this way.

## How it works

- The supervisor in the pod runs a small https proxy on a loopback port and points the session's commands at it (`HTTPS_PROXY`). `uv`, `pip`, `npm`, `go`, `cargo`, `curl` and the [container engine](CONTAINERS.md) use it with nothing to set up.
- The proxy reads each request, which takes a certificate the client accepts. The supervisor makes a certificate authority for the session when it starts, keeps its key in memory only, and points the commands at it (`SSL_CERT_FILE` and the variables in [What a command sees](#what-a-command-sees)). The certificate vouches for the proxy to the processes of that one pod and to nothing else.
- The proxy forwards `GET` and `HEAD` requests to the gateway, as `GET /download/<host>/<path>` with the session token, and refuses every other method itself. The gateway checks, in this order:
  - the session is a code session that is still serving;
  - a request is in progress;
  - the session's ceiling and the access policy give `downloads` read access to the person the request runs for, and to the person who opened the session;
  - the host and port are listed.

  It then fetches the address over https and streams the answer back. It follows no redirect: the client gets the redirect and asks for the new address, which is checked like any other.
- The gateway sends the host only what a download needs: the path and query, the `Accept`, `Range`, `User-Agent` and cache headers, and the client's own `Authorization`, such as the short-lived token a registry hands out. For a host it holds a credential for, it sends that credential instead ([Credentials](#credentials)).
- The [audit log](ACCESS.md#audit-log) has one `tool` entry for `downloads` per host and burst of requests: the host, how many requests, the bytes received and how long the burst lasted. A burst ends when the host has been quiet for 10 seconds, or after two minutes. Refusals are `deny` entries with the reason, counted the same way.
- With `downloads` in `SENSITIVE_INTEGRATIONS`, a session that downloads stores no transcript text ([SENSITIVE.md](SENSITIVE.md)).

## Who gets it

All of these:

- The deployment lists hosts (`DOWNLOAD_HOSTS`). Without hosts there are no downloads.
- The session is a code session: a coding request, a project, or a workflow with `size: code` ([WORKFLOWS.md](WORKFLOWS.md)). A light session has no shell to download with.
- The access policy gives `downloads` read access: `integrations.downloads.read` for people, `downloads` in a service's `read` list ([ACCESS.md](ACCESS.md)). Read access is enough because a download changes nothing, and for the same reason a read-only task may download.

## Hosts

`DOWNLOAD_HOSTS` lists where commands may download from, written like the browser's hosts ([BROWSER.md](BROWSER.md#hosts)): a host name, a `*.` suffix for its subdomains, either with a port, and `host=other:port` to dial another address for a host.

The server chart lists these by default (`sessions.downloads.hosts`):

| Hosts | For |
|---|---|
| `registry-1.docker.io`, `auth.docker.io`, `production.cloudfront.docker.com`, `production.cloudflare.docker.com` | Docker Hub: the registry, its sign-in, and the hosts it serves image layers from |
| `pypi.org`, `files.pythonhosted.org` | PyPI: the index and its files |
| `releases.astral.sh` | The Python builds `uv` installs when a project needs a version the image lacks |

A list of your own replaces the default, so repeat what you keep. Add what your repositories install from:

| To install | List |
|---|---|
| npm packages | `registry.npmjs.org` |
| Go modules | `proxy.golang.org`, `sum.golang.org` |
| Rust crates | `index.crates.io`, `static.crates.io` |
| Images from another registry | The registry's host, its sign-in host and the hosts it redirects layer downloads to |
| Packages from a private index | The index's host, and a [credential](#credentials) for it |

A registry or an index often answers a download with a redirect to another host, which must be listed too. When an install fails, the `deny` entries of the audit log name the host that was asked for.

A listed host is readable in full by every session with `downloads`: list a host for what it serves, not for one file on it.

## Credentials

A session pod never holds a credential for a download host. The gateway adds one for the hosts it has one for, in place of whatever the pod sent:

- **A user name and a password** (`DOWNLOAD_CREDENTIALS`, chart `secretValues.download-credentials`): one `host=username:password` per line, sent to that host as HTTP Basic authentication. Each host must be one of the listed hosts, named without `*`.

  ```yaml
  secretValues:
    download-credentials: |
      auth.docker.io=REPLACE:REPLACE
      packages.example.com=REPLACE:REPLACE
  ```

  For Docker Hub the credential goes to `auth.docker.io`, its sign-in host, with an access token as the password. Pulls then count against that account instead of the address all sessions share, which Docker Hub limits far more tightly for pulls without an account.
- **AWS CodeArtifact.** A listed host of the form `<domain>-<account>.d.codeartifact.<region>.amazonaws.com` needs no entry. The gateway asks CodeArtifact for an authorization token as arbetern's own AWS identity and renews it before it runs out. That identity needs `codeartifact:GetAuthorizationToken` on the domain, `sts:GetServiceBearerToken`, and `codeartifact:ReadFromRepository` on the repositories sessions install from. An entry for the host in `DOWNLOAD_CREDENTIALS` wins over this.

A credential lets sessions read whatever its account can read on that host, so give it read access only.

## Settings

| Variable | What it does | Chart value |
|---|---|---|
| `DOWNLOAD_HOSTS` | Comma-separated hosts commands may download from, as above. Empty turns downloads off. | `sessions.downloads.hosts` |
| `DOWNLOAD_CREDENTIALS` | One `host=username:password` per line for listed hosts. | `secretValues.download-credentials` |

arbetern refuses to start with a credential for a host that is not listed, and the chart refuses to render credentials without hosts.

## What a command sees

| Variable | Value |
|---|---|
| `HTTPS_PROXY`, `https_proxy` | The session's proxy, `http://127.0.0.1:<port>` |
| `NO_PROXY`, `no_proxy` | The pod itself and the gateway, which are reached directly |
| `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `PIP_CERT`, `CARGO_HTTP_CAINFO` | The system's certificate authorities plus the session's own, in one file |
| `NODE_EXTRA_CA_CERTS` | The session's certificate authority alone, which Node adds to its own list |
| `XDG_CACHE_HOME` | `.cache` in the workspace |

A session with a shell keeps its caches in the workspace: the largest volume it has, and the one its checkouts are on. A package manager that links files out of its cache, as `uv` does, then installs a second time without fetching or copying, and nothing is cached beyond the session.

Plain `http` addresses are not proxied and have no route. A tool that brings its own certificate store and reads none of these variables, such as a Java build, cannot download until it is pointed at the session's certificate authority file.

## Troubleshooting

| What you see | Where to look |
|---|---|
| `403` with "it is not one of the download hosts" | The host is not listed. The message and the `deny` entry in the audit log name it; often it is where a listed host redirected to. |
| `403` with "This session has no downloads" | The session is not a code session, or its ceiling lacks `downloads`: the policy does not give it to the person who opened the session. |
| `403` with "No request is in progress" | Something downloads between requests, such as a container that restarts and pulls. Downloads work only while a request runs. |
| `405` with "Only downloads go through this session's proxy" | A command tried to send data: an upload, a publish, a push. |
| `502` "arbetern could not sign in to …" | The credential for that host failed. The server log has a `no credential for a download host` line of the `gateway` component with the session, the host and the cause, such as a missing CodeArtifact permission. |
| `502` "the host could not be reached" | The gateway could not connect: name resolution from the server pods, or their own way out. The server log has the host. |
| A certificate error in a tool | The tool reads none of the variables above. Point it at the file `SSL_CERT_FILE` names. |
| Session note "downloads were left out: …" | The supervisor could not start the proxy; the note says why. |

## Security

- Session pods still reach nothing but the gateway and cluster DNS. Downloads add no egress to them.
- The gateway decides, not the pod. Anything in the pod that holds the session token can ask the gateway directly, and gets the same answers: listed hosts, `GET` and `HEAD`, while a request runs.
- Nothing leaves a session through a download except the address it asks for. A session that has read something can put it in an address, and the listed host sees that address; that is why `downloads` is granted like any other integration, and why the list should hold registries and not arbitrary hosts.
- The session's certificate authority is trusted by the commands of its own pod only, through their environment. Its key never leaves the supervisor's memory, and both end with the pod.
- A credential of arbetern's never reaches the pod. What does reach it is what the host answers, such as the short-lived token a registry hands to an authenticated pull, which works only through the same gateway.
