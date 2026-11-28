# Moving an agent-era deployment to sessions

This is the runbook for switching an existing deployment, one that ran named agents with slash commands, to the current model: one bot, per-person access, a session pod per request. It is a single window. Plan for about an hour in which the bot does not answer.

It is the only document that describes how things used to be.

## What changes

| Before | Now |
|---|---|
| Named agents, each with its own slash command, prompts and integration list | One bot that is mentioned. No slash commands. |
| An agent's `allowed_teams` decided who could use it | The access policy grants each integration per person. See [ACCESS.md](ACCESS.md). |
| Per-agent credentials | One credential per integration; the policy decides who may use it. |
| The request ran in a tool loop inside the server | The request runs as a session pod. See [SESSIONS.md](SESSIONS.md). |
| A model router sidecar and a compression sidecar in the server pod | A planner as its own release ([PLANNER.md](PLANNER.md)). No compression sidecar. |
| Slack reached the server at a request URL, signed with a signing secret | Socket Mode. No inbound route from Slack. |
| Web chat per agent | The composer on the console's Sessions page. |
| Workflows and dashboards belonged to an agent | They carry that name as a free-form label and run as a service principal (`run_as`, by default the label). |
| Projects ran on their own runner and namespace | Projects run as sessions of a service principal (`run_as`, by default `projects`). |
| One chart | Three charts: `helm-sessions`, `helm-planner` (optional), `helm`. |

## What is lost

Read this before you start. `-apply` does not ask again.

- **Slash commands** stop working when the old release stops and do not come back.
- **Memory beyond the limits.** What a person asked each agent is merged into one document per person, newest turns first, within the store's limits. Older turns over the limits are dropped. The per-agent memory documents are then deleted. The dry run prints how many turns would be dropped.
- **Shared memory.** An agent that shared memory between its users no longer does. Memory is per person.
- **Open threads.** The stored thread sessions of the old chat loop are deleted. A thread that was in progress has to be started again with a mention; the new session reads the thread so far.
- **Web chat allow-lists.** An agent's `allowed_emails` only gated its web chat and is not carried into the policy. The dry run reports each one so you can add `email:` or `domain:` subjects by hand.
- **Web chat transcripts** are kept unless you pass `-drop-chats`. Nothing reads them any more.
- **Project work in flight.** Tasks and follow-up rounds the old runner was still working are put back in the queue without counting the attempt, and start again as sessions.
- **Scheduled runs during the window** do not happen. A workflow whose last expected run was missed fires once when the new server holds the scheduling lease.

## Before the window

1. **Build and push the two images** from the new code: the server ([Dockerfile](../Dockerfile)) and the session image ([runner/Dockerfile](../runner/Dockerfile)). Note the session image's digest.

2. **Check the cluster.** `helm-sessions` needs ValidatingAdmissionPolicy (`admissionregistration.k8s.io/v1`) and a CNI that enforces NetworkPolicy. The nodes must be able to pull the session image without a pull Secret.

3. **Write the new values file.** Start from [deploy.example.values.yaml](../deploy.example.values.yaml). Old values do not carry over silently: the render fails on each removed value and names its replacement.

   | Old value | Now |
   |---|---|
   | `headroom`, `modelRouter` | Removed. The planner is `helm-planner`, configured under `planner`. |
   | `customConfigs`, `customCredentials` | Removed. Access is granted in the policy; `access.admins` may edit it. |
   | `mcp.adminTeams` / `adminEmails`, `backendView.teams` / `emails`, `projects.adminTeams` / `adminEmails` | The roles `connector_admin`, `state_viewer` and `project_admin` in the policy. |
   | `projects.sessions`, `projects.gateway`, `projects.networkPolicy` | `sessions` and the `helm-sessions` chart. Only `projects.enabled` remains. |
   | `env.GENERAL_MODEL`, `CODE_MODEL`, `LIGHT_MODEL`, `HEAVY_MODEL` | `models.general`, `models.code`, `models.fast`, `models.heavy` |
   | `env.THREAD_SESSION_TTL`, `env.MAX_TOOL_ROUNDS` | `sessions.idleTimeout`, `sessions.maxSteps` |
   | `env.TRUSTED_PROXY_CIDRS` | `console.trustedProxyCIDRs`, required as soon as the console is exposed |
   | `env.SLACK_SIGNING_SECRET`, `secretValues.slack-signing-secret` | Removed. Add `secretValues.slack-app-token`. |
   | `env.AZURE_OPEN_AI_ENDPOINT`, `AZURE_API_KEY`, `CHAT_RETENTION`, `AGENTS_DIR`, `AGENT_CREDENTIALS_DIR`, `CUSTOM_CONFIG_DIR`, `MODEL_ROUTER_*`, `HEADROOM_*`, `MCP_ADMIN_*`, `BACKEND_VIEW_*`, `PROJECTS_*` | Removed. |
   | `oauth2-proxy.config.configFile` with `upstreams`, `set_xauthrequest`, `provider`, `client_id`, ... | Those options moved to `oauth2-proxy.alphaConfig.configData`, which the chart ships. Keep only your `email_domains` in `configFile`. |

   New and required: `secretValues.anthropic-api-key`, `secretValues.slack-app-token`, `access.admins`, `sessions.*`, and `console.trustedProxyCIDRs` when the console is exposed.

   Check that it renders before the window:

   ```sh
   helm dependency build ./helm
   helm template arbetern ./helm --namespace arbetern -f deploy.local.values.yaml > /dev/null
   ```

