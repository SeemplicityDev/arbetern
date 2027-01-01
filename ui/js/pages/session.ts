import * as api from '../api.js';
import { to } from '../api.js';
import type {
  AccessGrant, AccessPrincipal as Principal, RosterPerson, SessionView, SessionsConfirmation as Confirmation, SessionsEvent, SessionsInference as Inference, SessionsPrompt as Prompt,
  SessionsSkill as Skill, SessionsState,
} from '../api.gen.js';
import type { PageContext } from '../router.js';
import { find, formOf } from '../dom.js';
import { isRecord, own } from '../data.js';
import { html, nothing, repeat } from '../view.js';
import { state, hasRole, policyCards } from '../state.js';
import type { PolicyCard } from '../state.js';
import { sessionPath, safeId, fmtInt, fmtBytes, money, tok, plural, hasTime, millisOf, fmtTime, fmtDateTime, fmtDuration, personLabel, errorText, capital } from '../format.js';
import * as questions from '../lib/questions.js';
import { openStream } from '../lib/live.js';
import type { Frame, StreamStatus } from '../lib/live.js';
import { desktop, inDesktop, sessionWindow, copyText, browserAddress } from '../lib/desktop.js';
import { subjectId } from '../lib/people.js';
import { openSheet } from '../lib/sheet.js';
import { toast, toastError, act } from '../lib/toast.js';
import { Transcript, transcriptView } from '../lib/transcript.js';
import { GATEWAY, toolNamer } from '../lib/tools.js';
import { kindName, endReason, rememberPrompt, rememberedPrompts, startError } from '../lib/sessions.js';
import { inferenceStatus, openInference } from '../lib/inference.js';
import { openShare, isGroup, missingText } from '../lib/share.js';
import { pageHead, sectionHead, facts } from '../parts/layout.js';
import { loading, couldNotLoad, message, none, notice, fieldError } from '../parts/states.js';
import { grow, sendOnEnter } from '../parts/ask.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { table } from '../parts/table.js';
import { status } from '../parts/marks.js';
import { slackThreads } from '../parts/slack.js';
import { icon } from '../parts/icons.js';
import { person, face, ago } from '../parts/people.js';
import { questionBand } from '../parts/question.js';

const AUTOMATED = new Set(['workflow', 'dashboard', 'project']);
const PRESENCE = { here: 'Here now', away: 'Away', drafting: 'Writing a request', speaking: 'Their request is running', approving: 'Asked to approve a write' };
const ROLES = { opener: 'Opened it', collaborator: 'Can send requests', viewer: 'Can watch' };
const MODEL_SOURCES = {
  routed: 'Picked by the inference model for the opening request',
  chosen: 'Chosen by the person who opened the session',
  pinned: 'Named by what this run was set up with',
  default: 'The default: nothing picked one',
};
const POLL_RUNNING_MS = 2000;
const POLL_IDLE_MS = 8000;
const DRAFTING_EVERY_MS = 4000;
const DRAFTING_IDLE_MS = 6000;
const NEAR_END_PX = 120;
const SENT_KEPT_MS = 5000;
const LATE_SLACK_MS = 5000;
const QUEUED_MOST = 280;
const SKILLS_SHOWN = 4;

/** The session as the page holds it: after a stop is asked for here, stop is true until the server's record names the request to stop. */
type Held = Omit<SessionView, 'stop'> & { stop?: string | true };

/** Someone the People list shows: a person the stream says is here, or one the record names, who may be a Slack group. */
interface Listed {
  id: string;
  name?: string;
  role: string;
  /** What the stream says they are doing. */
  state?: string;
  client?: string;
  group?: boolean;
  /** Named by the record and not on the stream. */
  absent?: boolean;
}

interface Notice {
  kind?: 'lock';
  text: string;
  /** Offers to ask the server now. */
  retry?: boolean;
}

interface State {
  /** Null until the session is read. */
  record: Held | null;
  /** What kept the session from being read. */
  error: unknown;
  transcript: Transcript;
  confirmations: Confirmation[];
  /** The ids of the questions answered on this page. */
  answered: Set<string>;
  /** The id of the question whose answer is on its way. */
  answering: string;
  /** The person's own questions that went unanswered until their time was up. */
  ranOut: { tool: string; until: number }[];
  polls: number;
  failures: number;
  timer: number;
  /** Polling has ended, and a return to the tab does not start it again. */
  done: boolean;
  /** The session has ended: no request will begin any more. */
  final: boolean;
  /** The first events have been read. */
  synced: boolean;
  inference: { count: number; busy: boolean; shown: Set<Inference['id']>; route: Inference | null; plan: Inference | null };
  stream: ReturnType<typeof openStream> | null;
  live: boolean;
  polling: boolean;
  /** The person lost their place in the session while the page was open. */
  cut: boolean;
  /** Who the stream says is here; null while the page polls. */
  people: RosterPerson[] | null;
  hasDevice: boolean;
  harnessBusy: boolean;
  /** What the server was last told the person is doing, when, and the timer that ends "drafting". */
  presence: { state: string; at: number; idle: number };
  notice: Notice | null;
  lostAt: number;
  sending: boolean;
  sendError: string;
  /** Requests sent from here that the record does not name yet. */
  sent: { key: string; text: string; at: number }[];
  namer: ReturnType<typeof toolNamer>;
  reach: Map<string, PolicyCard>;
}

interface Handlers {
  reload: () => void;
  fold: (key: string, open: boolean) => void;
  answer: (c: Confirmation, approve: boolean) => Promise<void>;
  stop: () => void;
  openWindow: () => void;
  share: () => Promise<void>;
  withdraw: (p: Prompt) => Promise<void>;
  send: (event: Event) => Promise<void>;
  typing: (event: Event) => void;
  copyId: () => Promise<void>;
  skill: (k: Skill) => void;
  skills: () => void;
  text: (title: string, note: string, body: string) => void;
  tools: (onRequest: boolean) => void;
}

const isOpen = (s: SessionsState) => s === 'starting' || s === 'live';
const takesRequests = (s: Held) => isOpen(s.state) && !hasTime(s.closing_at);
const isMe = (p: { id?: string } | null | undefined) => !!(p && p.id && state.me && p.id === state.me.id);
const isOpener = (s: Held) => s.role === 'opener' || isMe(s.opener);
const mayInspect = (s: Held) => !!state.me && (isMe(s.opener) || hasRole('state_viewer'));
const clock = (ms: number) => `${fmtTime(new Date(ms).toISOString())} UTC`;
const deadlineOf = (c: Confirmation) => millisOf(c.answer_by);
const shortId = (id: string) => (id.length > 14 ? `${id.slice(0, 8)}…${id.slice(-4)}` : id);
const backLink = () => (sessionWindow() ? undefined : { href: '/ui/sessions', label: 'All sessions' });
const openAsks = (d: State) => d.confirmations.filter(c => !d.answered.has(c.id));

