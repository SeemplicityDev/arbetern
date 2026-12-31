# GitHub App Setup Guide

## Overview

arbetern authenticates to GitHub as a **GitHub App** by default. Everything it
does on GitHub then carries the App's own bot account, for example
`arbetern[bot]`: the pull requests it opens, its comments and review replies,
branch updates, auto-merge, and the commits of [project](PROJECTS.md) sessions.
No person's or shared machine user's account is involved, the App reaches only
the repositories it is installed on, and its tokens expire after an hour.
arbetern renews them itself.

## Access

The integration id is `github`. A person reaches the read tools, and their
sessions may clone and fetch, when the access policy lists them under
`integrations.github.read`; the tools that change something, and pushing, need
`integrations.github.write`. A service principal needs `github` in its own
`read` or `write` list. A session pushes and commits only to branches its own
conversation created; work meant for any other branch goes to a new branch
with a pull request into it (project sessions keep to their work order's
branches). `rerun_workflow`, `close_pull_request` and `delete_branch` ask the
person to confirm first. See [ACCESS.md](ACCESS.md).

The App's installation is the outer bound: nobody reaches a repository the App
is not installed on, whatever the policy says.

---

## Step 1: Register the App

Open this link after replacing `ORGANIZATION` with your organization's login.
For an App on a personal account, start the link with
`https://github.com/settings/apps/new?` instead and keep the rest.

```
https://github.com/organizations/ORGANIZATION/settings/apps/new?name=Arbetern&description=Arbetern%27s%20GitHub%20identity%3A%20reads%20code%2C%20opens%20and%20follows%20pull%20requests&url=https%3A%2F%2Fgithub.com%2Fjustmike1%2Farbetern&public=false&webhook_active=false&contents=write&pull_requests=write&actions=write&checks=read&statuses=read&administration=read&vulnerability_alerts=read&metadata=read
```

The link fills in the name, the homepage, a private App (installable only on
this account), no webhook (arbetern polls GitHub, it needs no events), and these
repository permissions:

