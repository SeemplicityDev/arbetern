# Sessions

Every request runs as a session: one record in the state bucket, one opencode process, one pod. This guide covers the life of a session, its limits, what the pod can and cannot reach, the Kubernetes pieces, and how to find out why a session did not start.

## What a session is

| Kind | Opened by | Runs as |
|---|---|---|
| `thread` | A mention, a reply in a thread the bot answers in, or a direct message | The person who wrote |
| `console` | The composer on the console's Sessions page | The signed-in person |
| `workflow` | A workflow tick | The workflow's service principal |
| `dashboard` | A prompt dashboard render | The dashboard's service principal |
| `project` | A project task or review round | The project's service principal |

A session carries a **harness**: the instructions, the context about the asker, the skills, the names of the tools it is offered, one model and a pod size. The pod size is `light` (answers through tools, no checkout) or `code` (a workspace volume for repository checkouts and a shell).

A session id looks like `arb_` followed by 32 hex characters. Its Job is named `arbetern-session-<those 32 characters>`.

## Lifecycle

1. **Start.** arbetern checks that the person may use the assistant, finds the open session of the thread or opens a new one, and checks the limits. For a new session it writes the record with state `starting`, creates a Job from the template of the session's size and a Secret that holds the session's token. The Secret is owned by the Job.
2. **Plan.** While the pod starts, the planner shapes the harness. The pod is held at check-in until the harness is attached or the wait runs out; the wait is the plan timeout plus 15 seconds, and never longer than the start deadline. See [PLANNER.md](PLANNER.md).
3. **Check-in.** The supervisor in the pod calls the gateway with its token and receives the harness. The session becomes `live`. It writes the opencode configuration, clones the repositories the session starts with, and starts opencode.
4. **Turns.** The supervisor long-polls for the next prompt, runs it, and uploads events as they happen: turn started, text, tool called, tool done, turn ended. arbetern relays them to the thread or the console. A follow-up in the same thread becomes the next prompt of the same session; if a request is still running it waits its turn.
5. **Idle.** A live session with no request running and none waiting ends after `SESSIONS_IDLE_TIMEOUT` (30 minutes). The next mention in the thread (or the next direct message) opens a new session, which is given the thread so far as context; a direct message outside a thread starts without the earlier messages. A plain reply in a channel thread whose session has ended is not picked up.
6. **Lifetime.** A session ends when it reaches `SESSIONS_MAX_LIFETIME` (8 hours), busy or not. The Job carries the same limit, plus a margin, as its `activeDeadlineSeconds`.
7. **Stop.** The stop word or the Stop button interrupts the request in progress. The session stays open for the next message. Deleting the first message of a thread closes its session.
8. **End.** A session that is asked to close exits on its next poll, and the cluster removes the finished Job, its pod and its Secret after `ttlSecondsAfterFinished`. When arbetern has to end a session itself (a pod that never checked in, a lost pod) it deletes the Job. The token stops working the moment the record says the session has ended.

How a session ended is in its record:

| Reason | Meaning |
|---|---|
| `completed` | An unattended run finished its work. |
| `idle` | Nothing happened for the idle timeout. |
| `lifetime` | It reached the maximum lifetime. |
| `stopped` | It was closed, for example because the thread's first message was deleted. |
| `error` | The pod reported a failure. |
| `interrupted:not_started` | The pod never checked in. |
| `interrupted:pod_lost` | A live pod stopped calling in for three minutes. |
| `interrupted:terminated` | The pod was shut down from outside. |

The `interrupted:` reasons are infrastructure failures. A workflow or project run that ends with one is not counted as a failure of the work.

One replica holds the scheduling lease and sweeps the open sessions every 30 seconds to apply these rules. Any replica can serve any pod.

Unattended sessions use shorter limits: a workflow or dashboard session is idle after 10 minutes and lives at most 90 minutes.

## Limits