function principal(p: Principal | null | undefined) {
  if (!p || !p.id) return 'nobody';
  if (p.kind === 'service') return `the ${p.name || String(p.id).replace(/^svc:/, '')} service`;
  return person(p.id, personLabel(p));
}

function knownName(d: State, id: string) {
  const s = d.record;
  if (!s) return '';
  const seen = (d.people || []).find(p => p.id === id);
  if (seen && seen.name) return seen.name;
  for (const p of [s.turn && s.turn.speaker, s.opener, ...(s.pending || []).map(x => x.speaker)]) {
    if (p && p.id === id) return personLabel(p);
  }
  const entry = (s.share || []).find(e => e.subject === 'user:' + id);
  return (entry && entry.label) || '';
}

function knows(d: State, key: string) {
  const s = d.record;
  if (!s) return false;
  return (s.pending || []).some(p => p.key === key) || !!(s.turn && s.turn.key === key) || d.transcript.byKey.has(key);
}

function statusLine(d: State, asks: Confirmation[]) {
  const s = d.record;
  if (!s) return nothing;
  const why = endReason(s.reason, true);
  if (s.state === 'starting') {
    return html`${status('working', 'Starting')}<span class="dim">Waiting for its pod${hasTime(s.start_by) ? `, which must start by ${fmtTime(s.start_by)} UTC` : ''}</span>`;
  }
  if (s.state === 'live') {
    if (hasTime(s.closing_at)) return status('working', 'Closing');
    const mine = asks.find(c => isMe({ id: c.speaker }));
    if (mine) {
      const until = deadlineOf(mine);
      return status('waiting', until > Date.now() ? `Waiting on you until ${clock(until)}` : 'Waiting on you');
    }
    const first = asks[0];
    if (first) return status('paused', html`Waiting for ${person(first.speaker, knownName(d, first.speaker))} to approve`);
    if (s.turn || d.transcript.running) return html`${status('working', s.turn?.wrap_up ? 'Wrapping up' : 'Working on a request')}${s.stop ? html`<span class="dim">A stop was requested</span>` : nothing}`;
    return html`<span class="dim">${status('done', s.kind === 'console' || s.kind === 'thread' ? 'Ready for the next request' : 'Idle')}</span>`;
  }
  if (s.state === 'failed') {
    return html`${status('failed', why ? `Failed: ${why}` : 'Failed')}${hasTime(s.ended_at) ? html`<span class="dim">${fmtDateTime(s.ended_at)}</span>` : nothing}`;
  }
  return html`<span class="dim">${status('done', `Ended${hasTime(s.ended_at) ? ` ${fmtDateTime(s.ended_at)}` : ''}${why ? `, ${why}` : ''}`)}</span>`;
}

function headActions(d: State, on: Handlers, confirm: Confirmer) {
  const s = d.record;
  if (!s) return undefined;
  if (confirm.isOpen('stop')) return confirm.view('stop');
  const path = sessionPath(s.id);
  const canStop = s.state === 'live' && s.turn && (isOpener(s) || isMe(s.turn.speaker));
  const parts = [
    canStop ? html`<button type="button" class="button" ?disabled=${!!s.stop} @click=${on.stop}>${s.stop ? 'Stopping…' : 'Stop this request'}</button>` : null,
    inDesktop() && !sessionWindow() && path ? html`<button type="button" class="button" @click=${on.openWindow}>Open in new window</button>` : null,
    !inDesktop() && d.hasDevice && path ? html`<a class="button" href=${`arbetern://${location.host}${path}`}>Open in the desktop app</a>` : null,
    s.may_share ? html`<button type="button" class="button" @click=${act(on.share, 'The sharing could not be read.')}>Share</button>` : null,
  ].filter(Boolean);
  return parts.length ? parts : undefined;
}

function gateView(d: State, c: Confirmation, on: Handlers) {
  return questionBand({ id: c.id, tool: c.tool || '', summary: c.summary || '', askedAt: c.asked_at, answerBy: c.answer_by },
    { named: d.namer(c.tool || ''), busy: d.answering === c.id, onAnswer: approve => on.answer(c, approve) });
}

function waitsView(d: State, c: Confirmation) {
  return html`<section class="waits" aria-label="A write waits for approval">
    ${message({
      kind: 'clock',
      title: html`Waiting for ${person(c.speaker, knownName(d, c.speaker))} to approve a write`,
      note: html`arbetern asked ${ago(c.asked_at)}. Only they can answer: this request runs with their access.`,
    })}
    ${c.summary ? html`<pre class="output mono" tabindex="0" aria-label="What is asked">${c.summary}</pre>` : nothing}
  </section>`;
}

const ranOutView = (x: State['ranOut'][number]) => message({
  kind: 'clock',
  title: `You had until ${clock(x.until)} to answer`,
  note: html`arbetern went on without the write it asked about${x.tool ? html`, <span class="code">${x.tool}</span>` : nothing}.`,
});

function waitingRow(who: { id?: string; name?: string; email?: string }, text: string, word: string, control: unknown) {
  const flat = String(text || '').replace(/\s+/g, ' ').trim();
  return html`<div class="turn request queued bleed">
    ${face(who.id, personLabel(who))}
    <div class="asked">
      <div class="small dim">${isMe(who) ? 'You' : person(who.id, personLabel(who))}, ${word}</div>
      <p>${flat.length > QUEUED_MOST ? `${flat.slice(0, QUEUED_MOST - 1).trimEnd()}…` : flat}</p>
    </div>
    ${control || nothing}
  </div>`;
}

function waitState(s: Held): [word: string, open: boolean] {
  if (s.kind === 'thread' && s.reason === 'max_tokens') return ['moved to a new session', false];
  return takesRequests(s) && !(s.kind === 'console' && s.turn?.wrap_up) ? ['waiting to start', true] : ['did not start', false];
}

