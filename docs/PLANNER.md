# The planner

The planner is a small model you host yourself. Before a person's session starts work, arbetern asks it what kind of request this is, which decides the model and the pod the session runs on, and then to turn the request into a plan. It never answers the request and never calls a tool. In the background it also keeps a short written profile of each person, which every later session of that person is handed. It is optional: without it every request runs unchanged on the default model and a default harness.

## What it decides

For a new session of a person (a Slack thread or a console conversation) the planner is asked twice: for a route before anything is started, and for a plan while the pod starts. A follow-up in a running session is not sent to it. The session already holds the conversation, so the message goes to it as written, with the replies posted in the thread since the previous request. A request that [names its skills](ACCESS.md#sessions-a-key-opens), which the API allows, is asked for a route only.

### The route: model and pod size

The route reads the request (its first 400 and last 300 characters) and 500 characters of the thread: its first 200, which say what the thread is about, and its newest whole lines. It answers with three short strings: what has to be done, in a few words, and the two things arbetern acts on:

| Field | Values | What it decides |
|---|---|---|
| Work | `code` when the request works on a source repository (reading, changing, building or testing code, a pull request), `other` for everything else | The pod: `code` has a workspace, a shell and room for checkouts and builds, `light` has none of them. |
| Effort | `quick`, `standard` or `hard` | The level of model the request needs, and how much that model reasons. |

arbetern then picks the model. Of the [models on offer](CONFIGURATION.md#models) that take this kind of work at this level, the cheapest by the price feed runs the session; when none reaches the level, the strongest one does. A person who picked a model in the console keeps it, and the route only sets its effort and sizes the pod. The model, its effort and the pod size stay for the life of the session.

A `hard` request runs at the strongest reasoning effort its model accepts, the `effort` of its entry in [`MODELS`](CONFIGURATION.md#models). A `quick` or `standard` one runs at the entry's `usual_effort`: `medium`, unless you set another. The stronger the effort, the more a model writes before each step, and that is most of the time a request takes. The gateway sets the effort on every model call, so the session cannot change it. Follow-ups keep the effort of the opening request: changing it inside a session would have the model read the whole conversation again, uncached.

The answer is held to a grammar, and the planner reports how likely the other values were. When it gave the more demanding reading (`code` over `other`, or the next effort up) a probability of 20% or more, arbetern takes that reading: a pod without a workspace, or a model too small for the request, costs the person a failed answer, while the opposite costs a little money and time. A level that was such a close call picks the stronger model and not its deepest thinking as well: the request runs at the effort of the lower level, and the notes on the session's page say so.

The route rates one request. In a thread whose last session has ended, the new session [starts no weaker than that one](SESSIONS.md#what-a-session-is), whatever the route says of the message that opened it.

### Rules of your own

The route rates a request in general terms. `planner.rules` (`PLANNER_RULES`) adds the cases your organization wants served its own way. Each rule describes some requests in plain words and says how hard to treat them, which model to run them on, or at which effort:

```yaml
planner:
  rules:
    - when: a review of a pull request that is rated high risk
      examples: ["review PR 12 in orders-api, it is rated high risk"]
      level: 3
      effort: high
    - when: changes the code or configuration of payments
      level: 3
    - when: translates or rewords a text
      model: haiku
      effort: low
```

| Field | What it is |
|---|---|
| `when` | Which requests the rule is for, in up to 160 characters. Required. |
| `examples` | Up to three requests that fit, each of up to 160 characters. One or two of them help the planner more than a longer `when`. |
| `level` | How hard the request counts: `1` quick, `2` standard, `3` hard, as in [`MODELS`](CONFIGURATION.md#models). It picks the model and, without an `effort`, the effort. |
| `model` | The model to run on: an `id` of `MODELS`. |
| `effort` | The reasoning effort, up to the strongest the model accepts. |

A rule names a level, a model or an effort; what it leaves out follows from the route. The planner says which one rule the request clearly fits, or none, in the same answer as the route, so rules cost no call of their own. They change neither the pod size nor what the session may reach, and a model the person picked in the console stands over a rule's. At most ten rules are read, since the planner reads them all again after each restart. arbetern refuses to start with a rule it cannot use.

A system that opens sessions through the API may know what a rule asks for, such as how risky a change is. It should say so in the first sentence of its request, because the route reads only the start and the end of a long one.

### The plan: prompt and skills

| Field | What it is | Bounds |
|---|---|---|
| Prompt | What a short request refers to: words such as "it" or "same as last time" are resolved from the thread and the person's earlier requests. The session is given the person's own words first and this reading after them, marked as one that can be wrong. A request of more than 240 characters, or one with nothing before it, gets none. | 400 characters |
| Skills | Which of the skills the person may use are worth loading. | 4 |
| Tool groups | Which integrations the request needs; see [below](#the-tools-a-session-lists). | |

What the planner reads for a plan, and why so little: on a CPU every token it reads or writes is time the person waits for.

- **The catalogue**, in the system message: the fixed instructions, then each skill the person may use with the start of its description, and the tool groups: each integration the person may use, with the names of its tools, apart from Slack and arbetern itself, whose tools every session lists. People with the same access get the same bytes, so llama.cpp serves this part from its prompt cache and reads it only once.
- **The request** and what resolves it, in the user message: three of the person's earlier requests (120 characters each, oldest first), 500 characters of the thread (its first 200 and its newest whole lines) and the request itself. A reply under an alert or a report most often means that first message, and one late in a long thread what was said last: on 15 such requests the planner read 4 right from the newest lines alone and 14 from both. The three are the latest request, for "same as last time", and, with an [S3 Vectors index](STATE.md#semantic-memory-s3-vectors), the two closest to this one; a request that repeats one already chosen is skipped, and the newest requests fill what the matches leave. Without an index they are the newest three. A request longer than 1,200 characters is planned from its first 1,200.

The answer is held to a grammar of one JSON object on one line, so the planner writes nothing but the fields.

The route's instructions are the same bytes for every request and every person, about 1,100 tokens. arbetern has the planner read them at start and again every five minutes, so a route finds them in the prompt cache and reads only the request. It does the same with the current catalogues of the people who asked something last, up to four that differ, so plans are fast again within minutes of a restart or an edited skill. A catalogue it has not read yet takes 20 to 40 seconds on 8 CPUs, which is why a plan may take a minute.

The planner picks from a catalogue arbetern gives it, and the catalogue holds only what the person's access covers. An id the planner invents is dropped. It cannot grant anything: the gateway checks every call against the access policy whatever the plan says.

### The tools a session lists

A session lists the tools it most likely needs and looks up the others: see [Tools on request](SESSIONS.md#tools-on-request). The plan names the integrations the request needs, and the integrations that the picked skills name are among them. A session whose plan or skills name any lists those and leaves the rest on request. Without a plan, or with one that names none, it goes by what its request says itself, and lists as many as fit when that says nothing either.

The session's page in the console shows the model, how it was chosen (picked by the planner, chosen by the person, or the default) and whether the harness came from the planner, from the skills the request named, or the default. In Slack the model is named in small print under each answer.

## Seeing what it did

Every route and plan is kept with its session (see [STATE.md](STATE.md)). On the session's page in the console, where the planner is called the inference model, the opening request of a thread or console session shows both calls, each with:

- How the call went: used, too late (it answered after the session had already taken the request), busy, too slow, unreachable, unusable or cancelled, with the error when there was one, and whether the request reached the planner at all.
- How long it took and the tokens it read, found in its prompt cache and wrote, the same figures as the `planner call` log line.
- What it answered, as it wrote it, and the text the session was given because of it.
- What it read: each data block of its user message in order, and its instructions with the catalogue.

Only the person who opened the session and state viewers see these records. Records written after the session first reads a sensitive integration, and plans whose thread holds arbetern's own earlier messages (which may carry what a sensitive session read), are kept without their text.

The **Usage** page's Performance tab lists the planner's calls under **Inference model**, one row per task named after `PLANNER_MODEL` (`planner · route`, `planner · plan`, `planner · profile` and `planner · warm` with the default). Each row gives the number of calls, the median, 95th percentile and slowest call, the share that was answered, how many were too slow, unusable, unreachable or busy, how many never reached the planner (every slot was busy, or it was being skipped as unreachable), and the tokens a call read, took from the prompt cache and wrote on average. A profile call's time includes its wait for a quiet planner. Comparing those rows before and after a change of prompt, model or hardware shows whether the planner got faster and how often requests fell back.

Workflows, dashboards and projects do not use the planner: their prompts are long instructions written once, which a small model reads less reliably than the person who wrote them. Their harness comes from their descriptor: the pinned skills, the model a workflow or project names (else the lineup's cheapest model for standard requests) and the pod size. A workflow runs in a `light` pod unless its descriptor says `code`, a dashboard always in a `light` one and a project always in a `code` one. They run at the model's default effort.

## The profile of a person

The planner also writes what arbetern knows about a person as prose: up to 1,200 characters of plain text on what they work on, the systems, repositories and channels they use most and how they like their answers. The profile is stored with the person's [memory](STATE.md#per-person-memory), shown to them on the console's Profile page, and handed to each of their sessions as the brief: "Preferences inferred from this person's earlier requests". The session gets it whether or not the plan came through.

The replica holding the scheduling lease writes profiles once an hour. For each person who has no profile yet, or has had new turns since theirs was written, it sends the profile written before and the person's newest 20 requests, each cut to 160 characters and without the answers, and stores what comes back.

- **It never competes with a route or a plan.** A profile call starts only when no route or plan of this replica is waiting or running and the planner's `/slots` reports no slot at work, which covers the other replicas. A route or plan that starts while a profile call runs cuts it short, and the profile call starts again once the planner is quiet; the log line counts this in `yielded`. Profile calls run one at a time.
- One pass asks for at most `PLANNER_PROFILES_PER_HOUR` profiles (6). The others wait for the next hour. `0` turns profile writing off.
- A profile is rewritten only when it is at least six hours old.
- One attempt may take two minutes. A profile call waits at most ten minutes for a quiet planner; then the pass leaves the rest to the next hour and counts them as waiting.
- A person whose profile failed is asked again once they have new turns, or after 24 hours. After three failures in a row the pass stops asking until the next hour. A planner that is busy or away counts against nobody. A profile that could not be written stays as it was.
- Without `PLANNER_URL`, or with `PLANNER_PROFILES_PER_HOUR=0`, no profile is written. Profiles written earlier are kept, shown and handed to sessions.

The same pass writes two more kinds of profile, for the console's Context page and for no session: one of each Slack channel in which requests are remembered, on what is asked there and what its answers have to be like, and one of the organization, on what it is and what its people ask for. They follow the rules above, with a count of `PLANNER_PROFILES_PER_HOUR` of their own: the busiest channels first, and the organization after them, with a call kept back for it in a pass that finds its profile due. One rule bends for the organization: after an access admin changes or removes what they wrote about it, the next pass rewrites its profile, whatever its age. A channel's is written from the requests asked in it. The organization's has instructions of its own and more to read than requests: what an access admin wrote about the organization, its repositories, what the summaries of its public channels say, and requests taken from each public channel in turn, so that the busiest channel does not speak for all. That makes it the largest profile call, up to about 15,600 characters of instructions and evidence against 5,800 for a person's, and the one that comes closest to the two minutes an attempt may take: in the log it is the `planner call` line of kind `profile` with the largest `read_tokens`. Both are told to name nobody. See [STATE.md](STATE.md#shared-context) for who reads them and for what sessions are told instead.

## When it is down or slow

A request is stored as soon as it arrives, and its pod starts once the route has answered, about two seconds later. Planning runs beside the pod start, so a plan that is ready before the pod checks in adds no wait. A slower one holds the pod at check-in, up to the plan timeout plus 15 seconds.

| Situation | What happens |
|---|---|
| `PLANNER_URL` is empty | Every request runs on the default model, on a `code` pod, with the default harness and the person's own words. The log says so once at start. |
| The route does not answer within `PLANNER_ROUTE_TIMEOUT` (15s) | The session starts on the default model and a `code` pod, which fits any kind of work. The plan is still asked for. |
| The plan does not answer within `PLANNER_PLAN_TIMEOUT` (1m) | The session keeps its model and pod and gets the default harness. The pod is released at the latest 15 seconds after that timeout, and never later than the start deadline. What the planner read before the timeout stays in its cache, so the next plan is faster. |
| The planner is unreachable or answers 5xx | The same, at once. After three such failures in a row arbetern skips the planner for 15 seconds, then tries again. |
| All slots are busy | The call waits for a slot until its timeout. |
| The answer is not usable | The default model and a `code` pod for a route, the default harness for a plan. |
| The planner restarted | The first route reads its instructions again, which takes about 20 seconds on 8 CPUs and runs into the route timeout; what it read stays cached, so the next one is fast. The warm-up every five minutes usually gets there first. |

The default model is the lineup's cheapest model for standard requests, and it runs at the effort of one. The default harness offers every skill the person may use: the session sees the name and description of each and reads the text of the ones it needs. Its tools are listed [as far as they fit](SESSIONS.md#tools-on-request).

A session that fell back says why in the notes of its harness, for example "The planner did not answer in time. The default model and a pod for any kind of work were used."

## Settings

| Variable | Chart value (`helm/`) | Default | Meaning |
|---|---|---|---|
| `PLANNER_URL` | `planner.url` | empty | Base URL of the planner, for example `http://arbetern-planner.arbetern.svc:9931`. |
| `PLANNER_MODEL` | `planner.model` | `planner` | The model name sent with each call: `model.alias` of `helm-planner`. |
| `PLANNER_SLOTS` | `planner.slots` | `2` | Routes and plans in flight at once, per arbetern replica. Match `parallel` of `helm-planner`. |
| `PLANNER_ROUTE_TIMEOUT` | `planner.routeTimeout` | `15s` | Longest wait for a route. A new session's pod is not started before the route answered or this ran out. |
| `PLANNER_PLAN_TIMEOUT` | `planner.planTimeout` | `1m` | Longest wait for a plan. |
| `PLANNER_PROFILES_PER_HOUR` | `planner.profilesPerHour` | `6` | Profiles the hourly pass asks for; `0` turns profile writing off. |
| `PLANNER_RULES` | `planner.rules` | none | Your own cases of how a request is routed, as a JSON list. See [Rules of your own](#rules-of-your-own). |
| `MODELS` | `models.lineup` | the built-in Claude lineup | The models sessions run on and what each is picked for. See [CONFIGURATION.md](CONFIGURATION.md#models). |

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
| `batchSize` | `256` | Prompt tokens read in one step (`--batch-size` and `--ubatch-size`). The server starts a new request, and lets go of a cancelled one, only between steps. |
| `promptCacheMiB` | `2048` | Memory for prompt states a slot moved on from (`--cache-ram`), so a plan finds its catalogue again after a route or a profile call used the slot. |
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
- **The prompt cache.** Qwen3.5 is a hybrid model: llama.cpp can reuse a cached prefix only from a checkpoint, and it keeps one where a message starts. That is why everything that repeats sits in the system message. A slot taken over by another call keeps its state in `promptCacheMiB`; a call cut short keeps what it had read in its slot. After a restart the next warm-up reads the route's instructions and the catalogues again; a plan that comes before it reads the whole of its catalogue.

If the server chart is not installed in the namespace `arbetern`, or its pods carry another name label, set `clients` to match, or every call is dropped by the NetworkPolicy and looks like an unreachable planner.

## Sizing

Every call writes one line on the arbetern side, in this form (the numbers are made up, and the time is left out):

```json
{"level":"INFO","msg":"planner call","component":"planner","kind":"route","read_tokens":36,"cached_tokens":1114,"output_tokens":17,"duration":1900000000,"yielded":0}
{"level":"INFO","msg":"planner call","component":"planner","kind":"plan","read_tokens":140,"cached_tokens":890,"output_tokens":45,"duration":6200000000,"yielded":0}
{"level":"INFO","msg":"planner call","component":"planner","kind":"profile","read_tokens":1250,"cached_tokens":210,"output_tokens":180,"duration":41000000000,"yielded":1}
```

`read_tokens` is uncached prompt tokens, `cached_tokens` the part served from the prompt cache, `output_tokens` what the planner wrote and `duration`, in nanoseconds, the whole call including the wait for a slot, and for a profile the wait for a quiet planner. `yielded` counts how often a profile call gave way to a route or a plan. A failed call carries its `error`.

- `duration` for `route` well under `PLANNER_ROUTE_TIMEOUT` and for `plan` well under `PLANNER_PLAN_TIMEOUT`: nothing to do.
- `cached_tokens` of 0 on most routes or plans: the prompt cache does not hold the instructions. Check that `promptCacheMiB` is set and that the pod is not restarting.
- Many routes with the error `planner: deadline passed`: every one of them started its session on the default model and a `code` pod. Add CPU and threads; raising `PLANNER_ROUTE_TIMEOUT` makes people wait longer for the pod to start.
- Many plans with the error `planner: deadline passed`: add CPU and threads, or raise `PLANNER_PLAN_TIMEOUT`. A plan that arrives late is thrown away, so a planner that is always late is worse than none.
- Routes and plans that wait long for a slot (`duration` far above the pod's own timings): raise `parallel` (and `contextSize` with it, to keep the tokens per slot) and `PLANNER_SLOTS`.
- The `profile pass done` line of the `user-context` component says how many profiles were written (`summarised`), failed (`summaries_failed`) or wait (`summaries_waiting`), and whether the planner stayed busy (`summarizer_busy`).

### The planner's own log

The planner pod logs each call too, at llama.cpp's default verbosity, as one JSON object a line: `{"type":"log","time":…,"level":"info","msg":"…"}`, which the chart's `logging.format: json` asks for with `--log-jsonl` ([LOGGING.md](LOGGING.md)). The words below are found in `msg`. `select` names the slot and, when it picks one by similarity, how much of that slot's earlier prompt the call keeps (`f_keep`). A long prompt adds `prompt processing` progress lines, `prompt eval time` and `eval time` give the tokens read and written with their rates, and `release` ends the call. A call that arbetern cut short, at its timeout or when a profile call gave way, shows `cancel task` and no timings. The pod's lines do not say whether a call was a route, a plan or a profile, and their `time` counts from the server's start: match them to the `planner call` lines with `kubectl logs --timestamps`.

For each call's prompt size, the part served from the cache and the checkpoints saved and restored, set `logging.level: debug`, which is llama.cpp's verbosity 4. It also writes a line for every `/slots` and `/metrics` request, and arbetern asks `/slots` every second while a profile call waits or runs. The chart offers no level above that, and `extraArgs` must not set one or `--verbose`: from verbosity 5 on, the server writes the prompts, with people's requests and profiles, into its log.

Memory is the weights, the context of all slots, the checkpoints of the hybrid model and `promptCacheMiB`. With the defaults that is about 10 GiB of the 16Gi; keep `promptCacheMiB` small enough that the sum stays under the limit, since llama.cpp's own default of 8 GiB does not fit beside the rest.

### Measured

On an Apple M4 Pro, llama.cpp of the pinned release in Docker with 8 CPUs and 8 threads, the planner reads about 150 tokens per second and writes about 48 with one slot busy. On the cluster (8 vCPU arm64) it read 56 tokens per second with one slot busy and 43 with both; writing was not measured there and is taken as 12 to 16 tokens per second, the Mac's rate scaled like reading. The plans below use a catalogue shaped like production (every built-in skill and a tool group for every integration), a profile of 1,200 characters, ten earlier requests of 800 characters and an ordinary request; "thread" adds a thread of 16,000 characters.

| | Before | After |
|---|---|---|
| Plan system message (catalogue) | 2,146 tokens | 841 tokens |
| Plan, read when the catalogue is cached | 512 to 6,413 tokens (thread) | 124 to 259 tokens (thread) |
| Plan, written | 170 to 287 tokens | 35 to 71 tokens |
| Profile call, read | 5,395 tokens | about 1,255 tokens |
| First plan after a restart, Mac / cluster (estimate) | 32 s / about 85 s | 7.4 s / about 24 s |
| Later plan, Mac / cluster (estimate) | 12 to 18 s / 28 to 49 s | 1.6 to 1.8 s / 5 to 7 s |
| Later plan with a thread, Mac / cluster (estimate) | 63 s / about 150 s | 3.3 s / 10 to 12 s |
| Profile call, Mac / cluster (estimate) | 41 s / about 115 s | 11 to 13 s / 33 to 43 s |

A route reads its 1,100 tokens of instructions from the cache, about 36 tokens of request and writes about 17: 0.6 s on average on the Mac (1.8 s at most), with routes and plans taking turns on the two slots, and about 2 s on the cluster by the rates above. On 140 requests written for the purpose, 58 of them held back until the instructions were final, the route sized the pod right for 138 and never gave a request that needed a workspace a pod without one; it named the level right for 135, two too low and three too high.

[Rules](#rules-of-your-own) were measured with two sets, one for reviews with a rated risk and one of five unrelated cases, on 38 requests written to be close calls. The planner took the right rule, or rightly none, for 32. Three requests that only mentioned what a rule is about took it, and three that fitted a loosely worded rule did not. None of the 140 requests above took a rule, and their sizes and levels stayed as accurate. A route with rules writes about three tokens more.

The tools a session lists were measured on 72 requests written for the purpose, for a person who may use the 23 built-in integrations and four connectors, one of them with definitions of 567 KB. All definitions together are about 462,000 tokens. Listing what fits took about 93,000 of them on every model call, and 8 of the requests started without a tool they needed. Listing what the plan and its skills name, as a session does, took about 23,000, and 14 did. Each of those costs the session a look-up, which is far less than the 70,000 tokens every one of its calls is spared.

A plan of 1.3 s on the Mac took 10 s beside a profile call that did not give way, and 2.9 s beside one that gave way with `batchSize` 256 (5.1 s with llama.cpp's default of 2048): the plan waits for the step the server is in. On the cluster one step of 256 tokens is about 5 seconds.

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
  --ctx-size 65536 --parallel 2 --threads 8 --batch-size 256 --ubatch-size 256 --cache-ram 2048 \
  --reasoning off --no-webui --metrics
```

Wait for the health check, then point arbetern at it:

```sh
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:9931/health   # 200 when the model is loaded
export PLANNER_URL=http://127.0.0.1:9931
```

arbetern calls `POST /v1/chat/completions` with thinking switched off and a GBNF grammar in llama.cpp's `grammar` field, and `GET /slots` to see whether the planner is busy before and during a profile call; `GET /health` is called only by the chart's probes. A server that does not honour `grammar` may answer in a form arbetern cannot use, which falls back to the default harness; one without `/slots` makes profile calls give way only to the plans of their own replica. Only llama.cpp at the pinned release is what the chart runs.
