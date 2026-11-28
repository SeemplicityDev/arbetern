# The planner

The planner is a small model you host yourself. Before a session starts work, arbetern asks it to turn the person's request into a plan for that one request. It never answers the request and never calls a tool. In the background it also keeps a short written profile of each person, which it reads again when it plans that person's next request. It is optional: without it every request runs unchanged on a default harness.

## What it decides

For a new session of a person (a Slack thread or a console conversation) the planner returns:

| Field | What it is | Bounds |
|---|---|---|
| Prompt | The request rewritten so the session can act on it without other context. References such as "it" or "same as last time" are resolved from the thread and the person's recent requests. Names, ids, numbers and links are kept as written. | 2,000 characters |
| Brief | What this person usually means and wants, from their profile and their recent requests. Often empty. | 500 characters |
| Skills | Which of the skills the person may use are worth loading. | 4 |
| Tool groups | Which integrations the request needs. Used only with `PLANNER_NARROW_TOOLS=true`; otherwise the session is offered every tool the person may use. Slack and arbetern's own tools are always offered. | |
| Model tier | `fast`, `general`, `code` or `heavy`, which map to `MODEL_FAST`, `MODEL_GENERAL`, `MODEL_CODE` and `MODEL_HEAVY`. | |
| Pod size | `light` or `code`. | |

For a follow-up in a running session it only rewrites the message into one clear instruction, using the last exchange and the person's profile.

The planner picks from a catalogue arbetern gives it, and the catalogue holds only what the person's access covers. An id the planner invents is dropped. It cannot grant anything: the gateway checks every call against the access policy whatever the plan says.

The person's own words always travel with the rewritten prompt, and the session's page in the console shows whether the harness came from the planner or the default.

Workflows, dashboards and projects do not use the planner. Their harness comes from their descriptor: the pinned skills, and the model a workflow or project names. A dashboard runs on the general tier.

## The profile of a person

The planner also writes what arbetern knows about a person as prose: up to 1,200 characters of plain text on what they work on, the systems, repositories and channels they use most and how they like their answers. The profile is stored with the person's [memory](STATE.md#per-person-memory), shown to them on the console's Profile page and given back to the planner with their next request.

The replica holding the scheduling lease writes profiles once an hour. For each person who has no profile yet, or has had new turns since theirs was written, it sends the profile written before and up to 60 of their newest turns, with the answers of the latest 15, and stores what comes back. The oldest turns are left out when the input would not fit.

- One pass asks for at most 25 profiles. The others wait for the next hour.
- A profile is rewritten only when it is at least six hours old.
- A profile call waits for a free slot the way a plan does, and gives up after two minutes.
- After three failures in a row the pass stops asking until the next hour. A profile that could not be written stays as it was.
- Without `PLANNER_URL` no profile is written. Profiles written earlier are kept and shown, and nothing reads them.

## When it is down or slow

Planning runs beside the pod start, so a healthy planner adds no wait.

| Situation | What happens |
|---|---|
| `PLANNER_URL` is empty | Every request runs with the default harness and the person's own words. The log says so once at start. |
| The planner does not answer within `PLANNER_PLAN_TIMEOUT` (45s) | The session starts with the default harness. The pod is released at the latest 15 seconds after that timeout, and never later than the start deadline. |
| The planner is unreachable or answers 5xx | The same, at once. After three such failures in a row arbetern skips the planner for 15 seconds, then tries again. |
| All slots are busy | A new session waits for a slot until the plan timeout. A follow-up does not wait: it goes through unchanged. |
| A follow-up rewrite takes longer than `PLANNER_REWRITE_TIMEOUT` (4s) | The follow-up goes through unchanged. A follow-up is held for at most that timeout plus one second. |
| The answer is not usable | The default harness. |

The default harness offers every tool the person may use and loads no skills, runs on the general tier, and uses a `code` pod when the request mentions repository work (pull requests, a repository, failing tests) and a `light` pod otherwise.

A session that fell back says why in the notes of its harness, for example "The planner did not answer in time. The default harness and the person's own words were used."

## Settings

| Variable | Chart value (`helm/`) | Default | Meaning |
|---|---|---|---|
| `PLANNER_URL` | `planner.url` | empty | Base URL of the planner, for example `http://arbetern-planner.arbetern.svc:9931`. |
| `PLANNER_MODEL` | `planner.model` | `planner` | The model name sent with each call: `model.alias` of `helm-planner`. |
| `PLANNER_SLOTS` | `planner.slots` | `2` | Calls in flight at once, per arbetern replica. Match `parallel` of `helm-planner`. |
| `PLANNER_PLAN_TIMEOUT` | `planner.planTimeout` | `45s` | Longest wait for a plan. |
| `PLANNER_REWRITE_TIMEOUT` | `planner.rewriteTimeout` | `4s` | Longest wait for a follow-up rewrite. |
| `PLANNER_NARROW_TOOLS` | `planner.narrowTools` | `false` | Let the plan's tool groups cut down the tools a session is offered. |
| `MODEL_FAST`, `MODEL_GENERAL`, `MODEL_CODE`, `MODEL_HEAVY` | `models.*` | `haiku`, `sonnet`, `sonnet`, `opus` | The model of each tier: a label (`haiku`, `sonnet`, `opus`, `fable`) or an Anthropic model ID. |

The slots are counted per replica. With two arbetern replicas and `PLANNER_SLOTS=2`, up to four calls can reach a planner that serves two at a time; the others queue inside the planner and may run into the timeout. Either accept that or raise `parallel`.

## The helm-planner chart

`helm-planner` runs llama.cpp's server with one GGUF model behind a cluster-internal Service.