function queueView(d: State, on: Handlers) {
  const s = d.record;
  if (!s) return nothing;
  const pending = (s.pending || []).filter(p => !p.wrap_up);
  const sent = d.sent.filter(x => !knows(d, x.key));
  if (!pending.length && !sent.length) return nothing;
  const [word, open] = waitState(s);
  return html`<section class="queue" aria-label=${open ? 'Requests waiting to start' : 'Requests that did not start'}>
    ${pending.map(p => {
      const who = p.speaker || {};
      const control = !open ? '' : isMe(who) ? 'Withdraw' : isOpener(s) ? 'Remove' : '';
      return waitingRow(who, p.original || p.text, word, control && p.key
        ? html`<button type="button" class="button small" @click=${act(() => on.withdraw(p), 'The request is still waiting.')}>${control}</button>` : null);
    })}
    ${sent.map(x => waitingRow(state.me || {}, x.text, 'sent just now', null))}
  </section>`;
}

function composerHint(d: State) {
  const s = d.record;
  if (!s) return '';
  const ahead = [s.turn, ...(s.pending || [])].filter(Boolean);
  const runsAs = 'It runs with your access.';
  if (!ahead.length) return `Enter sends, Shift+Enter adds a line. ${runsAs}`;
  if (ahead.length > 1) return `Goes after ${fmtInt(ahead.length)} requests. ${runsAs}`;
  const who = ahead[0]?.speaker;
  const whose = isMe(who) ? 'your' : who && who.id ? `${(knownName(d, who.id) || personLabel(who)).trim().split(/\s+/)[0] || 'someone'}'s` : 'the';
  return `Goes after ${whose} request${s.turn ? ' in progress' : ''}. ${runsAs}`;
}

function watchNote(s: Held) {
  if (s.kind === 'thread') return message({ title: 'This session belongs to a Slack thread', note: 'Follow up there.' });
  if (s.kind !== 'console') return nothing;
  if (!takesRequests(s)) {
    return isOpener(s) || s.role === 'collaborator'
      ? message({ title: 'This session has ended', note: html`Start a new one from <a href="/ui/sessions">Sessions</a>.` }) : nothing;
  }
  const lacks = missingText(s.missing);
  if (lacks) return message({ kind: 'lock', title: 'You are watching this session', note: `To send it requests, your access would also need ${lacks}.` });
  return isOpener(s) || s.role === 'collaborator'
    ? message({ title: 'This session takes no more requests', note: html`It reached its token limit. Start a new one from <a href="/ui/sessions">Sessions</a>.` })
    : message({ title: 'You are watching this session', note: 'Its opener and collaborators send the requests.' });
}

function writeView(d: State, on: Handlers) {
  const s = d.record;
  if (!s) return nothing;
  if (!(s.kind === 'console' && s.may_ask && isOpen(s.state))) return d.cut ? nothing : html`<div class="watch">${watchNote(s)}</div>`;
  const model = s.harness ? s.harness.model_name || s.harness.model || '' : '';
  return html`<form class="write-box bleed ${d.sendError ? 'invalid' : ''}" @submit=${on.send}>
      <label class="visually-hidden" for="composer-text">Send a request to this session</label>
      <textarea id="composer-text" maxlength="60000" placeholder="Send a request to this session" autocomplete="off"
        aria-invalid=${d.sendError ? 'true' : nothing} aria-describedby=${d.sendError ? 'composer-error' : 'composer-hint'} @input=${on.typing} @keydown=${sendOnEnter}></textarea>
      <div class="write-foot">
        <p class="small dim" id="composer-hint">${composerHint(d)}</p>
        ${model ? html`<span class="small dim"><span class="visually-hidden">Model: </span>${model}</span>` : nothing}
        <button type="submit" class="button primary" aria-busy=${d.sending ? 'true' : nothing}>Send request</button>
      </div>
    </form>
    ${fieldError(d.sendError, 'composer-error')}`;
}

function waitingFor(d: State, tool: string) {
  // A step is named after its tool server too, as arbetern_<tool>; a question names the tool alone.
  const c = openAsks(d).find(q => q.tool && (tool === q.tool || tool.endsWith('_' + q.tool)));
  if (!c) return null;
  const mine = isMe({ id: c.speaker });
  return { mine, text: mine ? 'Waiting for your approval' : html`Waiting for ${person(c.speaker, knownName(d, c.speaker))} to approve` };
}

function transcriptPart(d: State, on: Handlers) {
  const s = d.record;
  if (!s) return nothing;
  if (d.transcript.empty) {
    return none(s.state === 'starting' ? 'Nothing yet: the session is waiting for its pod.'
      : isOpen(s.state) ? 'Nothing has happened in this session yet.' : 'This session recorded no events.');
  }
  return transcriptView(d.transcript, {
    namer: d.namer,
    waiting: tool => waitingFor(d, tool),
    toggle: on.fold,
    names: !AUTOMATED.has(s.kind) && (!isOpener(s) || s.kind === 'thread' || (s.share || []).some(e => e.role === 'collaborator')),
    current: s.turn ? s.turn.key : '',
    over: !isOpen(s.state),
  });
}

function originView(s: Held) {
  const ref: Record<string, string> = s.ref || {};
  const label = safeId(ref.label), item = safeId(ref.workflow), project = safeId(ref.project);
  if (s.kind === 'workflow' && label && item) return html`<a href=${`/ui/${label}/workflow/${item}`}>${ref.workflow_name || item}</a>`;
  if (s.kind === 'dashboard' && label && item) return html`<a href=${`/ui/${label}/dashboard/${item}`}>${ref.workflow_name || item}</a>`;
  if (s.kind === 'project' && project) return html`<a href=${`/ui/project/${project}`}>${ref.project_name || project}</a>${ref.task ? `, task ${ref.task}` : ''}`;
  if (s.kind === 'thread') return 'A Slack thread';
  return s.kind === 'console' ? 'This console' : s.kind ? kindName(s.kind) : '';
}

function sourcesView(s: Held) {
  const ids = (s.draws_on || []).filter(sessionPath);
  if (!ids.length) return '';
  return html`${ids.map(id => html`<div><a class="mono" href=${sessionPath(id)}>${shortId(id)}</a></div>`)}
    ${s.no_share && s.kind === 'console' ? html`<div class="dim">Includes a private session, so this one cannot be shared.</div>` : nothing}`;
}

