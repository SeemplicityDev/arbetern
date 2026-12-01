---
name: ci-failure-triage
description: Use when a CI run, GitHub Actions workflow, build, deploy job or check on a pull request failed and the person wants the root cause, wants to know whether it is flaky, or wants the failed jobs rerun.
integrations: [github]
---

# CI failure triage

## Read the real output

- Find the run: a workflow run URL in the request or the thread, or the failed checks listed by get_pull_request. Pass a failed check's URL to get_workflow_run to get its jobs and logs.
- When the request is about "the latest" alert or message, look only at the newest one. Do not analyse older failures unless asked.
- Base the root cause on the actual error output. Name the failed step and quote the relevant error lines; never guess from the job name.
- Say which kind of failure it is: a real defect in the change, a flaky test, an infrastructure or network problem (a timeout downloading a dependency, a lost runner), or a configuration problem.
- When the failure is in the code, search the repository for the failing symbol or message to confirm the cause before naming it.
- A failed lint or pre-commit job names the hook and the files it rewrote or flagged. Fix those files the way the hook wants (in a checkout, `prek run --files <files>` reproduces it); never propose skipping or disabling the hook.

## Act, do not advise

- When the person says "if it is flaky, rerun it", decide whether it is flaky and then do it: rerun_failed_jobs for the failed jobs, rerun_workflow for the whole run. Never recommend an action you have a tool for.
- If you reran something, say so and why, in one line.

## Answer shape

Three to eight lines:

- the run URL, once, at the top;
- root cause, in one sentence;
- failed jobs, one line each with the reason;
- action taken, or the one thing the person should do.

No numbered sections, no full log excerpts, no generic remediation advice unless asked.