| Limit | Setting | Default | What happens at the limit |
|---|---|---|---|
| Sessions open at once | `SESSIONS_MAX_OPEN` | 40 | A new request is refused: "I can't start another session right now". |
| Sessions one person has open | `SESSIONS_MAX_PER_PERSON` | 4 | The same, for that person. Service principals are not counted per person. |
| Wait for the pod to check in | `SESSIONS_START_DEADLINE` | 2m | See the next row. |
| Extra time for a pod that exists | `SESSIONS_START_GRACE` | 8m | Past the start deadline the session is kept only while its pod is pending or running and has not failed, for this much longer. A new node and a first image pull take minutes. After that, or when no pod exists, the session ends as `interrupted:not_started` and the thread is told. |
| Idle time | `SESSIONS_IDLE_TIMEOUT` | 30m | The session ends as `idle`. |
| Lifetime | `SESSIONS_MAX_LIFETIME` | 8h | The session ends as `lifetime` and the thread is told; the next mention there continues in a new session. |
| Model steps in one request | `SESSIONS_MAX_STEPS` | 200 | The request stops with what it has and says it reached its step limit. Reply to continue. |
| Model tokens in one session | `SESSIONS_MAX_TOKENS` | 60,000,000 | Counted across input, output and cached input. At the limit the gateway refuses further model calls: "this session's token budget is spent; start a new session to continue". `0` removes the limit. |

In the server chart these are `sessions.maxOpen`, `sessions.maxPerPerson`, `sessions.startDeadline`, `sessions.startGrace`, `sessions.idleTimeout`, `sessions.maxLifetime`, `sessions.maxSteps` and `sessions.maxTokens`. Empty keeps the default.

The sessions namespace has its own hard caps as a ResourceQuota (`quota` in `helm-sessions`): 20 pods, 16 CPU and 32Gi of memory requested by default. Keep `SESSIONS_MAX_OPEN` and the quota in step: a Job the quota refuses has no pod, and its session ends as `interrupted:not_started`.

## The gateway

The session gateway is a second listener on the arbetern pods (`SESSIONS_GATEWAY_PORT`, default 8081) with its own ClusterIP Service. No Ingress or HTTPRoute routes to it. It is the only thing a session pod can reach besides cluster DNS.

Every request carries the token of one session. The gateway reads that session from the bucket on each request, so a session that has ended, or been asked to close, loses access at once.

| Path | What it serves |
|---|---|
| `/v1/session/checkin`, `/poll`, `/events`, `/ended` | The session's own mailbox: harness in, prompts in, events out. |
| `/anthropic/v1/messages`, `/anthropic/v1/messages/count_tokens`, `/anthropic/v1/models` | The model. arbetern adds `ANTHROPIC_API_KEY`; the pod never holds it. |
| `/mcp` | The integration tools, over MCP. |
| `/git/<owner>/<repo>/...` | Git over smart HTTP to GitHub. arbetern adds its own GitHub credential. |

What a pod can do through it:

- Call the model its harness names.
- List and call the tools its harness lists, as far as the session's ceiling covers them. Each call is checked against the access policy for the person the request runs for, and for the session's opener. See [ACCESS.md](ACCESS.md).
- Clone and fetch the repositories that person may read, and push to the repositories that person may write: a new branch of any name, or an update to a branch its conversation created. The conversation is the thread or direct-message conversation, the console conversation or the workflow, across all of its sessions; a session without one is its own. A branch a push creates becomes the conversation's once GitHub shows it at the pushed commit, before the push is answered.

What the gateway refuses:

- **Anything outside a request in progress.** Tool calls and pushes are refused between requests, so a pod cannot act on its own.
- **Another model.** A model request must name its model exactly once and it must be the harness's model.
- **Model features that reach beyond the conversation.** Server-side tools, remote MCP servers, fallbacks to another model, a faster price tier, stored files, and any request field the gateway does not know. The refusal names what was refused.
- **Too much at once.** One session may have open at most 2 polls, 6 model requests, 4 git requests and 16 tool calls. More gets a 429.
- **A partial confirmation.** A write that needs confirmation is shown to the person whole, with every argument, or it is not asked and does not run. A call that carries arguments its tool does not declare is not asked either.
- **Pushes that are not plain branch updates.** Deleting a ref, pushing a tag, a signed push, or more refs than one push may carry.
- **Pushes to a branch the conversation did not create.** Whoever created it: another conversation, a workflow, a person. A push that names an existing branch as new counts as an update. git prints the refusal and what to do instead: push a new branch and open a pull request into that one. Project sessions follow their work order instead: they push only its branch.
- **Requests that look like a browser.** Anything with an `Origin`, `Sec-Fetch-Site` or `Cookie` header.
- **A spent budget.** Model calls once the session's token limit is reached.