function factsView(d: State, on: Handlers) {
  const s = d.record;
  if (!s) return nothing;
  const u = s.usage || {};
  const h = s.harness;
  const speaking = s.turn && s.turn.speaker && s.turn.speaker.id ? s.turn.speaker : null;
  const last = !speaking && s.last_speaker && s.last_speaker.id ? s.last_speaker : null;
  const who = speaking || last;
  const other = who && !(s.opener && who.id === s.opener.id) ? who : null;
  const id = String(s.id || '');
  return facts([
    ['Opened', html`${fmtDateTime(s.created_at)}, by ${isMe(s.opener) ? 'you' : principal(s.opener)}`],
    ['Comes from', originView(s)],
    ['Draws on', sourcesView(s)],
    ['Wrote in Slack', slackThreads(s.posts)],
    [speaking ? 'Request in progress by' : 'Last request by', other ? principal(other) : ''],
    hasTime(s.ended_at) ? ['Ended', fmtDateTime(s.ended_at)] : ['Last activity', hasTime(s.active_at) ? ago(s.active_at) : ''],
    ['Closes', s.state === 'live' && !s.turn && s.idle_seconds ? `After ${fmtInt(Math.round(s.idle_seconds / 60))} min without a request` : ''],
    ['Lifetime ends', isOpen(s.state) && hasTime(s.expires_at) ? fmtDateTime(s.expires_at) : ''],
    ['So far', `${plural(s.turns, 'request')}, ${plural(s.tool_calls, 'step')}`],
    ['Step limit', s.max_steps ? `${fmtInt(s.max_steps)} a request` : ''],
    ['Time in tools', d.transcript.toolMs ? fmtDuration(d.transcript.toolMs) : ''],
    ['Model use', u.requests ? `${plural(u.requests, 'call')}, ${tok((u.input || 0) + (u.cache_write || 0))} in, ${tok(u.output)} out${u.cache_read ? `, ${tok(u.cache_read)} cached` : ''}` : ''],
    ['In every call', s.fixed_tokens ? `About ${tok(s.fixed_tokens)} tokens of instructions and tools` : ''],
    ['Conversation summarised', s.summaries ? plural(s.summaries, 'time') : ''],
    ['Cost', u.cost_usd ? `${u.unpriced ? 'At least ' : ''}${money(u.cost_usd)}` : ''],
    ['Model', h ? h.model_name || h.model || '' : ''],
    ['Workspace', !h ? '' : h.size === 'code' ? 'With a shell and checkouts' : h.size === 'light' ? 'No checkouts' : h.size || ''],
    ['Pod', s.runner ? html`<span class="code wrap">${s.runner}</span>` : s.state === 'starting' ? 'Not started yet' : ''],
    ['ID', html`<span class="with-action"><span class="mono">${shortId(id)}</span>
      <button type="button" class="link" aria-label="Copy the session ID" @click=${act(on.copyId, 'The ID was not copied.')}>Copy</button></span>`],
  ]);
}

function filesView(d: State) {
  const s = d.record;
  const files = s ? s.attachments || [] : [];
  if (!s || !files.length) return nothing;
  const id = String(s.id || '');
  return html`<section aria-labelledby="files-title">
    ${sectionHead('Files', plural(files.length, 'file'), { id: 'files-title' })}
    <ul>${files.map(f => {
      const kept = millisOf(f.expires_at) > Date.now();
      const href = to('/api/sessions/{id}/attachments/{name}', { id, name: f.name });
      // The app takes no downloads, so there the file opens in the person's browser, which the app does for an address outside it.
      const link = inDesktop() ? html`<a href=${browserAddress(href)}>${f.name}</a>` : html`<a href=${href} download=${f.name}>${f.name}</a>`;
      return html`<li class="file">
        ${icon('file', { size: 18 })}
        <span>${kept ? link : html`<span class="dim">${f.name}</span>`}
          ${f.unpushed ? html`<br><span>${plural(f.unpushed.files, 'changed file')} not pushed to ${f.unpushed.repo}${f.unpushed.left_out ? `, without ${plural(f.unpushed.left_out, 'new file')} that ${f.unpushed.left_out === 1 ? 'is' : 'are'} large, too many or named like a secret` : ''}</span>` : nothing}
          <br><span class="dim">${fmtBytes(f.size)}, ${kept ? `kept until ${fmtDateTime(f.expires_at)}` : 'no longer kept'}</span></span>
      </li>`;
    })}</ul>
    <p class="dim small">What the session handed over. A file is kept for a limited time, and anyone who may see the session may download it.
      ${files.some(f => f.unpushed) ? 'To go on from changes that were not pushed, give a new session the link to this page.' : nothing}</p>
  </section>`;
}

// Without a presence frame (the page is polling) the people are the ones the record names, with no state.
function rosterOf(d: State): Listed[] {
  const s = d.record;
  if (!s) return [];
  const named: Listed[] = s.opener && s.opener.id && s.opener.kind !== 'service' ? [{ id: s.opener.id, name: personLabel(s.opener), role: 'opener' }] : [];
  for (const e of s.share || []) named.push({ id: subjectId(e.subject), name: e.label || '', role: e.role, group: isGroup(e.subject) });
  if (!d.people) return named;
  const here = new Set(d.people.map(p => p.id));
  return [...d.people, ...named.filter(p => !here.has(p.id)).map(p => ({ ...p, absent: !p.group }))];
}

function peopleView(d: State) {
  const s = d.record;
  if (!s) return nothing;
  const roster = rosterOf(d);
  if (!roster.length) return nothing;
  return html`<section aria-labelledby="people-title">
    ${sectionHead('People', d.people ? `${fmtInt(d.people.length)} here` : null, { id: 'people-title' })}
    <ul>${roster.map(p => {
      const where = p.group ? 'Slack group' : isMe(p) ? '' : p.state ? own(PRESENCE, p.state) || '' : p.absent ? 'Not here' : '';
      const sub = where && p.client === 'desktop' ? `${where}, in the desktop app` : where;
      return html`<li class="person">
        ${face(p.id, p.name, { group: p.group })}
        <span>${person(p.id, p.name)}${isMe(p) ? ', you' : ''}${sub ? html`<br><span class="dim">${sub}</span>` : nothing}</span>
        <span class="person-role dim">${own(ROLES, p.role) || p.role || ''}</span>
      </li>`;
    })}</ul>
    ${AUTOMATED.has(s.kind) ? nothing
      : html`<p class="dim small">A request runs for the person who sent it, and never reaches further than ${isOpener(s) ? 'you, the opener, may' : 'the opener may'}.</p>`}
  </section>`;
}