| Permission | Access | Why arbetern needs it |
|---|---|---|
| **Contents** | Read and write | Read code, create branches and commits, merge pull requests; project sessions push through it |
| **Pull requests** | Read and write | Open, edit, label, comment on, update and auto-merge pull requests; answer and resolve review threads |
| **Actions** | Read and write | Read workflow runs, jobs and logs; re-run failed jobs |
| **Checks** | Read-only | Read check runs and their annotations to surface CI errors |
| **Commit statuses** | Read-only | Read the statuses a [project](PROJECTS.md#following-the-pull-request) waits on |
| **Administration** | Read-only | Optional: list the teams with access to a repository (`list_repo_teams`) |
| **Dependabot alerts** | Read-only | Optional: read the open alerts a [project](PROJECTS.md#dependabot-signals) with a Dependabot signal fixes |
| **Metadata** | Read-only | Required by GitHub for every App |

To add a permission to an App that is already installed, change it under
**Permissions & events** in the App's settings; an organization owner then has
to accept the new permission on the installation before it takes effect.

Leave **Workflows** unset. Without it GitHub refuses any push or commit that
adds or changes a file under `.github/workflows`, which keeps
[project](PROJECTS.md#security) sessions, whose pushes use the App, from
altering CI.

Review the page and click **Create GitHub App**. App names are unique across
GitHub; if the name is taken, pick another. The bot account is the App's slug
plus `[bot]` (an App named `Arbetern` acts as `arbetern[bot]`), and arbetern
reads it from GitHub, so any name works.

## Step 2: Generate a Private Key

1. On the App's settings page, note the **App ID** (or the **Client ID**;
   either works).
2. Under **Private keys**, click **Generate a private key**. A `.pem` file
   downloads; it is the only copy.
3. Optional: under **Display information**, upload a logo (for example
   `assets/logo-head.png`) so the bot's avatar matches.

## Step 3: Install the App

1. Open **Install App** in the App's settings and choose the account.
2. Select **All repositories** or **Only select repositories**. An
   organization-scoped project reaches only the repositories selected here,
   whatever its patterns match.
3. The installation ID is the number at the end of the page's URL
   (`…/settings/installations/12345678`). arbetern needs it only when the App
   is installed on more than one account.

## Step 4: Configure arbetern

| Variable | Required | Description |
|---|---|---|
| `GITHUB_APP_ID` | yes | The App ID or client ID |
| `GITHUB_APP_PRIVATE_KEY` | yes | The private key: the PEM file's content, or that content base64-encoded |
| `GITHUB_APP_INSTALLATION_ID` | no | The installation to act as; needed only when the App is installed on more than one account |

With the Helm chart and `createSecret: true`:

```yaml
secretValues:
  github-app-id: "123456"
  github-app-private-key: |
    -----BEGIN RSA PRIVATE KEY-----
    ...
    -----END RSA PRIVATE KEY-----
```

or with the key on one line, base64-encoded
(`base64 -i arbetern.<date>.private-key.pem`):

```yaml
secretValues:
  github-app-id: "123456"
  github-app-private-key: "LS0tLS1CRUdJTiBSU0EgUFJJVkFURSBLRVktLS0tLQo..."
```

With a Secret you create yourself (`createSecret: false`):

```bash
kubectl create secret generic arbetern-secrets \
  --from-literal=github-app-id=123456 \
  --from-file=github-app-private-key=arbetern.private-key.pem \
  ...
```

and still list `github-app-id` in `secretValues` with any non-empty value, so
the chart wires the App's variables.

When both an App and `GITHUB_TOKEN` are set, arbetern uses the App and ignores
the token.

## Verifying the App

- The startup log shows `authenticating to GitHub as a GitHub App`, with the
  App's ID in `github_app`.
- The console's **Connections** page shows that GitHub signs in with
  **GitHub App** and checks every permission above against what the
  installation grants. A permission the App has but arbetern does not use is
  marked **Extra**.
- Mention the bot and ask it to list repositories, for example `@Arbetern list repos`.

## What Shows the App's Name

| Where | Author |
|---|---|
| Pull requests, comments, review replies, branch updates, auto-merge | The bot account, `arbetern[bot]` |
| Commits arbetern makes through the API, such as a file edit by a tool | The bot account; GitHub signs them, so they show as verified |
| Commits a session makes with git | `arbetern[bot]` with the bot's no-reply email (`<id>+arbetern[bot]@users.noreply.github.com`), so GitHub links them to the App |

The bot's login is `<slug>[bot]` in the REST API and in searches
(`author:arbetern[bot]`); GraphQL names it by the slug alone.

## Moving from a Personal Access Token

1. Register and install the App (steps 1 to 3) on the repositories the token
   reaches.
2. Update automation that recognizes arbetern by its login: CI rules that
   exempt the token's account from branch or title conventions, CODEOWNERS
   entries and rulesets that name it. They need the App's bot account instead.
3. Rulesets apply to the App unless it is added as a bypass actor. arbetern
   merges only what the base branch's rules already allow, except for a
   project with `review.code_owner_stand_in`: that one needs the App on the
   bypass list of the rulesets that ask for code owners, for pull requests only
   (see [Auto-merge](PROJECTS.md#auto-merge)).
4. Deploy with the App's variables while no project pull request has auto-merge
   on. arbetern treats auto-merge that the token's account turned on as someone
   else's and no longer turns it off. It recognizes its earlier comments by
   their hidden marker, so follow-up rounds do not answer them.
5. Remove `GITHUB_TOKEN` and revoke the token once nothing else uses it. The console's **Pull requests** page lists
   pull requests by the current identity, so ones the token opened drop off it. The Git tab of the **Usage** page keeps
   those it has already counted but no longer learns how they ended: delete `pulls/` from the state bucket to have it
   count the App's alone.

## Rotating the Private Key

1. Generate a new key on the App's settings page (an App can hold several).
2. Update `GITHUB_APP_PRIVATE_KEY` and restart arbetern.
3. Delete the old key on the settings page.

---

## Troubleshooting

**`GitHub App setup failed` at startup**
- The private key is neither a PEM block nor a base64-encoded one, or not the
  App's RSA key. Paste the whole `.pem` file, including the `BEGIN` and `END`
  lines, or the output of `base64 -i` on it.

**`creating a GitHub App installation token: … 401`**
- The App ID does not match the key, the key was deleted, or the server's clock
  is off by more than a minute (the request is signed with a short-lived JWT).

**`the GitHub App is not installed on any account`**
- Install it (step 3).

**`the GitHub App is installed on more than one account`**
- Set `GITHUB_APP_INSTALLATION_ID`.

**`403 Resource not accessible by integration`**
- A permission is missing. After you change an App's permissions, an owner of
  the account must accept them on the installation before tokens carry them.
  The **Connections** page shows which permission is missing.

**`404 Not Found` for a repository**
- The App is not installed on that repository.

**Session commits show `arbetern` instead of the bot**
- arbetern could not read the bot account; its log says
  `the commit identity is unknown`. The session then commits as `arbetern`
  with `arbetern@users.noreply.github.com`.
