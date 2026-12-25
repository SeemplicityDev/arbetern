import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { CommandsPersonFacts, CommandsUserContextMetrics, CommandsUserContextTurn, MeAnswer, MeContextAnswer } from '../api.gen.js';
import { own } from '../data.js';
import type { PageContext } from '../router.js';
import { html, nothing, repeat, trusted } from '../view.js';
import { fmtInt, fmtBytes, fmtDay, fmtDateTime, plural, hasTime, errorSentence } from '../format.js';
import { state, ROLE_LABELS, policyCards } from '../state.js';
import type { PolicyCard } from '../state.js';
import { isPersonId } from '../lib/people.js';
import { logo } from '../lib/logos.js';
import { renderMarkdownDoc, renderSlackMarkdown } from '../lib/markdown.js';
import { pageHead, sectionHead, facts, tabs, outLink, fold } from '../parts/layout.js';
import { table } from '../parts/table.js';
import type { Column } from '../parts/table.js';
import { search } from '../parts/fields.js';
import { loading, couldNotLoad, noMatch, firstUse, none, message } from '../parts/states.js';
import { person, face, ago } from '../parts/people.js';
import { rankBars } from '../parts/figures.js';
import { devicesPanel } from '../parts/devices.js';

const SUMMARY = '/ui/context';
const HISTORY = '/ui/context?tab=history';
const CONNECTOR = 'mcp:';
const SLACK_CHANNEL = 'https://slack.com/app_redirect?channel=';

/** Who is signed in, as far as the server has said. */
type Me = Partial<MeAnswer>;

/** What is remembered about the person; only anonymous without a sign-in. */
type Memory = Partial<MeContextAnswer>;

/** An integration and what the person may do with it. */
interface Reach {
  id: string;
  name: string;
  connector: boolean;
  /** Whether the person may read it or write to it. */
  may: boolean;
  write: boolean;
}

interface State {
  tab: 'summary' | 'history';
  query: string;
  /** The ids of the turns that are unfolded. */
  open: Set<string>;
  cards: Map<string, PolicyCard> | null;
  cardsError: ApiError | null;
  memory: Memory | null;
  memoryError: ApiError | null;
}

interface Handlers {
  query: (value: string) => void;
  clearQuery: () => void;
  toggle: (id: string) => void;
  retry: () => void;
}

const notCounted = html`<span class="dim">Not counted yet</span>`;

function whoView(me: Me) {
  const name = me.name || me.email || '';
  const groups = me.groups || [];
  return html`<section aria-labelledby="who-title">
    ${sectionHead('Who you are', null, { id: 'who-title' })}
    <div class="who">${face(me.id, name)}<div><div class="title">${person(me.id, name)}</div>${me.email ? html`<div class="small dim">${me.email}</div>` : nothing}</div></div>
    ${facts([
      ['Groups', groups.length ? groups.map((g, i) => html`${i ? ', ' : ''}${person(g)}`) : html`<span class="dim">None</span>`],
      ['Assistant', me.may_use === false ? 'You may not use it' : 'You may use it'],
    ])}
    ${me.may_use === false ? message({ kind: 'lock', title: 'Why you may not use the assistant', note: me.reason || 'The server gave no reason.' }) : nothing}
    <p class="small dim">This is what your sign-in resolved to. The access policy decides from it what you can reach.</p>
  </section>`;
}

function rolesView(me: Me) {
  const roles = me.roles || [];
  return html`<section class="wide" aria-labelledby="roles-title">
    ${sectionHead('Your roles', null, { id: 'roles-title' })}
    ${roles.length
      ? html`<dl class="roles">${roles.map(role => {
        const [label, what] = own(ROLE_LABELS, role) || [role, ''];
        return html`<dt>${label}</dt><dd class="small dim">${what}</dd>`;
      })}</dl>`
      : none('You hold no console role. You can use the assistant and read what your access allows.')}
  </section>`;
}

function reachRows(me: Me, cards: Map<string, PolicyCard>): Reach[] {
  const read = new Set((me.access && me.access.read) || []);
  const write = new Set((me.access && me.access.write) || []);
  const nameOf = (id: string) => {
    const card = cards.get(id);
    return card ? card.name : id.startsWith(CONNECTOR) ? id.slice(CONNECTOR.length) : id;
  };
  return [...new Set([...cards.keys(), ...read, ...write])]
    .map(id => ({ id, name: nameOf(id), connector: id.startsWith(CONNECTOR), may: read.has(id) || write.has(id), write: write.has(id) }))
    .sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }));
}

const REACH_COLUMNS: Column<Reach>[] = [
  { name: 'Integration', head: true, width: '46%', cell: r => html`<span class="reach-name">${logo(r.id)}<span>${r.name}${r.connector ? html` <span class="small dim">Connector</span>` : nothing}</span></span>` },
  { name: 'What you may do', cell: r => (r.write ? 'Read and write' : 'Read') },
];