function reachView(d: State) {
  const s = d.record;
  if (!s) return nothing;
  const may = s.ceiling || {}, used = s.used || {};
  const write = new Set([...(may.write || []), ...(used.write || [])]);
  const usedRead = new Set(used.read || []), usedWrite = new Set(used.write || []);
  const nameOfIt = (id: string) => d.reach.get(id)?.name || capital(id);
  const all = [...new Set([...(may.read || []), ...(used.read || []), ...write])].sort((a, b) => nameOfIt(a).localeCompare(nameOfIt(b)));
  const sensitive = (s.sensitive || []).map(nameOfIt);
  return html`<section aria-labelledby="reach-title">
    ${sectionHead('What it can reach', null, { id: 'reach-title' })}
    ${all.length ? html`<dl class="facts names">${all.map(id => html`<dt>${nameOfIt(id)}</dt>
      <dd>${write.has(id) ? 'Read and write' : 'Read'}<div class="dim">${usedWrite.has(id) ? (usedRead.has(id) ? 'Has read and written' : 'Has written') : usedRead.has(id) ? 'Has read' : 'Not used'}</div></dd>`)}</dl>`
      : none('Nothing: this session can only talk.')}
    ${sensitive.length ? html`<p class="dim small">It has read ${sensitive.join(' and ')}, marked sensitive, so its text from then on is not stored.</p>` : nothing}
    <p class="dim small">${isMe(s.opener) ? 'Never more than you can reach yourself.' : html`Never more than ${principal(s.opener)} can reach.`}</p>
  </section>`;
}

function setupSource(s: Held, plan: Inference | null) {
  const lookedUp = (s.harness?.on_request || []).length ? ' The session lists the tools it most likely needs, and looks up the others when it needs one.' : '';
  const from = setupOrigin(s, plan);
  return from && from + lookedUp;
}

function setupOrigin(s: Held, plan: Inference | null) {
  const h = s.harness;
  if (AUTOMATED.has(s.kind)) return 'It comes from what this run was set up with: its pinned skills and model. These runs do not go through the inference model.';
  if (!h) return '';
  const seen = !s.inferences ? ''
    : mayInspect(s) ? ' What it read and answered is under each request in the transcript.'
      : ' Only the person who opened the session and state viewers see what it read and answered.';
  if (h.source === 'planner') return `The inference model read the opening request and chose the skills below.${seen}`;
  if (h.source === 'pinned') return `The request named the skills below, so the inference model did not choose any.${seen}`;
  if (h.source !== 'default') return 'The record does not say how this was chosen.';
  if (isOpen(s.state) && hasTime(s.harness_by)) return 'The inference model is still preparing the opening request; until it answers, the session holds the default setup.';
  const why = (h.notes || []).length ? ' The notes say why.' : plan && plan.outcome === 'used' && !plan.applied ? ' It answered after the session had already started.' : '';
  return `The inference model did not shape this session, so it got the default setup, with ${(h.skills || []).length ? 'every skill the person may use' : 'no skills'}.${why}${seen}`;
}

function setupView(d: State, on: Handlers) {
  const s = d.record;
  if (!s) return nothing;
  const h = s.harness;
  if (!h) {
    return html`<p class="pane-text dim">${isOpen(s.state)
      ? `It is still being put together${hasTime(s.harness_by) ? `, due by ${fmtTime(s.harness_by)} UTC` : ''}.`
      : 'The session ended before it was set up.'}</p>`;
  }
  const { route, plan } = d.inference;
  const skills = h.skills || [];
  const tools = h.tools || [];
  const onRequest = h.on_request || [];
  const call = (rec: Inference) => html`<button type="button" class="link" aria-haspopup="dialog" @click=${() => openInference(rec)}>${inferenceStatus(rec)}</button>`;
  const text = (title: string, note: string, body: string) => html`<button type="button" class="link" aria-haspopup="dialog" @click=${() => on.text(title, note, body)}>Read it</button>`;
  return html`<p class="pane-text">${setupSource(s, plan)}</p>
    ${(h.notes || []).map(n => html`<p class="pane-text dim">${capital(n)}</p>`)}
    ${facts([
      ['Model and pod size', route ? call(route) : ''],
      ['Skills and request', plan ? call(plan) : ''],
      ['Model', h.model ? html`${h.model_name || h.model}<div class="dim">${own(MODEL_SOURCES, h.model_source) || ''}</div>` : ''],
      ['Skills', skills.length > SKILLS_SHOWN
        ? html`<button type="button" class="link" aria-haspopup="dialog" @click=${on.skills}>${plural(skills.length, 'skill')}</button>`
        : skills.length ? skills.map(k => html`<div><button type="button" class="link" aria-haspopup="dialog" @click=${() => on.skill(k)}>${k.name || k.id}</button></div>`) : 'None'],
      ['Tools', tools.length ? html`<button type="button" class="link" aria-haspopup="dialog" @click=${() => on.tools(false)}>${plural(tools.length, 'tool')}</button>` : 'None: it can only talk'],
      ['Tools on request', onRequest.length ? html`<button type="button" class="link" aria-haspopup="dialog" @click=${() => on.tools(true)}>${plural(onRequest.length, 'tool')}</button>` : ''],
      ['Context given', h.context ? text('Context given', 'About the asker and the place.', h.context) : ''],
      ['Brief', h.brief ? text('Brief', 'Inferred from the person\'s earlier requests.', h.brief) : ''],
      ['Built-in instructions', h.instructions ? text('Built-in instructions', 'The same for every session of this kind.', h.instructions) : ''],
    ])}`;
}

function paneView(d: State, on: Handlers) {
  return html`<div class="pane-in">
    <section aria-labelledby="facts-title">${sectionHead('This session', null, { id: 'facts-title' })}${factsView(d, on)}</section>
    ${filesView(d)}
    ${peopleView(d)}
    ${reachView(d)}
    <section aria-labelledby="setup-title">${sectionHead('How it was set up', null, { id: 'setup-title' })}${setupView(d, on)}</section>
  </div>`;
}

// A sheet is outside the page's element, so its content names the page whose stylesheet styles it.
const longText = (text: string) => html`<pre class="output mono as-written" tabindex="0">${text}</pre>`;