A tool call runs for at most its tool's own timeout (60 seconds unless the tool says otherwise, never more than 15 minutes). A confirmation waits up to 10 minutes.

## The session image

[runner/Dockerfile](../runner/Dockerfile) builds the image a session pod runs. Build it from the repository root:

```sh
docker buildx build -f runner/Dockerfile --platform linux/arm64,linux/amd64 \
  -t registry.example.com/arbetern/session:1.0.0 --push .
```

It contains:

- `arbetern-session`, the supervisor (`cmd/arbetern-session`), as the entrypoint. It speaks to the gateway, drives opencode and reports events.
- `opencode`, at the version and checksum pinned in the Dockerfile (`OPENCODE_VERSION` and the two integrity arguments). To move to another version, change all of them together.
- `git`, `ripgrep` and CA certificates on Debian slim. `EXTRA_APT_PACKAGES` adds more packages at build time, for example a language toolchain your repositories need.

It runs as uid and gid 10001 on a read-only root filesystem. Writable space is the volumes of the Job template only: `/home/runner`, `/tmp`, `/etc/opencode` and, in a code session, `/workspace`.

The chart admits the image by digest only. After pushing, take the digest (`docker buildx imagetools inspect registry.example.com/arbetern/session:1.0.0`) and set it as `image.digest` of `helm-sessions`. The sessions namespace admits no pull Secret, so the nodes themselves must be able to pull the image.

## The helm-sessions chart

`helm-sessions` creates the fence session pods run inside. Install it before the server, into the server's namespace, not into the namespace it creates:

```sh
helm upgrade --install arbetern-sessions ./helm-sessions --namespace arbetern -f sessions.values.yaml
```

```yaml
# sessions.values.yaml
namespace: arbetern-sessions          # created by this chart
orchestrator:
  namespace: arbetern                 # where the server runs
  serviceAccount: arbetern            # the server's service account
  podSelector:
    app.kubernetes.io/name: arbetern
  gatewayPort: 8081
image:
  repository: registry.example.com/arbetern/session
  digest: sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
```

What it installs:

- **The namespace**, with the `restricted` Pod Security Standard enforced, and a **ResourceQuota** (`quota`).
- **Admission rules** (ValidatingAdmissionPolicy; the chart refuses to render on a cluster without it). In the sessions namespace:
  - only the server's service account may create Jobs, and only Jobs named `arbetern-session-...` that run exactly one container with exactly the pinned image, the session ServiceAccount, no service account token, no host namespaces, no init or ephemeral containers, no privilege escalation, only `emptyDir` volumes and the Secret named after the Job, and no Secret read through the environment;
  - a Job's pod template cannot be changed afterwards;
  - only the server's service account may write Secrets, and only ones named after and owned by a session Job;
  - only the cluster's Job controller may create pods (`jobControllerUser`; clusters whose controller manager does not use per-controller service accounts need `system:kube-controller-manager`).
- **NetworkPolicies**: everything denied by default; egress allowed to cluster DNS and to the gateway port of the server's pods. `egress.extraCIDRs` adds TCP 443 destinations, such as a package mirror. Nothing may connect to a session pod.
- **RBAC**: a Role in the sessions namespace that lets the server create, read and delete Jobs, create Secrets, and read pods and events.
- **Job templates**: a ConfigMap in the server's namespace, named `<release name>-job-templates`, with `light.json` and `code.json`. The server mounts it and fills in the Job name, the deadline, the gateway address and the token Secret for each session.

`sizes.light` and `sizes.code` set the resources of the two pod sizes. `nodeSelector`, `tolerations` and `affinity` place session pods; a non-empty `nodeSelector` is also enforced by admission.

## How the server chart fits

The two releases must agree on five values. The server chart's NOTES print them after an install:

| Server chart (`helm/`) | `helm-sessions` |
|---|---|
| `sessions.namespace` | `namespace` |
| the release namespace | `orchestrator.namespace` |
| `serviceAccount.name` | `orchestrator.serviceAccount` |
| `sessions.gateway.port` | `orchestrator.gatewayPort` |
| `sessions.jobTemplates.configMap` | `<helm-sessions release name>-job-templates` |