function reachView(s: State, me: Me) {
  const head = html`${sectionHead('What you can reach', null, { id: 'reach-title' })}
    <p class="small dim lead">A session you open can never do more than this. Some writes also ask you to confirm first.</p>`;
  if (!s.cards && !s.cardsError) return html`<section aria-labelledby="reach-title">${head}${loading('what you can reach', 3)}</section>`;
  const rows = reachRows(me, s.cards || new Map());
  const granted = rows.filter(r => r.may);
  const rest = rows.filter(r => !r.may);
  return html`<section aria-labelledby="reach-title">${head}
    ${granted.length
      ? html`<div class="reach">${table({ label: 'Integrations you can reach', columns: REACH_COLUMNS, rows: granted, key: r => r.id })}</div>`
      : none('The access policy grants you no integration.')}
    ${rest.length ? html`<p class="small dim rest">No access to ${rest.map(r => r.name).join(', ')}.</p>` : nothing}
    ${s.cardsError ? html`<p class="small dim rest">The list of integrations could not be read, so those you can reach are shown by their id. ${errorSentence(s.cardsError)}</p>` : nothing}
  </section>`;
}

function storedUnder(ids: string[]) {
  const slack = ids.some(isPersonId);
  const other = ids.some(id => !isPersonId(id));
  if (slack && other) return 'Your Slack account and your email address';
  if (slack) return 'Your Slack account';
  return other ? 'Your email address' : '';
}

function memoryFacts(p: Memory) {
  const m: Partial<CommandsUserContextMetrics> = p.metrics || {};
  const who: CommandsPersonFacts = p.person || {};
  const counted = !!m.turns;
  const upTo = p.max_turns ? `, from up to ${fmtInt(p.max_turns)} turns` : '';
  return facts([
    ['Turns remembered', fmtInt((p.turns || []).length)],
    ['Active days', counted ? fmtInt(m.active_days) : notCounted],
    ['Turns a week', counted ? Number(m.per_week || 0).toFixed(1) : notCounted],
    ['First remembered', hasTime(m.first_seen) ? fmtDay(m.first_seen) : notCounted],
    ['Busiest hour (UTC)', counted ? `${String(m.busiest_hour || 0).padStart(2, '0')}:00` : notCounted],
    ['Stored', fmtBytes(p.bytes)],
    ['Kept', p.retention_days ? `${plural(p.retention_days, 'day')} after your last turn` : ''],
    ['Recalled', `${p.semantic ? 'By meaning' : 'The most recent first'}${upTo}`],
    ['Stored under', storedUnder(p.identities || [])],
    ['Your title', who.title],
    ['Your time zone', who.timezone],
  ]);
}

function channelRows(p: Memory) {
  return (p.metrics?.channels || []).map(c => ({
    count: c.count,
    name: c.label || outLink(SLACK_CHANNEL + encodeURIComponent(c.name), 'A channel arbetern cannot name'),
    note: c.label ? '' : c.note || 'This channel has no name yet.',
  }));
}

function summaryView(p: Memory) {
  const m: Partial<CommandsUserContextMetrics> = p.metrics || {};
  const stale = p.summary && p.summary_for && p.fingerprint && p.summary_for !== p.fingerprint;
  const channels = channelRows(p);
  const repos = m.repos || [];
  return html`<div class="split-columns memory-top">
      <div class="wide">
        ${p.summary
          ? html`<div class="prose summary">${p.summary.split(/\n\s*\n/).map(par => html`<p>${par.trim()}</p>`)}</div>
            <p class="small dim written">Written ${ago(p.summary_at, 'at a time not recorded')} from your turns${stale ? ' as they stood then' : ''}.</p>`
          : none(m.turns
            ? 'No written profile yet. The planner writes one from your turns in the background; a deployment without a planner has none.'
            : 'This profile has not been counted or written yet. The background pass counts it on its next run; the planner writes it, where there is one.')}
      </div>
      <div>${memoryFacts(p)}</div>
    </div>
    ${channels.length || repos.length ? html`<div class="split-columns memory-counts">
      ${channels.length ? html`<section aria-labelledby="channels-title">
        ${sectionHead('Channels', 'turns asked in each', { id: 'channels-title', sub: true })}
        ${rankBars({ label: 'Turns in each Slack channel', rows: channels, name: c => c.name, note: c => c.note, value: c => c.count })}
      </section>` : nothing}
      ${repos.length ? html`<section aria-labelledby="repos-title">
        ${sectionHead('Repositories', 'turns that named each', { id: 'repos-title', sub: true })}
        ${rankBars({ label: 'Turns that named each repository', rows: repos, name: r => r.name, value: r => r.count })}
      </section>` : nothing}
    </div>` : nothing}`;
}

function turnView(s: State, on: Handlers, t: CommandsUserContextTurn, places: Map<string, string | undefined>) {
  const open = s.open.has(t.id);
  const where = t.channel ? places.get(t.channel) || 'Slack' : 'Console';
  return html`<li class="turn">
    <div class="small dim">${fmtDateTime(t.at)}</div>
    <div class="turn-main">
      ${fold({ open, text: html`<span class="turn-asked ${t.question ? '' : 'dim'}">${t.question || 'No question was recorded'}</span>`, onToggle: () => on.toggle(t.id) })}
      ${open ? html`<div class="turn-more">
        ${t.question ? html`<p class="small dim">You asked</p><p class="turn-question as-written">${t.question}</p>` : nothing}
        <p class="small dim">arbetern answered</p>
        ${t.channel
          ? html`<div class="prose slack">${trusted(renderSlackMarkdown(t.answer || ''))}</div>`
          : html`<div class="prose">${trusted(renderMarkdownDoc(t.answer || ''))}</div>`}
      </div>` : nothing}
    </div>
    <div class="small dim turn-where">${where}</div>
  </li>`;
}

