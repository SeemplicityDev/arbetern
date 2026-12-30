import { html, render } from '../../js/view.js';
import { fmtInt } from '../../js/format.js';
import { secondsText } from '../../js/lib/schedule.js';
import { table } from '../../js/parts/table.js';
import { DEFAULTS, DOCS } from '../facts.gen.js';
import { code, inShort, more, readMore } from '../parts.js';

const { sessions, unattended } = DEFAULTS;

const LIMITS: [limit: string, value: string, set: string][] = [
  ['Open sessions, in all', fmtInt(sessions.maxOpen), 'SESSIONS_MAX_OPEN'],
  ['Open sessions for one person', fmtInt(sessions.maxPerPerson), 'SESSIONS_MAX_PER_PERSON'],
  ['Time without a request before it ends', secondsText(sessions.idleSeconds), 'SESSIONS_IDLE_TIMEOUT'],
  ['Longest life', secondsText(sessions.lifetimeSeconds), 'SESSIONS_MAX_LIFETIME'],
  ['Time for its pod to check in', `${secondsText(sessions.startDeadlineSeconds)}, and ${secondsText(sessions.startGraceSeconds)} more while the pod is on its way`, 'SESSIONS_START_DEADLINE, SESSIONS_START_GRACE'],
  ['Steps in one request', fmtInt(sessions.maxSteps), 'SESSIONS_MAX_STEPS'],
  ['Tokens in one session', `${fmtInt(sessions.maxTokens)}, the last ${fmtInt(sessions.wrapUpTokens)} for wrapping up`, 'SESSIONS_MAX_TOKENS'],
  ['Tokens in one conversation, before it is summarised', fmtInt(sessions.maxContext), 'SESSIONS_MAX_CONTEXT'],
  ['Subagents of a workflow task, at once', `${fmtInt(sessions.maxSubagents)}, for a task that asks for them`, 'SESSIONS_MAX_SUBAGENTS'],
  ['A file it hands over', `${fmtInt(sessions.attachmentMaxMB)} MB at most, and ${fmtInt(sessions.maxAttachments)} files a session`, 'SESSIONS_ATTACHMENT_MAX_MB'],
  ['Time a handed-over file is kept', `${fmtInt(sessions.attachmentDays)} days`, 'SESSIONS_ATTACHMENT_DAYS'],
  ['Time without a request, for a workflow or a dashboard', secondsText(unattended.idleSeconds), ''],
  ['Longest life, for a workflow or a dashboard', secondsText(unattended.lifetimeSeconds), ''],
];

const ENDINGS: [reason: string, meaning: string][] = [
  ['completed', 'An unattended run finished its work.'],
  ['idle', 'Nothing was asked of it for the time above.'],
  ['lifetime', 'It reached its longest life.'],
  ['max_tokens', 'It used the tokens for its work, then pushed and reported it.'],
  ['stopped', 'It was closed, for example because the first message of its thread was deleted.'],
  ['error', 'The pod reported a failure.'],
  ['interrupted:not_started', 'The pod never checked in.'],
  ['interrupted:pod_lost', 'A live pod went silent for three minutes.'],
  ['interrupted:terminated', 'The pod was shut down from outside.'],
];

export function drawSessions(host: HTMLElement) {
  const open = new Set<string>();
  const draw = () => render(html`
    ${inShort(`A session is starting, then live, then done or failed. Sessions are cheap and short: ${secondsText(sessions.idleSeconds)} without a request ends one, and none lives longer than ${secondsText(sessions.lifetimeSeconds)}. Unattended ones are shorter still. A session that the infrastructure lost is marked interrupted, and that is never counted against the work.`)}
    ${table({
      label: 'The limits of a session, as shipped',
      rows: LIMITS,
      columns: [
        { name: 'Limit', head: true, width: '40%', cell: ([limit]) => limit },
        { name: 'As shipped', cell: ([, value]) => value },
        { name: 'Set with', width: '30%', cell: ([, , set]) => (set ? code(set) : html`<span class="dim">Fixed</span>`) },
      ],
    })}
    <p class="guide-text">These are the values arbetern ships with; a deployment can set others. A project sets the life and the steps of its own sessions. The model and the pod size of a session stay the same for its whole life.</p>
    <h3 class="subhead">How a session ends</h3>
    ${table({
      label: 'How a session ends',
      rows: ENDINGS,
      columns: [
        { name: 'Reason', head: true, width: '30%', cell: ([reason]) => code(reason) },
        { name: 'Meaning', cell: ([, meaning]) => meaning },
      ],
    })}
    <p class="guide-text">A session that ends with ${code('error')} or an ${code('interrupted:')} reason is failed; every other one is done. The interrupted ones are failures of the infrastructure: a workflow or a project does not count them against itself.</p>
    ${more(open, 'shared', 'Sharing a console session', () => html`<p class="guide-text">The opener of a console session can share it with people or Slack groups, as collaborators, who may send requests, or as viewers. A request runs for whoever sent it, inside what the opener may do, and only its sender answers its confirmations. One request runs at a time, and everyone sees the queue. To watch, a person must be able to read everything the session has used; to send, to write it as well. The people it is shared with do not see what the planner noted about the opener.</p>`, draw)}
    ${more(open, 'files', 'Files a session hands over', () => html`<p class="guide-text">A session with a workspace makes files an answer cannot carry, such as a recording, a screenshot or a report. When the person asks for one, the session hands it over with ${code('arbetern-session attach')}. arbetern keeps the file beside the session's record, lists it on the session's page, and posts it in the Slack thread of a session that answers there. A file that was handed over is never replaced, so a link to it keeps leading to the same file. The tools that write to Jira, Confluence, Freshdesk and Slack take such a file along as an attachment, a pull request gets a link to it, and it can be stored in an S3 bucket. The bucket removes it when its days are over, and the server stops serving it then. A session that has read sensitive data hands nothing over.</p>`, draw)}
    ${readMore(DOCS.sessions, DOCS.configuration)}`, host);
  draw();
}