Also:

- `orchestrator.podSelector` must match the server's pods, and `sessions.podSelector` of the server chart must match the labels of session pods (the default does).
- The server's NetworkPolicy admits the gateway port only from session pods in the sessions namespace, and the console port only from `networkPolicy.consoleFrom`, or from the bundled oauth2-proxy when that is empty. With neither, the console port admits every source. It needs a CNI that enforces NetworkPolicy.
- The server pods stay in `ContainerCreating` until the Job-templates ConfigMap exists.
- A different service account name or namespace on either side makes every session fail to start, because admission accepts Jobs from exactly one account.

## Reading a session in the console

**Sessions** lists the sessions open now and, per UTC day, the ones that ended. You see your own; a `state_viewer` sees everyone's.

A session's page shows:

- **Pod**: the state, the end reason, and the detail the cluster gave when something went wrong.
- **Runner**: the Job name. Empty means no Job was created.
- **Opened by**, **Speaking now** or **Last spoke**, and where the session comes from (a thread, a workflow, a project).
- **Turns** and the step limit, and **Model use**: calls and tokens in, out and cached.
- **May reach** (the ceiling) and **Has used** (the integrations it actually called).
- **The harness**: whether the planner or the default produced it, the model, the pod size, the brief, the tools and skills offered, the context and the full instructions. Notes say why something was left out, for example a planner that did not answer in time.
- **The transcript**: every turn with its text and tool calls, and any confirmation waiting for an answer.

The opener, or the person a request runs for, can stop a running request from here.

## When a session does not start

Work from the outside in.

1. **What the person saw.** "I can't start another session right now" is a limit (`SESSIONS_MAX_OPEN` or `SESSIONS_MAX_PER_PERSON`). "I couldn't start a session for this" followed by a detail is a start failure; the detail is the cluster's own message with addresses removed.
2. **The session's page.** `Runner` empty: the Job was never created. Look at the detail and at the server log.
3. **The server log.**

   ```sh
   kubectl --namespace arbetern logs deployment/arbetern | grep -E '\[sessions\]|\[gateway\]'
   ```

   `[gateway] ... session arb_... checked in` means the pod reached the gateway. No such line for a session means the pod never got that far.
4. **Is the server allowed to create Jobs?**

   ```sh
   kubectl auth can-i create jobs.batch --namespace arbetern-sessions \
     --as system:serviceaccount:arbetern:arbetern
   ```

   `no` means the `helm-sessions` RBAC names a different service account or namespace.
5. **Did admission refuse the Job?** The refusal text is in the session's detail and names the rule, for example "session Jobs must run exactly one container, with the image ...". The usual cause is that the server and `helm-sessions` disagree about the service account or its namespace.
6. **Is there a Job without a pod?**

   ```sh
   kubectl --namespace arbetern-sessions get jobs,pods
   kubectl --namespace arbetern-sessions describe job arbetern-session-<id>
   kubectl --namespace arbetern-sessions get events --sort-by=.lastTimestamp
   ```

   `exceeded quota` is the ResourceQuota. `forbidden: pods in this namespace are created only by the Job controller` means `jobControllerUser` does not match your cluster.
7. **Is the pod pending?** `ImagePullBackOff`: the nodes cannot pull the session image, or the digest is wrong. `Pending` with no node: nothing fits the size's requests, or the `nodeSelector` matches no node. A pending pod keeps its session for the start deadline plus the start grace.
8. **Is the pod running but not checked in?**

   ```sh
   kubectl --namespace arbetern-sessions logs job/arbetern-session-<id>
   ```

   `ARBETERN_GATEWAY_URL is not set` or a connection error means the pod cannot reach the gateway: check `sessions.gateway.url`, the egress NetworkPolicy's `orchestrator.podSelector` and `gatewayPort`, and the server's NetworkPolicy. An `unauthorized` answer means the session had already ended when the pod arrived.
9. **Does the pod wait at check-in?** It is held while the harness is compiled, at most the plan timeout plus 15 seconds. A planner that is down costs nothing here; a planner that is slow costs up to `PLANNER_PLAN_TIMEOUT`.

Finished Jobs are removed after `ttlSecondsAfterFinished` (300 seconds), so look soon after the failure or raise that value while you debug.
