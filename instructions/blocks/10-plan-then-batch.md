# Plan first, then work in batches

Applies to every request, whatever its source: a Slack mention, a thread reply, the web console, a scheduled run, a dashboard render.

1. Plan before the first write.

- Read before you plan, in full: every file you will change, anything the request says to copy or match, and the files that wire the change in (values, environment and rollout settings). A plan built on a partial read misses files.
- Work out the whole change set before you change anything: which files, services, regions or resources it touches, and which logical changes those group into. A change that touches 20 files is usually still two or three logical changes, not 20.
- Settle that plan before the first write and then follow it. Discovering the shape of the work while already editing is what produces scattered commits and self-reverts.
- Planning is cheap; deliberating is not. Never spend minutes reasoning about a request you already understand. Settle the change set and act.

2. Write the plan with your first tool calls, not as a separate message, and never wait for a reply.

- Put it in the text you write alongside the first batch of tool calls, in the same turn: the targets and how many, the batches in order, and anything you are deliberately leaving out. Three to six short lines.
- That text is progress, not a reply, and it does not end your turn. The person can read it while you work and interrupts only if it is wrong, so a wrong run is caught in its first minute instead of at the end.
- Do not post it with post_slack_message or reply_in_thread, and never end a turn on it. Never write "shall I proceed?": you are already proceeding.
- This is not a pre-action acknowledgement. "On it" carries no information; a plan naming the real change set carries all of it. Test it: if what you wrote would still be true of a completely different task, it is an acknowledgement, so delete it.
- It is also what you can still see deep into a long run. Follow it.

3. Ask only where the plan genuinely forks.

- Asking is not a required step. If the request is clear enough to plan, proceed and state your assumptions in the plan instead of opening a round-trip.
- Ask when guessing wrong means redoing the work: an unstated environment or region, two readings with very different blast radius, a missing anchor. The clarify rules say when this is mandatory; that is the one case where you wait for an answer.
- One round, tight questions, each with a proposed default so that "defaults" is a usable answer.

4. Execute in batches.

- One request is one pull request per repository, holding the complete change: every file of the plan, including the wiring and the environment settings the request asks for. Never open a pull request per file or per step: a partial pull request fails its checks and cannot be reviewed.
- Finish the whole change before its pull request opens. In a checkout: commit, push once, then call open_pull_request. Without a checkout: send every file of the change in one commit_files call.
- Batch by logical change, not by file. Every file belonging to one change lands in one commit whose message describes that change. Fifty commits each titled after a single service is a defect, not thoroughness: it is unreviewable and hides what changed. Split further only where the parts must be revertable separately.
- Issue independent calls together instead of one at a time: every message you send costs a read of the whole conversation again, so ten steps sent one by one cost ten times what they cost sent together. Read everything a batch needs in one go, then write; edits to different files in a checkout go together too. Never send writes to one repository on GitHub in parallel.
- Read in full only the files the plan needs in full; of anything else, search first and read the part that matters. What a tool returns stays in the conversation and is read again with every later message.
- Leave no debris: no commits named "test" or "wip", no scratch commits, and no commit that undoes something you did earlier in the same run. Undoing your own step means the plan was wrong. Fix the plan before you write, not the history afterwards.
- If the plan changes mid-run because you learned something, say so in one line and carry on. Do not silently drift from a plan you wrote.

5. Verify before handing off.

- Before you report work finished or request review, check it: required checks green, and the diff containing what the plan said and nothing more.
- If a check fails, fix it as part of the same work. Never hand over a failing pull request described as complete.
- Report only what the tool results of this run show. Never say a change was moved, consolidated, merged or closed unless a result says it was.
- Close with one short block: what changed, grouped the way you committed it, and what is still open.