```sh
helm upgrade --install arbetern-planner ./helm-planner --namespace arbetern
```

Its NOTES print the address to put into `planner.url` of the server chart. With the release name above in the namespace `arbetern` it is `http://arbetern-planner.arbetern.svc:9931`.

| Value | Default | Meaning |
|---|---|---|
| `image.repository`, `image.digest` | `ghcr.io/ggml-org/llama.cpp`, a pinned digest | The llama.cpp server image, by digest. llama-server renames flags between releases, so check the chart's arguments against the new image's `--help` before moving the digest. |
| `model.repository`, `model.digest` | `ai/qwen3.5`, a pinned digest | The model on Docker Hub and the digest of its GGUF weights layer (Qwen3.5 4B, Q4_K_M, 2.74 GB). |
| `model.alias` | `planner` | The model name the server answers to. |
| `model.cacheSize` | `4Gi` | Size of the volume the weights are kept in. |
| `port` | `9931` | Service and container port. |
| `contextSize` | `65536` | Context tokens across all slots. Each slot gets `contextSize / parallel`. |
| `parallel` | `2` | Slots: requests served at once. |
| `threads` | `8` | CPU threads. Keep equal to `resources.limits.cpu`. |
| `resources` | 8 CPU, 16Gi, requests equal to limits | |
| `clients.namespaceSelector`, `clients.podSelector` | the namespace `arbetern`, pods labelled `app.kubernetes.io/name: arbetern` | Who may call the planner. Both empty is refused. |
| `egress.httpsCIDRs` | `0.0.0.0/0` | TCP 443 destinations for the weights fetch. The registry redirects to a CDN, so a narrow list breaks the fetch. |
| `replicas` | `1` | Fixed: the schema refuses any other count. |

How it behaves:

- **First start.** The container fetches the weights layer from Docker Hub by digest, checks the SHA-256 and then starts the server. `/health` answers 503 until the model is loaded; the startup probe allows ten minutes.
- **The weights live in an `emptyDir`.** A rescheduled pod fetches them again.
- **Updates recreate the pod**, so two copies of the model never have to fit on the node at once. The planner is away for the length of a start; requests in that window use the default harness.
- **Network.** A NetworkPolicy admits only the pods matching `clients`, and lets the planner reach only DNS and TCP 443. The planner holds no credentials and has no service account token.
- **No GPU.** The defaults run on CPU.

If the server chart is not installed in the namespace `arbetern`, or its pods carry another name label, set `clients` to match, or every call is dropped by the NetworkPolicy and looks like an unreachable planner.

## Sizing

The defaults (8 CPU, 16Gi, two slots of 32,768 tokens each) are a starting point; no measurements ship with the repository. Size it from your own log instead. Every call writes one line on the arbetern side, in this form (the numbers are made up):

```
[planner] plan read=1840 cached=5210 wrote=212 ms=3900
[planner] rewrite read=310 cached=880 wrote=41 ms=650
[planner] profile read=4300 cached=260 wrote=230 ms=38000
```

`read` is uncached prompt tokens, `cached` the part served from the prompt cache, `wrote` the output tokens and `ms` the whole call including the wait for a slot. A failed call ends with `err=...`.

- `ms` for `plan` well under `PLANNER_PLAN_TIMEOUT` and for `rewrite` well under `PLANNER_REWRITE_TIMEOUT`: nothing to do.
- Many `err=planner: deadline passed`: add CPU and threads, or raise the timeouts. A plan that arrives late is thrown away, so a planner that is always late is worse than none.
- Many `err=planner: no free slot` on rewrites: raise `parallel` (and `contextSize` with it, to keep the tokens per slot) and `PLANNER_SLOTS`.
- A plan call reads the whole catalogue: every skill description and tool name the person may use. The largest request must fit one slot.
- A `profile` call reads up to 24,000 characters of a person's profile and turns and holds one slot while it runs, so plans and rewrites have one slot fewer during the hourly pass. Many `profile` lines that end in `err=planner: deadline passed` mean the planner is too slow for them: the same pass stops after three, and the server's log line `[user-context] profiles: ...` counts them as failed.

Memory is dominated by the weights plus the context of all slots; 16Gi leaves room for both with the default model.

## Running it locally

Use the same llama.cpp release the chart pins, so the flags match. Fetch the weights the way the chart does:

```sh
REPO=ai/qwen3.5
DIGEST=sha256:00fe7986ff5f6b463e62455821146049db6f9313603938a70800d1fb69ef11a4   # model.digest in helm-planner/values.yaml
TOKEN=$(curl -fsS "https://auth.docker.io/token?service=registry.docker.io&scope=repository:$REPO:pull" \
  | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
curl -fsSL -H "Authorization: Bearer $TOKEN" -o planner.gguf \
  "https://registry-1.docker.io/v2/$REPO/blobs/$DIGEST"
echo "${DIGEST#sha256:}  planner.gguf" | shasum -a 256 -c -
```

Start the server with the chart's arguments, scaled to the machine:

```sh
llama-server --model planner.gguf --host 127.0.0.1 --port 9931 --alias planner \
  --ctx-size 65536 --parallel 2 --threads 8 --reasoning off --no-webui --metrics
```

Wait for the health check, then point arbetern at it:

```sh
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:9931/health   # 200 when the model is loaded
export PLANNER_URL=http://127.0.0.1:9931
```

arbetern calls one route, `POST /v1/chat/completions`, with a JSON schema as `response_format` and thinking switched off; `GET /health` is called only by the chart's probes. Any server that speaks that API and honours the schema can stand in for llama.cpp; only llama.cpp at the pinned release is what the chart runs.