function historyView(s: State, on: Handlers, p: Memory) {
  const turns = p.turns || [];
  const q = s.query.trim().toLowerCase();
  const hits = turns.filter(t => !q || (t.question || '').toLowerCase().includes(q) || (t.answer || '').toLowerCase().includes(q));
  const places = new Map((p.metrics?.channels || []).filter(c => c.label).map((c): [string, string | undefined] => [c.name, c.label]));
  return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${search({ label: 'Search your turns', value: s.query, onInput: on.query })}
      <p class="count small dim" aria-live="polite">${hits.length === turns.length ? plural(turns.length, 'turn') : `${fmtInt(hits.length)} of ${plural(turns.length, 'turn')}`}</p>
    </form>
    ${hits.length
      ? html`<ul class="turns" aria-label="Remembered turns, the newest first">${repeat(hits, t => t.id, t => turnView(s, on, t, places))}</ul>`
      : noMatch({ title: 'No remembered turn matches', note: 'The search looks in what you asked and in what arbetern answered.', clear: on.clearQuery, clearLabel: 'Clear the search' })}`;
}

function memoryView(s: State, on: Handlers) {
  const head = sectionHead('What arbetern remembers about you', null, { id: 'memory-title' });
  const p = s.memory;
  let body: unknown;
  if (!p) {
    body = s.memoryError
      ? couldNotLoad({ title: 'What arbetern remembers could not be read', note: `${errorSentence(s.memoryError)} Nothing was lost; what you can reach above is not affected.`, retry: on.retry })
      : loading('what arbetern remembers', 3);
  } else if (p.anonymous) {
    body = message({ kind: 'lock', title: 'Sign in to see what arbetern remembers about you', note: 'Turns are kept for a person, and this request arrived without one.' });
  } else if (!(p.turns || []).length) {
    body = firstUse({
      title: 'Nothing is remembered yet',
      note: `Ask arbetern something in Slack or in a session and the turn appears here${p.retention_days ? `, kept for ${plural(p.retention_days, 'day')} after your last one` : ''}.`,
      action: html`<a class="button" href="/ui/sessions">Go to sessions</a>`,
    });
  } else {
    body = html`${tabs('What is remembered', [{ href: SUMMARY, name: 'Summary' }, { href: HISTORY, name: 'History', count: fmtInt((p.turns || []).length) }], s.tab === 'history' ? HISTORY : SUMMARY)}
      ${s.tab === 'history' ? historyView(s, on, p) : summaryView(p)}`;
  }
  return html`<section class="memory" aria-labelledby="memory-title">${head}${body}</section>`;
}

function pageView(s: State, on: Handlers, devices: ReturnType<typeof devicesPanel> | null) {
  const me: Me = state.me || {};
  return html`<main class="page">
    ${pageHead({ title: 'Profile', note: 'Who arbetern takes you for, what you can reach through it, and what it remembers about you.' })}
    <div class="split-columns about">${whoView(me)}${rolesView(me)}</div>
    ${reachView(s, me)}
    ${devices ? html`<section class="devices" aria-labelledby="devices-title">
      ${sectionHead('Your devices', 'signed in with the desktop app', { id: 'devices-title' })}
      ${devices.view()}
    </section>` : nothing}
    ${memoryView(s, on)}
  </main>`;
}

export default {
  mount(ctx: PageContext) {
    const tabOf = () => (ctx.query.get('tab') === 'history' ? 'history' : 'summary');
    const s: State = { tab: tabOf(), query: '', open: new Set(), cards: null, cardsError: null, memory: null, memoryError: null };
    const signin = state.settings.desktop && state.settings.desktop.signin === true;
    const draw = () => ctx.render(pageView(s, on, devices));
    const devices = signin ? devicesPanel(ctx, { draw }) : null;

    const loadCards = () => api.swr('/api/integrations', r => {
      if (!ctx.alive()) return;
      s.cardsError = r.error || null;
      if (!r.error) s.cards = policyCards(r.data);
      draw();
    });
    const loadMemory = (revalidate = false) => api.swr('/api/me/context', r => {
      if (!ctx.alive()) return;
      s.memoryError = r.error || null;
      if (!r.error) s.memory = r.data || {};
      draw();
    }, { revalidate });

    const on: Handlers = {
      query: value => { s.query = value; draw() },
      clearQuery: () => { s.query = ''; draw() },
      toggle: id => { if (!s.open.delete(id)) s.open.add(id); draw() },
      retry: () => loadMemory(true),
    };

    ctx.onRoute(() => { s.tab = tabOf(); draw() });
    draw();
    return Promise.all([loadCards(), loadMemory(), devices ? devices.load() : null]);
  },
};
