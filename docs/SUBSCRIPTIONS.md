# Subscriptions

A person can connect their own plan at an AI provider, and their sessions then run on it instead of the deployment's model provider. Claude is the only provider for now. When a limit of the plan is reached, the same sessions go on with the standard API key by themselves.

In this guide, *the standard API key* is the credential the deployment calls models with: `ANTHROPIC_API_KEY`, or the Databricks service principal ([CONFIGURATION.md](CONFIGURATION.md#models)).

![The Subscriptions page, with the limits and the usage of a connected plan](../assets/design-subscriptions.png)

## Read this before you turn it on

Subscriptions are off by default, because the provider's terms may not allow them.

For Claude they do not. Anthropic's page on [legal and compliance](https://code.claude.com/docs/en/legal-and-compliance) says that signing in with a Claude plan is meant for Claude Code and Anthropic's other apps, that developers may not collect, store or intermediate the tokens of such a sign-in, and that they may not send requests through the plans of their users. It also says that Anthropic may enforce this without prior notice. A person who connects a plan therefore risks that plan and their account, and the organization that runs arbetern offers something its own agreement with Anthropic may forbid.

The console says so on the page and again in the form, before anyone connects a token. Whether to offer it is the decision of whoever runs the deployment. The alternative that Anthropic names for software like arbetern is an API key.

There is a second side to it. What a session reads, the organization's data included, goes to the provider on the terms of the person's plan and not on those of the deployment's agreement. The two can differ in how long data is kept and what it may be used for.

## Connect a plan

1. Run `claude setup-token` in a terminal on your own computer. It opens a browser, where you sign in to your plan, and prints a token that starts with `sk-ant-oat` and works for a year.
2. In the console, open **Subscriptions**, press **Connect a subscription**, pick the provider and paste the token.
3. The page says **Being set up** while the pod starts and makes one small call to check the token. After about a minute it says **Connected**, and from then on your sessions use it.

**Replace token** puts a new token in place of the old one and keeps the usage shown on the page. **Disconnect** deletes the pod, the token and the usage. Neither makes the token useless elsewhere: revoke it in your account at the provider for that.

A person has one subscription at each provider, and a token that somebody else has connected is refused.

## What runs on it

Model calls made for you, and for nobody else:

- Every turn that runs for you, in a Slack thread, a direct message or the console. In a session that several people share, each turn runs on the plan of the person who asked, and on the standard API key when that person has none.
- Workflows, dashboards and projects run as service principals and always use the standard API key, also when you set them up or start them. So does a session an API key opens.
- A session that has read a [sensitive integration](SENSITIVE.md) uses the standard API key from then on, because its conversation holds data that should not leave the deployment's own agreement. So does every later session of the same Slack thread, which is shown the earlier answers, and a session that was shown the work of such a one.
- Only the models of the plan's provider, and of Claude all but Fable: where a plan does not include Fable, Claude Code bills it to the person's paid credits without asking. While your subscription can take calls, the automatic choice of a model for a new session treats those models as free of charge and so prefers them. A model you pick yourself is used as picked.

A session keeps its model for life, and only the way to that model changes. One that starts on a plan and ends on the standard API key is the same conversation throughout.

## When the standard API key takes over

A call that the plan does not answer goes to the standard API key at once, within the same turn. Nobody has to do anything, and the session does not notice. How long arbetern then leaves the plan alone depends on the reason:

| Reason | How long | What the page says |
|---|---|---|
| A limit of the plan is reached | Until the time the provider names | **Limit reached**, and until when |
| The provider goes on at extra cost, on a plan with paid extra usage turned on | The same. The first answer that the provider reports as paid is the last one, next to those that were under way with it | **Limit reached** |
| The provider refuses the token | An hour, then the next call tries again. A token that is refused at its first check is not tried again | **Token refused** |
| The plan does not include the model, or the limit of that one model is reached | Until the time the provider names, or else for 30 minutes, and for a day where the model was answered at extra cost. For that model only | **Models left out** |
| The conversation cannot be put to Claude Code as it is, or the provider does not accept it | 10 minutes, for that session only | The last problem |
| The pod is not ready, or the provider is overloaded | A minute | **Not running**, or the last problem |

An answer that breaks off halfway cannot be taken over, because the session has read part of it. The session's engine then repeats the call, and the repeated one goes to the standard API key.

## The usage monitor

**Subscriptions** shows the figures of your own plans:

- **Plan limits** are what the provider reported with its last answer: how much of the 5-hour and the weekly limit is used, and when each one resets. They count everything done with the plan, also outside arbetern.
- **Usage** is what your sessions took, for each of the last 30 UTC days: model calls, tokens read, tokens read from the provider's cache and tokens written. **Fell back** counts the calls the standard API key took over.

Administrators see everyone's on **All subscriptions**, in the Admin part of the menu: who connected a plan, its state, its limits and its usage. The page takes the `state_viewer` role, like **Stored state**, and never shows a token.

![All subscriptions, with the state, the limits and the usage of each](../assets/design-all-subscriptions.png)

These figures are on these two pages only. Calls on a plan cost the deployment nothing, so **Usage** in the menu, which adds up what the deployment pays for, leaves them out. Their tokens do count toward the limit a single session has (`SESSIONS_MAX_TOKENS`).

## How it works

Each subscription is an always-on pod that runs [Claude Code](https://code.claude.com/docs), unmodified and as Anthropic publishes it. arbetern never calls the provider's API with the token itself.

**The pod.** Connecting a token creates a Deployment with one replica and a Secret with the token, which the Deployment owns, so both go together. When the pod starts, [`setup.sh`](../subscriptions/claude/setup.sh) signs Claude Code in with the token and answers in advance what a first start would ask a person: the onboarding, whether the folder is trusted, updates. Then the pod waits.

**A model call.** The session gateway checks a call as it always does. If the person has a subscription that can take it, the gateway runs [`ask.sh`](../subscriptions/claude/ask.sh) in their pod through the `exec` endpoint of the Kubernetes API, which is what `kubectl exec` uses. There is no terminal and nothing to answer: Claude Code runs with `--print`, reads the conversation from a file and streams its answer back, which the gateway hands to the session in the form of the Messages API. The model gets the session's own instructions, tools and conversation, with these differences:

- arbetern adds a line that explains the prefix the tools have there.
- Claude Code adds a line that says what it is, "Continue from where you left off." after the result of a tool, and a note at the end with the date, its folder and how to handle downloads.
- Where Claude wrote between two tool calls of one answer, the text comes before both calls.
- A very large picture in the last message is made smaller.

**Nothing runs in that pod but the model call.** Claude Code gets the session's tools as a list, not as something it can run: when the model asks for one, the run ends there and the session runs the tool in its own pod, with the checks it always has. Claude Code has no tools of its own either, and cannot read files, not even when a message contains `@/some/path`.

**Claude's thinking stays where it was made.** Anthropic's API takes a [thinking block](https://platform.claude.com/docs/en/build-with-claude/preserved-thinking) back only in the account and the exact conversation it was made in, and refuses a request that holds another. arbetern therefore sends no earlier thinking to the plan and keeps the plan's own out of the session, so a session can move between the plan and the standard API key at any step. The price is that on a plan Claude sees what it wrote and did in earlier steps but not what it thought, and may spend more output tokens on working something out again.

**What is kept where.**

| What | Where |
|---|---|
| The token | In the pod's Secret only. It is in no log, no answer of the API, no command line and not in the state bucket. arbetern's service account may write such Secrets but not read them; what it can do is run commands in the pod, which has the token |
| The conversation | In the pod's memory while a call runs, and deleted with it. The arguments of a command, which a cluster may write to its audit log, name only the model, the effort and the longest answer |
| The state of the subscription | `subscriptions/<person>.<provider>.json` in the [state bucket](STATE.md): whose it is, its pod, a SHA-256 of the token that tells whether somebody else has connected it, its limits and its usage by day |

**The fence.** A subscription's pod accepts no connections and reaches only the cluster's DNS and the provider's published addresses on port 443. `helm-sessions` also installs admission rules, because the permission to run commands in pods is a wide one: arbetern may run commands only in these pods, and nobody else may run any in them. It may create only pods of this one shape, from the image you name.

**The leader looks after the pods** every 15 seconds. It checks new tokens, brings pods to a changed template or image within a few minutes, and removes a pod that no subscription uses. An answer in progress is finished before its pod is replaced.

## Turn it on

You need the `helm-sessions` chart in a cluster with ValidatingAdmissionPolicy (Kubernetes 1.30 or later) and a network plugin that enforces NetworkPolicy ([SESSIONS.md](SESSIONS.md#network-policy-enforcement)).

1. Build the image and push it to your registry. It holds Claude Code and nothing of arbetern:

   ```sh
   docker buildx build -f subscriptions/claude/Dockerfile --platform linux/arm64,linux/amd64 \
     --tag registry.example.com/arbetern/subscription-claude:1 --push .
   ```

2. Turn it on in the values of `helm-sessions`, and upgrade that release first:

   ```yaml
   subscriptions:
     enabled: true
     claude:
       image:
         repository: registry.example.com/arbetern/subscription-claude
         digest: sha256:<64 hex characters>
   ```

3. Turn it on in the values of the server, and upgrade it. The server stops at startup, with the reason in its log, when `helm-sessions` does not have the pod template yet.

   ```yaml
   subscriptions:
     enabled: true
   ```

**Subscriptions** then appears in the menu of everybody who may use arbetern, and **All subscriptions** in that of administrators.

| Variable | What it does | Default | Chart value |
|---|---|---|---|
| `SUBSCRIPTIONS_ENABLED` | Lets people connect subscriptions. | `false` | `subscriptions.enabled` |
| `SUBSCRIPTIONS_MAX` | How many may be connected at once, across everyone. | `25` | `subscriptions.max` |
| `SUBSCRIPTIONS_NAMESPACE` | Where their pods run. | none | the release's namespace |
| `SUBSCRIPTIONS_TEMPLATES` | The folder with the pod template of each provider. | none | set by the chart |

A pod requests a tenth of a CPU and 256 MiB of memory all the time, and may use up to 2 GiB while calls run (`subscriptions.claude.resources`). Each call is a process that holds about 35 MiB, and up to 120 MiB with a very long conversation, next to 115 MiB of program that all calls share.

Turning it off again hides the page and sends every call to the standard API key. The pods that exist stay, because nothing looks after them any more. Remove them with their tokens:

```sh
kubectl --namespace arbetern delete deployments --selector app.kubernetes.io/name=arbetern-subscription
```

## Look after it

- **A newer Claude Code.** Change the version and the two checksums in [`subscriptions/claude/Dockerfile`](../subscriptions/claude/Dockerfile), build, and set the new digest: every pod is replaced by itself. `ask.sh` hands the conversation over as a Claude Code transcript, whose form Anthropic does not document and may change between versions, so try a new version with a real conversation before you ship it. If a version cannot read it, calls go to the standard API key and the page shows the problem.
- **An image by tag.** A pod keeps the image it started with. Set `subscriptions.claude.image.pullPolicy: Always`, and after pushing to the same tag restart the pods: `kubectl --namespace arbetern rollout restart deployments --selector app.kubernetes.io/name=arbetern-subscription`.
- **Remove somebody's subscription**, for example when they leave: press **Remove** on **All subscriptions**, which takes the `access_admin` role. The pod, the token and the usage are deleted, and the audit log says who did it. The person can connect a token again, unless they may no longer use arbetern.
- **A pod that was deleted with `kubectl`** takes its token with it. The person's page then says **Removed**, and the subscription no longer counts toward `SUBSCRIPTIONS_MAX`.
- **The log.** The server logs each connection, each reached limit and each call that fell back, with the reason, under `component` `subscriptions`. It never logs a token or a word of a conversation. The [audit log](ACCESS.md#audit-log) has an entry when a subscription is connected or disconnected.
- **Exit codes of `ask.sh`**, which the log names when a call fails before Claude Code starts: 65, the call did not arrive whole; 70, the pod has no room for it; 77, the token cannot be read.

## Add a provider

A provider is a Go type that implements [`subscriptions.Provider`](../subscriptions/provider.go): what people are told about it, what a token looks like, the command its pod starts with, how a model call is put to its command line and how the output is read. [`subscriptions/claude`](../subscriptions/claude) is the one to copy from. It also needs an image, a block under `subscriptions` in the values of `helm-sessions` with its name in `subscriptions.providers` of `_helpers.tpl`, and a place in `openSubscriptions` ([`orchestrator/subscriptions.go`](../orchestrator/subscriptions.go)). The registry, the fallback, the monitor and the console page need no change.