4. **Describe the old deployment** in a JSON file for the migration command. The format is in [cmd/arbetern-migrate/example.json](../cmd/arbetern-migrate/example.json); unknown fields are rejected.

   ```json
   {
     "agents": [
       { "id": "alpha", "allowed_teams": ["S0123456789"], "allowed_emails": ["example.com"], "shared_memory": false },
       { "id": "beta",  "allowed_teams": [],              "allowed_emails": [],              "shared_memory": true }
     ],
     "restricted_integrations": { "datadog": ["alpha"], "salesforce": ["beta"] },
     "open_integrations": ["github", "slack", "atlassian"],
     "unattended_integrations": ["web"],
     "project_admins":   { "teams": ["S0123456789"], "emails": ["admin@example.com"] },
     "connector_admins": { "teams": [],              "emails": ["admin@example.com"] },
     "state_viewers":    { "teams": [],              "emails": ["example.com"] },
     "confirm": ["open_pull_request", "post_slack_message"]
   }
   ```

   | Field | Take it from |
   |---|---|
   | `agents[].id` | Every agent the old deployment had. The id becomes the label of its workflows and dashboards and the service principal its scheduled work runs as. `projects` is not allowed as an id. |
   | `agents[].allowed_teams` | The agent's Slack user group ids. Empty means every workspace member could use it. |
   | `agents[].allowed_emails` | The agent's web chat list. Reported, not carried over. |
   | `agents[].shared_memory` | Whether the agent shared memory between its users. Reported only. |
   | `restricted_integrations` | Integration id to the agents that had it. The people of those agents may read and write it. |
   | `open_integrations` | Integrations every agent had. Everyone who could use any agent may read and write them. |
   | `unattended_integrations` | Integrations only the agents' scheduled runs keep. No person is granted them. |
   | `project_admins`, `connector_admins`, `state_viewers` | The old admin lists: `projects.adminTeams` / `adminEmails`, `mcp.adminTeams` / `adminEmails`, `backendView.teams` / `emails`. An entry under `emails` without an `@` is a domain. |
   | `confirm` | Tool names a person should confirm in Slack before they run. Use the current tool names. |

   Integration ids are the ones in [ACCESS.md](ACCESS.md#integration-ids).

5. **Take a copy of the state.** The migration deletes objects. Either have versioning on the bucket, or copy the prefix:

   ```sh
   aws s3 sync s3://acme-arbetern-state/prod s3://acme-arbetern-backup/prod-before-sessions
   ```

6. **Prepare the Slack app changes** (step 6 below) so they take a few minutes in the window. You need rights to edit the app.

## The switch-over

### 1. Stop the old release

The migration must run with no server writing to the bucket.

```sh
kubectl --namespace arbetern scale deployment/arbetern --replicas=0
kubectl --namespace arbetern get pods        # wait until none is left
```

From here the bot does not answer.

### 2. Dry run

`arbetern-migrate` reads `S3_BACKEND_ARN` (and `S3_VECTORS_INDEX_ARN`, when the server runs with a vector index) exactly as the server does. Without `-apply` it opens the state read-only and writes nothing.

From a checkout, with AWS credentials that may read and write the state prefix:

```sh
export S3_BACKEND_ARN=arn:aws:s3:::acme-arbetern-state/prod
# export S3_VECTORS_INDEX_ARN=arn:aws:s3vectors:us-east-1:123456789012:bucket/acme-arbetern-vectors/index/memory
go run ./cmd/arbetern-migrate -from old-deployment.json
```

Or in the cluster, with the server image, which ships the command as `/app/arbetern-migrate`, and the service account that reaches the bucket:

```sh
kubectl --namespace arbetern create configmap arbetern-migrate-input --from-file=old-deployment.json
kubectl --namespace arbetern apply -f - <<'EOF'
apiVersion: batch/v1
kind: Job
metadata:
  name: arbetern-migrate-dry-run
spec:
  backoffLimit: 0
  template:
    spec:
      restartPolicy: Never
      serviceAccountName: arbetern
      containers:
        - name: migrate
          image: registry.example.com/arbetern/server:1.0.0
          command: ["/app/arbetern-migrate", "-from", "/input/old-deployment.json"]
          env:
            - name: S3_BACKEND_ARN
              value: arn:aws:s3:::acme-arbetern-state/prod
          volumeMounts:
            - name: input
              mountPath: /input
      volumes:
        - name: input
          configMap:
            name: arbetern-migrate-input
EOF
kubectl --namespace arbetern logs --follow job/arbetern-migrate-dry-run
```

The output has six steps and a summary:

| Step | What it would do |
|---|---|
| 1. Access policy | Build the first policy from the input file and print it whole. A policy that is already stored is never changed. |
| 2. Skills | Give each stored skill that was aimed at agents the audience those agents had. |
| 3. MCP connectors | Add each connector to the policy of step 1 as the integration `mcp:<id>`, for the people and services of the agents it was limited to. |
| 4. Memory | Merge each person's per-agent documents into one; report the turns kept and dropped. |
| 5. Leftovers | Delete the old chat loop's thread sessions under `sessions/`, the project session bindings under `project-sessions/` and the in-flight entries under `journal/`, so nothing the old runtime was doing is started again; with `-drop-chats`, the web chat transcripts under `chat/`. |
| 6. Projects | Requeue tasks and follow-up rounds that were in flight. |

Read all of it:

- **The printed policy.** This is what everyone will be allowed. The policy is never wider than the old Slack rules were. It gets one service principal per agent, reaching what that agent reached, plus `projects`, which may read everything any agent could and write `github` and `atlassian`. Each agent's teams become its service's `trigger` list: the people who could manage that agent's workflows and dashboards can still start their runs from the console, and changing them now takes the `automation_admin` role. The migrated policy gives that role to nobody but the access admins: add it under `roles` for whoever should keep managing them.
- **Lines starting with `note:`** say what was left out and why: a team entry that is not a Slack group id, an email list that is not carried over, an agent that was open to everyone and stays so.
- **Lines starting with `by hand:`** need a person after the migration, for example a skill whose agents were open to nobody known. The summary counts them.
- **`ACCESS_ADMINS` is not part of the policy.** Set `access.admins` in the values file, or nobody can edit what the migration installs.

Fix the input file and run the dry run again until the policy is the one you want.

### 3. Apply

The same command with `-apply` (and `-drop-chats` if you want the old web chat transcripts gone):

```sh
go run ./cmd/arbetern-migrate -from old-deployment.json -apply
```

In the cluster, run the Job again under another name with `"-apply"` added to `command`.

It finishes with `N change(s) made.` and writes one entry to the audit log. A step that fails is marked `FAILED` and the command exits non-zero; every step can be repeated, so fix the cause and run `-apply` again. A second `-apply` on a migrated state reports `Nothing to change: the state is already migrated.`

After this point the per-agent memory documents and the old thread sessions are gone, and a person's turns beyond the memory limits with them. Going back means restoring the copy from before the window.

If a policy was already stored, step 1 leaves it alone and step 3 prints the connector rules it lacks. Add those in the console afterwards.

### 4. Install the three charts

```sh
# Sessions: the fenced namespace and the Job templates.
helm upgrade --install arbetern-sessions ./helm-sessions --namespace arbetern -f sessions.values.yaml

# Planner (optional).
helm upgrade --install arbetern-planner ./helm-planner --namespace arbetern

# Server: upgrades the old release in place.
helm upgrade --install arbetern ./helm --namespace arbetern -f deploy.local.values.yaml
kubectl --namespace arbetern rollout status deployment/arbetern
```

`sessions.values.yaml` is described in [SESSIONS.md](SESSIONS.md#the-helm-sessions-chart). If the old release created a separate namespace for project sessions (`projects.sessions.namespace`), that namespace belongs to the old release until the server upgrade deletes it. Give `helm-sessions` a different `namespace`.

### 5. Clean up the migration Job

```sh
kubectl --namespace arbetern delete job arbetern-migrate-dry-run arbetern-migrate-apply --ignore-not-found
kubectl --namespace arbetern delete configmap arbetern-migrate-input
```

### 6. Reconfigure the Slack app

Keep the existing app and its bot token; change how it connects. [SLACK_BOT.md](SLACK_BOT.md) has every setting.

1. Turn **Socket Mode** on.
2. Create an **app-level token** with `connections:write`. This is the new `slack-app-token`; it must be in the Secret before the server starts (step 4), so create it during preparation.
3. Add the bot scopes that are new: `app_mentions:read`, `reactions:write`, `groups:history`, `im:history`, `mpim:history`, and `channels:read`, `groups:read`, `users:read.email`, `usergroups:read` if they were not there.
4. Subscribe to the bot events `app_mention`, `message.channels`, `message.groups`, `message.im` and, optionally, `message.mpim`.
5. Turn **Interactivity** on.
6. Enable the **Messages tab** of App Home for direct messages.
7. Delete every **slash command** and any **request URL**.
8. **Reinstall** the app to the workspace so the new scopes take effect.

If each agent had its own Slack app, keep one, make it the bot, and remove the others from the workspace once you are satisfied.

### 7. Check

```sh
kubectl --namespace arbetern logs deployment/arbetern \
  | grep -E 'session gateway listening|listener connected|Identity headers|policy version|ACCESS_ADMINS'
kubectl --namespace arbetern get configmap arbetern-sessions-job-templates
kubectl auth can-i create jobs.batch --namespace arbetern-sessions --as system:serviceaccount:arbetern:arbetern
helm test arbetern --namespace arbetern
```

Then, in this order:

1. The log shows `[access] policy version 1 loaded`, `[slack] listener connected`, `session gateway listening on :8081` and `Identity headers trusted only from ...`. No warning about `ACCESS_ADMINS`.
2. Sign in to the console as an access admin. **Admin → Access policy** shows the migrated policy. **Integrations** shows every Slack scope as granted.
3. Mention the bot in a channel. A Job named `arbetern-session-...` appears in the sessions namespace and the answer arrives in the thread. The session's page in the console shows the harness and the transcript.
4. As someone who was in a restricted agent's team, ask for something from that integration; as someone who was not, ask the same and confirm it is refused.
5. Trigger a tool from the `confirm` list and check the Approve and Deny buttons.
6. Run one workflow by hand from the console. Its session runs as the service principal named after its label. A run that fails with `no service principal "<name>" in the access policy` means the label was not an agent in the input file: add the service to the policy.
7. If projects are enabled, check that requeued tasks start as sessions.
8. Deal with every `by hand:` line of the migration output.

## Afterwards: GitOps descriptors in one directory

This step is optional. The GitOps repository keeps working as it is, since label directories are still read ([GITOPS.md](GITOPS.md#label-directories)).

Descriptors may be moved out of their label directories into the base path, so that all the workflows, or all the dashboards, sit in one directory. A moved file must keep its `label`, or the legacy `agent` field that descriptors written for agents carry, with the name of the directory it leaves: the label and the `id` decide which stored workflow or dashboard a file is, so the item keeps its run history and enabled state and nothing is pruned. Move each prompt file with its descriptor, and update any repository path written inside a prompt that points at a moved file ([GITOPS.md](GITOPS.md#moving-files)).

Merge that change only after the new release runs. The previous release reads label directories only, so with `prune` on it would delete every item whose file moved. For the same reason, move the files back before rolling back.

## Rolling back

Before `-apply`, nothing has changed in the bucket: scale the old Deployment back up and the old deployment is as it was.

After `-apply` there is no reverse migration.

1. Uninstall or scale down the new server, so nothing writes to the bucket.
2. Restore the state prefix from the copy taken before the window (or from object versions).
3. Deploy the old chart and image with the old values file.
4. In the Slack app: turn Socket Mode off, restore the request URLs and the slash commands, and reinstall if scopes were removed.
5. Uninstall `helm-sessions` and `helm-planner`.

Whether the old server tolerates a migrated bucket without the restore has not been tested; do the restore.