function refusedView(err: unknown, on: Handlers) {
  const head = pageHead({ title: 'Session', back: backLink() });
  const missing = err instanceof api.ApiError && err.status === 403 && isRecord(err.data) && api.fromServer<AccessGrant | undefined>(err.data.missing);
  if (missing) {
    return html`${head}${message({
      kind: 'lock', title: 'This session was shared with you, but it is out of your reach',
      note: `It has used ${missingText(missing)}, which your access does not include. An access admin can give you these; the person who shared the session cannot.`,
    })}`;
  }
  if (err instanceof api.ApiError && err.status === 404) {
    return html`${head}${message({
      kind: 'find', title: 'There is no such session, or you may not see it',
      note: 'It may have been removed, or it was never shared with you.',
      action: html`<a class="button" href="/ui/sessions">All sessions</a>`,
    })}`;
  }
  return html`${head}${couldNotLoad({ title: 'The session could not be read', error: err, note: 'Sessions keep running.', retry: on.reload })}`;
}

export default {
  async mount(ctx: PageContext) {
    const id = ctx.params.id ?? '';
    const d: State = {
      record: null, error: null,
      transcript: new Transcript(), confirmations: [], answered: new Set(), answering: '', ranOut: [],
      polls: 0, failures: 0, timer: 0, done: false, final: false, synced: false,
      inference: { count: 0, busy: false, shown: new Set(), route: null, plan: null },
      stream: null, live: false, polling: false, cut: false, people: null, hasDevice: false, harnessBusy: false,
      presence: { state: 'here', at: 0, idle: 0 },
      notice: null, lostAt: 0, sending: false, sendError: '', sent: [],
      namer: toolNamer([]), reach: new Map(),
    };
    const confirm = confirmer(() => draw());

    function draw() {
      if (d.error) { ctx.render(html`<main class="page">${refusedView(d.error, on)}</main>`); return }
      const s = d.record;
      if (!s) { ctx.render(html`<main class="page">${pageHead({ title: 'Session', back: backLink() })}${loading('the session', 3)}</main>`); return }
      const asks = openAsks(d);
      const mine = asks.filter(c => isMe({ id: c.speaker }));
      const others = asks.filter(c => !isMe({ id: c.speaker }));
      ctx.render(html`<main class="page">
        ${d.notice ? notice({
          kind: d.notice.kind || 'alert', text: d.notice.text,
          action: d.notice.retry ? html`<button type="button" class="button" @click=${pollNow}>Try now</button>` : nothing,
        }) : nothing}
        ${pageHead({
          title: s.title || 'Untitled session', back: backLink(), actions: headActions(d, on, confirm),
          note: html`<span class="status-line small" aria-live="polite">${statusLine(d, asks)}</span>`,
        })}
        ${s.detail && !isOpen(s.state) ? message({ kind: 'alert', title: s.state === 'failed' ? 'Why it failed' : 'How it ended', note: s.detail }) : nothing}
        ${transcriptPart(d, on)}
        ${repeat(others, c => c.id, c => waitsView(d, c))}
        ${repeat(mine, c => c.id, c => gateView(d, c, on))}
        ${d.ranOut.length ? html`<div class="watch">${d.ranOut.map(ranOutView)}</div>` : nothing}
        ${queueView(d, on)}
        ${writeView(d, on)}
      </main>
      <aside class="pane" aria-label="About this session">${paneView(d, on)}</aside>`);
    }

    function setNotice(next: Notice | null) {
      if ((d.notice && d.notice.text) === (next && next.text)) return;
      d.notice = next;
      draw();
    }

    function setLost(reason: string) {
      if (!d.lostAt) d.lostAt = Date.now();
      const why = capital(reason);
      setNotice({ text: `Live updates stopped at ${clock(d.lostAt)}. ${why}${/[.!?]$/.test(why) ? '' : '.'} Trying again.`, retry: d.polling });
    }

    function setFound() {
      d.lostAt = 0;
      if (d.notice && !d.cut) setNotice(null);
    }

    function adopt(rec: Held) {
      d.record = rec;
      ctx.title(rec.title || 'Session');
      for (const p of [rec.turn, ...(rec.pending || [])]) {
        if (p && p.key) d.transcript.setPrompt(p.key, p.original || p.text, p.speaker);
      }
      // Before the first events are in, a request the record names would be listed ahead of the earlier ones.
      if (d.synced && rec.turn && rec.turn.key) d.transcript.expect(rec.turn.key, rec.turn.at);
      d.sent = d.sent.filter(x => !knows(d, x.key) && Date.now() - x.at < SENT_KEPT_MS);
    }

    function setConfirmations(list: Confirmation[] | null | undefined) {
      const next = list || [];
      const mineOf = (all: Confirmation[]) => all.filter(c => isMe({ id: c.speaker })).map(c => c.id).join(' ');
      const gone = d.confirmations.filter(c => isMe({ id: c.speaker }) && !d.answered.has(c.id) && !next.some(n => n.id === c.id));
      const late = gone.filter(c => deadlineOf(c) && Date.now() >= deadlineOf(c) - LATE_SLACK_MS);
      if (late.length) d.ranOut = late.map(c => ({ tool: c.tool, until: deadlineOf(c) }));
      const changed = mineOf(d.confirmations) !== mineOf(next);
      for (const c of next) {
        const left = deadlineOf(c) - Date.now();
        if (left > 0 && !d.confirmations.some(x => x.id === c.id)) ctx.later(left + 1000, () => { if (ctx.alive()) draw() });
      }
      d.confirmations = next;
      if (changed) questions.refresh().catch(() => {});
    }

    function addEvents(events: SessionsEvent[] | null | undefined) {
      const main = document.querySelector('#view main');
      const end = main ? main.getBoundingClientRect().bottom : 0;
      const follows = end <= window.innerHeight + NEAR_END_PX && (end >= window.innerHeight - NEAR_END_PX || window.scrollY === 0);
      const added = d.transcript.add(events);
      const first = !d.synced;
      d.synced = true;
      if (first && d.record && d.record.turn && d.record.turn.key) d.transcript.expect(d.record.turn.key, d.record.turn.at);
      if (!added && !first) return added;
      draw();
      if (added && follows && main) window.scrollTo(0, Math.max(0, main.getBoundingClientRect().bottom + window.scrollY - window.innerHeight));
      return added;
    }

    async function refreshRecord() {
      const rec = await api.get(to('/api/sessions/{id}', { id }));
      if (!ctx.alive()) return;
      adopt(rec);
      draw();
    }

    async function refreshConfirmations() {
      const r = await api.get(to('/api/sessions/{id}/confirmations', { id }));
      if (!ctx.alive()) return;
      setConfirmations(r.confirmations);
      draw();
    }

    async function syncInference() {
      if (!d.record) return;
      const want = d.record.inferences || 0;
      if (d.inference.busy) return;
      const shown = d.transcript.turns.length;
      let read = false;
      if (want !== d.inference.count && mayInspect(d.record)) {
        d.inference.busy = true;
        try {
          const r = await api.get(to('/api/sessions/{id}/inference', { id }));
          if (!ctx.alive()) return;
          for (const rec of r.inference || []) {
            if (!rec.prompt || d.inference.shown.has(rec.id)) continue;
            d.inference.shown.add(rec.id);
            d.transcript.attach(rec.prompt, rec, rec.at);
            if ((rec.task === 'plan' || rec.task === 'route') && !d.inference[rec.task]) d.inference[rec.task] = rec;
          }
          d.inference.count = want;
          read = true;
        } catch (err) {
          if (err instanceof api.ApiError && (err.status === 403 || err.status === 404)) d.inference.count = want;
        } finally {
          d.inference.busy = false;
        }
        if (!ctx.alive()) return;
      }
      if (d.final) d.transcript.settle();
      if (read || d.transcript.turns.length !== shown) draw();
    }

    async function tick() {
      if (!d.polling || !ctx.alive() || !d.record) return;
      let delay = POLL_IDLE_MS;
      if (document.visibilityState === 'visible') {
        try {
          const wasRunning = d.transcript.running;
          const r = await api.get(to('/api/sessions/{id}/events', { id }, { after: d.transcript.lastSeq }));
          if (!ctx.alive()) return;
          const added = addEvents(r.events);
          if (!isOpen(r.state)) d.final = true;
          d.polls++;
          const boundary = wasRunning !== d.transcript.running;
          if (r.state !== d.record.state || boundary || (added && !d.record.harness) || d.polls % 5 === 0) await refreshRecord();
          if (!ctx.alive()) return;
          if (isOpen(d.record.state) || d.confirmations.length) await refreshConfirmations();
          if (!ctx.alive()) return;
          syncInference();
          setFound();
          d.failures = 0;
          if (!isOpen(d.record.state) && !added) { d.done = true; return }
          delay = d.transcript.running || d.record.turn || d.record.state === 'starting' ? POLL_RUNNING_MS : POLL_IDLE_MS;
        } catch (err) {
          if (!ctx.alive()) return;
          if (err instanceof api.ApiError && err.status === 404) {
            d.done = true;
            d.cut = true;
            setNotice({ kind: 'lock', text: 'The session is no longer available to you.' });
            return;
          }
          d.failures++;
          setLost(errorText(err));
          delay = Math.min(30000, POLL_RUNNING_MS * 2 ** d.failures);
        }
      }
      clearTimeout(d.timer);
      d.timer = ctx.later(delay, tick);
    }

    function pollNow() {
      clearTimeout(d.timer);
      d.polling = true;
      d.done = false;
      tick();
    }

    // After something the person did here: a live stream brings the change by itself, polling is asked at once.
    const nudge = () => { if (d.polling) pollNow() };

    function sendPresence(next: string) {
      if (!d.live) return;
      d.presence.state = next;
      d.presence.at = Date.now();
      api.post(to('/api/sessions/{id}/presence', { id }), { state: next }).catch(() => {});
    }

    function restPresence() {
      clearTimeout(d.presence.idle);
      if (d.presence.state === 'drafting') sendPresence('here');
    }

    async function loadHarness() {
      if (d.harnessBusy) return;
      d.harnessBusy = true;
      try {
        const rec = await api.get(to('/api/sessions/{id}', { id }));
        if (!ctx.alive() || !rec.harness || !d.record) return;
        d.record = { ...d.record, harness: rec.harness, harness_by: rec.harness_by };
        draw();
      } catch {
        /* the next session frame asks again */
      } finally {
        d.harnessBusy = false;
      }
    }

    function onFrame({ event, data }: Frame) {
      if (!ctx.alive() || !d.record) return;
      switch (event) {
        case 'session': {
          const { has_harness: hasHarness, harness_by: harnessBy, ...rec } = data || {};
          // The stream never carries the harness; harness_by moves whenever it is set or replaced, so the two stay as read together.
          const stale = hasHarness && (!d.record.harness || harnessBy !== d.record.harness_by);
          adopt({ ...rec, harness: d.record.harness, harness_by: d.record.harness_by });
          if (!isOpen(d.record.state)) d.final = true;
          draw();
          if (stale) loadHarness();
          syncInference();
          break;
        }
        case 'events': {
          const wasRunning = d.transcript.running;
          addEvents(data && data.events);
          if (wasRunning !== d.transcript.running) syncInference();
          break;
        }
        case 'confirmations':
          setConfirmations(data && data.confirmations);
          addEvents([]);
          draw();
          break;
        case 'presence':
          d.people = (data && data.people) || [];
          draw();
          break;
        case 'bye':
          d.live = false;
          d.stream = null;
          if (data && data.reason === 'full') { pollNow(); break }
          d.done = true;
          d.people = null;
          if (data && data.reason === 'access') {
            d.cut = true;
            d.record = { ...d.record, may_ask: false, may_share: false };
            d.notice = null;
            setNotice({ kind: 'lock', text: 'This session is no longer shared with you.' });
            break;
          }
          d.final = true;
          refreshRecord().then(() => { if (ctx.alive()) syncInference() }).catch(() => {});
          break;
      }
    }

    function onStreamStatus(next: StreamStatus) {
      if (!ctx.alive()) return;
      d.live = next === 'live';
      if (next === 'live') {
        setFound();
      } else if (next === 'retrying') {
        setLost('The connection was lost.');
      } else {
        d.stream = null;
        d.people = null;
        draw();
        pollNow();
      }
    }

    // The link to the app is offered only to someone who has it: a person with at least one linked device.
    async function findDevice() {
      const app = state.settings && state.settings.desktop;
      if (!app || !app.signin) return;
      try {
        const r = await api.get('/api/desktop/devices');
        if (!ctx.alive() || !(r.devices || []).length) return;
        d.hasDevice = true;
        draw();
      } catch {
        /* the link is simply not offered */
      }
    }

    function onVisible() {
      const visible = document.visibilityState === 'visible';
      if (d.live) {
        clearTimeout(d.presence.idle);
        sendPresence(visible ? 'here' : 'away');
      } else if (visible && d.polling && !d.done) {
        pollNow();
      }
    }

    const on: Handlers = {
      reload: () => ctx.reload(),
      fold(key, open) {
        d.transcript.folds.set(key, open);
        draw();
      },
      async answer(c, approve) {
        d.answering = c.id;
        draw();
        let settled = '';
        try {
          settled = await questions.answer({ session: id, id: c.id }, approve);
        } catch (err) {
          if (!(err instanceof api.ApiError) || err.status !== 404) throw err;
          questions.refresh().catch(() => {});
        } finally {
          d.answering = '';
          if (ctx.alive()) draw();
        }
        if (!ctx.alive()) return;
        d.answered.add(c.id);
        toast(settled ? questions.settledText(settled, approve) : 'That question is no longer open.');
        draw();
        if (d.polling) pollNow();
        else refreshConfirmations().catch(() => {});
      },
      stop() {
        confirm.ask('stop', {
          title: 'Stop this request?',
          note: 'The request in progress is interrupted. The session stays open and can take another request.',
          yes: 'Stop the request',
          no: 'Let it run',
          run: async () => {
            try {
              const out = await api.post(to('/api/sessions/{id}/stop', { id }));
              if (!ctx.alive() || !d.record) return;
              if (out && out.stopping === false) {
                toast('Nothing to stop: the request had already ended.');
              } else {
                d.record = { ...d.record, stop: d.record.stop || true };
                toast('Stop requested. The request ends at its next step.');
              }
              nudge();
            } catch (err) {
              toastError(err, 'The request was not stopped.');
            }
          },
        });
      },
      openWindow() {
        const path = sessionPath(id);
        if (desktop && path) desktop.openWindow(path + '?window=session');
      },
      share: () => openShare(id, share => {
        if (!ctx.alive() || !d.record) return;
        d.record = { ...d.record, share };
        draw();
        nudge();
      }, ctx.alive),
      async withdraw(p) {
        const out = await api.del(to('/api/sessions/{id}/prompts/{key}', { id, key: p.key }));
        if (!ctx.alive() || !d.record) return;
        if (out && out.withdrawn === false) {
          toast('That request is no longer waiting: it has started or was already removed.');
        } else {
          d.record = { ...d.record, pending: (d.record.pending || []).filter(x => x.key !== p.key) };
          toast(isMe(p.speaker) ? 'Your request was withdrawn' : 'The request was removed');
        }
        draw();
        nudge();
      },
      async send(event) {
        event.preventDefault();
        const box = find(formOf(event), 'textarea', HTMLTextAreaElement);
        const text = box.value.trim();
        if (!text) { box.focus(); return }
        if (d.sending) return;
        d.sending = true;
        d.sendError = '';
        draw();
        try {
          const out = await api.post(to('/api/sessions/{id}/prompts', { id }), { text });
          if (!ctx.alive()) return;
          if (out && out.prompt) {
            rememberPrompt(out.prompt, text);
            d.transcript.setPrompt(out.prompt, text, state.me);
            d.sent.push({ key: out.prompt, text, at: Date.now() });
          }
          box.value = '';
          grow(box);
          d.ranOut = [];
          restPresence();
          nudge();
        } catch (err) {
          if (!ctx.alive()) return;
          d.sendError = startError(err);
        } finally {
          d.sending = false;
          if (ctx.alive()) draw();
        }
      },
      typing(event) {
        if (event.target instanceof HTMLElement) grow(event.target);
        if (d.sendError) { d.sendError = ''; draw() }
        if (!d.live) return;
        clearTimeout(d.presence.idle);
        d.presence.idle = window.setTimeout(() => { if (ctx.alive()) restPresence() }, DRAFTING_IDLE_MS);
        if (d.presence.state !== 'drafting' || Date.now() - d.presence.at >= DRAFTING_EVERY_MS) sendPresence('drafting');
      },
      async copyId() {
        await copyText(id);
        toast('The session ID was copied');
      },
      skill(k) {
        openSheet({ title: k.name || k.id, note: k.description || '', wide: true, view: () => (k.body ? longText(k.body) : none('The text of this skill is not in the record.')) });
      },
      skills() {
        const skills = d.record?.harness?.skills || [];
        openSheet({
          title: 'Skills offered', note: `${plural(skills.length, 'skill')}. The session reads the text of one when the work calls for it.`, wide: true,
          view: () => table({
            label: 'Skills offered to the session', rows: skills, key: k => k.id,
            columns: [
              { name: 'Skill', head: true, width: '240px', cell: k => k.name || k.id },
              { name: 'What it is for', cell: k => k.description },
            ],
          }),
        });
      },
      text(title, note, body) {
        openSheet({ title, note, wide: true, view: () => longText(body) });
      },
      tools(onRequest) {
        const h = d.record && d.record.harness;
        const tools = (h && (onRequest ? h.on_request : h.tools)) || [];
        openSheet({
          title: onRequest ? 'Tools on request' : 'Tools offered', wide: true,
          note: onRequest
            ? `${plural(tools.length, 'tool')} the opening request did not seem to need. The session looks one up and calls it when it does.`
            : `${plural(tools.length, 'tool')}, each within what the person may reach.`,
          view: () => table({
            label: onRequest ? 'Tools the session has on request' : 'Tools offered to the session', rows: tools, key: t => t,
            columns: [
              { name: 'Tool', head: true, cell: t => html`<span class="code">${t}</span>` },
              { name: 'What it does', cell: t => d.namer(GATEWAY + t).name },
              { name: 'Integration', width: '160px', cell: t => d.namer(GATEWAY + t).place },
            ],
          }),
        });
      },
    };

    ctx.later(150, () => { if (!d.record && !d.error) draw() });
    try {
      const rec = await api.get(to('/api/sessions/{id}', { id }));
      if (!ctx.alive()) return;
      for (const [key, text] of Object.entries(rememberedPrompts())) d.transcript.setPrompt(key, text, state.me);
      adopt(rec);
    } catch (err) {
      if (!ctx.alive()) return;
      d.error = err;
      draw();
      return;
    }
    draw();
    api.swr('/api/integrations', r => {
      if (!ctx.alive() || r.error) return;
      const cards = Array.isArray(r.data) ? r.data : [];
      d.namer = toolNamer(cards);
      d.reach = policyCards(cards);
      draw();
    }).catch(() => {});
    if (desktop) desktop.viewing(id);
    else findDevice();
    document.addEventListener('visibilitychange', onVisible);
    ctx.onLeave(() => {
      document.removeEventListener('visibilitychange', onVisible);
      clearTimeout(d.presence.idle);
      if (d.stream) d.stream.close();
      if (desktop) desktop.viewing(null);
    });
    d.stream = openStream(to('/api/sessions/{id}/stream', { id }), { after: d.transcript.lastSeq, onFrame, onStatus: onStreamStatus });
  },
};
