import * as api from '../api.js';
import { to } from '../api.js';
import type { ApiError } from '../api.js';
import type { ModelOption, SessionsSummary as Summary } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { valueOf } from '../dom.js';
import { html, nothing, repeat, live } from '../view.js';
import { state, hasRole } from '../state.js';
import { sessionPath, utcDay, fmtDay, fmtTime, fmtSpan, fmtInt, plural, hasTime } from '../format.js';
import * as questions from '../lib/questions.js';
import { nameOf, subjectId } from '../lib/people.js';
import { isGroup } from '../lib/share.js';
import { SESSION_KINDS, kindName, endReason } from '../lib/sessions.js';
import { pageHead, sectionHead } from '../parts/layout.js';
import { loading, couldNotLoad, none, noMatch } from '../parts/states.js';
import { asker } from '../parts/ask.js';
import { table } from '../parts/table.js';
import { pageOf, pager } from '../parts/pager.js';
import { select, search } from '../parts/fields.js';
import { status, statusBlock } from '../parts/marks.js';
import { person, faces, ago } from '../parts/people.js';

const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const POLL_LIST_MS = 10000;
const DAY_MS = 86400000;
const DAYS_FIRST = 3;
const DAYS_MORE = 4;
const DAYS_MOST = 31;
const FILTERS_FROM = 8;
const DAY_RE = /^\d{4}-\d{2}-\d{2}$/;
const ENDED_COLUMNS = 4;

/** What reading the sessions that ended on a day gave. */
type Day = { rows: Summary[]; error?: undefined } | { error: ApiError; rows?: undefined };

interface State {
  models: ModelOption[];
  /** The open sessions of the person, or of everyone for a state viewer; null until they are read. */
  open: Summary[] | null;
  /** The open sessions other people shared with the person. */
  shared: Summary[];
  openError: ApiError | null;
  /** The days read so far, by the day as YYYY-MM-DD. */
  days: Map<string, Day>;
  /** The newest day shown. */
  from: string;
  /** How many days are shown. */
  count: number;
  /** The page of rows shown of a day, for each day that was moved past its first one. */
  pages: Map<string, number>;
  find: string;
  kind: string;
}

interface Handlers {
  find: (value: string) => void;
  kind: (value: string) => void;
  clear: () => void;
  reload: () => void;
  day: (day: string) => void;
  page: (day: string, at: number) => void;
  more: () => void;
  pickDay: (event: Event) => void;
}

const newest = (a: Summary, b: Summary) => String(b.created_at).localeCompare(String(a.created_at));
const lastEnded = (a: Summary, b: Summary) => String(b.ended_at).localeCompare(String(a.ended_at));
const shiftDay = (day: string, by: number) => new Date(new Date(`${day}T00:00:00Z`).getTime() + by * DAY_MS).toISOString().slice(0, 10);

function dayName(day: string) {
  const date = `${day}T00:00:00Z`;
  const word = day === utcDay() ? 'Today' : day === utcDay(-1) ? 'Yesterday' : WEEKDAYS[new Date(date).getUTCDay()];
  return `${word}, ${fmtDay(date)}`;
}

function whoLine(x: Summary) {
  if (x.kind === 'console' || x.kind === 'thread') {
    const where = x.kind === 'thread' ? 'in Slack' : 'in this console';
    return state.me && x.opener === state.me.id ? `You, ${where}` : html`${person(x.opener, x.opener_name)}, ${where}`;
  }
  return html`${kindName(x.kind)}${x.opener_name ? html`, as ${x.opener_name}` : nothing}`;
}

function nameCell(x: Summary) {
  const href = sessionPath(x.id);
  const title = x.title || 'Untitled session';
  return html`<div class="title">${href ? html`<a href=${href}>${title}</a>` : title}</div><div class="dim small">${whoLine(x)}</div>`;
}

const sharedWith = (x: Summary) => faces((x.share || []).map(e => ({ id: subjectId(e.subject), name: e.label || '', group: isGroup(e.subject) })));

function statusCell(x: Summary, asked: Set<string>) {
  const why = endReason(x.reason);
  switch (x.state) {
    case 'starting': return statusBlock('working', 'Starting', 'Waiting for its pod');
    case 'live': return asked.has(x.id) ? status('waiting', 'Waiting on you') : status('working', 'Open');
    case 'done': return statusBlock('done', 'Ended', why);
    case 'failed': return statusBlock('failed', 'Failed', why);
  }
  return status('paused', x.state || 'Unknown');
}

function openTable(rows: Summary[], label: string, asked: Set<string>) {
  return table({
    label,
    rows,
    key: x => x.id,
    columns: [
      { name: 'Session', head: true, cell: nameCell },
      { name: 'Status', width: '190px', cell: x => statusCell(x, asked) },
      { name: 'Shared with', width: '112px', cell: sharedWith },
      { name: 'Started', width: '104px', num: true, cell: x => ago(x.created_at) },
    ],
  });
}

function filtersView(s: State, on: Handlers, total: number, kinds: string[]) {
  if (total < FILTERS_FROM && !s.find && !s.kind) return nothing;
  return html`<div class="filters">
    ${search({ label: 'Find a session', value: s.find, onInput: on.find, placeholder: 'Find by title or person' })}
    ${select({ label: 'Kind', value: s.kind, options: [['', 'All kinds'], ...kinds.map(k => [k, kindName(k)])], onChange: on.kind })}
  </div>`;
}

function openView(s: State, on: Handlers, rows: Summary[], asked: Set<string>) {
  const everyone = hasRole('state_viewer');
  const filtered = !!(s.find || s.kind);
  const head = (note: string | null) => sectionHead('Open', note, { id: 'open-title' });
  if (!s.open) {
    return html`<section aria-labelledby="open-title">${head(null)}${s.openError
      ? couldNotLoad({ title: 'The open sessions could not be listed', error: s.openError, note: 'Sessions keep running.', retry: on.reload })
      : loading('open sessions', 3)}</section>`;
  }
  const note = s.open.length ? `${fmtInt(s.open.length)} open${everyone ? ', from everyone' : ''}` : null;
  return html`<section aria-labelledby="open-title">
    ${head(note)}
    ${rows.length ? openTable(rows, 'Open sessions', asked)
      : none(filtered && s.open.length ? 'No open session matches.' : everyone ? 'No session is open right now.' : 'You have no open session. Ask above, or mention arbetern in Slack.')}
  </section>`;
}

function sharedView(rows: Summary[], asked: Set<string>) {
  if (!rows.length) return nothing;
  return html`<section aria-labelledby="shared-title">
    ${sectionHead('Shared with you', `${fmtInt(rows.length)} open`, { id: 'shared-title' })}
    ${openTable(rows, 'Open sessions shared with you', asked)}
  </section>`;
}

function endedRow(x: Summary) {
  const lasted = hasTime(x.created_at) && hasTime(x.ended_at) ? fmtSpan(new Date(x.ended_at ?? '').getTime() - new Date(x.created_at).getTime()) : '';
  return html`<tr>
    <th scope="row">${nameCell(x)}</th>
    <td>${statusCell(x, new Set())}</td>
    <td>${sharedWith(x)}</td>
    <td class="num">${fmtTime(x.ended_at)}${lasted ? html`<div class="dim">after ${lasted}</div>` : nothing}</td>
  </tr>`;
}

function dayRows(s: State, on: Handlers, day: string, shown: Summary[]) {
  const got = s.days.get(day);
  const wide = (body: unknown) => html`<tr><td colspan=${ENDED_COLUMNS}>${body}</td></tr>`;
  if (!got) return wide(loading(`the sessions of ${dayName(day)}`, 1));
  if (got.error) return wide(couldNotLoad({ title: 'The sessions of this day could not be listed', error: got.error, retry: () => on.day(day) }));
  if (!shown.length) return wide(html`<span class="dim">${got.rows.length ? 'No session of this day matches.' : 'No session ended on this day.'}</span>`);
  return repeat(shown, x => x.id, endedRow);
}

function dayView(s: State, on: Handlers, day: string, matches: (x: Summary) => boolean) {
  const page = pageOf((s.days.get(day)?.rows || []).filter(matches), s.pages.get(day));
  const headId = `ended-${day}`;
  const pages = pager(page, { label: `Pages of ${dayName(day)}`, headId, onPage: at => on.page(day, at) });
  return html`<tbody>
    <tr class="day">
      <th id=${headId} scope="rowgroup">${dayName(day)}${page.total ? html`<span class="dim">${plural(page.total, 'session')}</span>` : nothing}</th>
      <td colspan=${ENDED_COLUMNS - 1} aria-live="polite">${pages}</td>
    </tr>
    ${dayRows(s, on, day, page.rows)}
    ${pages === nothing ? nothing : html`<tr class="day-end"><td colspan=${ENDED_COLUMNS}>${pages}</td></tr>`}
  </tbody>`;
}

function endedView(s: State, on: Handlers, days: string[], matches: (x: Summary) => boolean) {
  const today = utcDay();
  const tools = html`${s.from !== today ? html`<a class="link" href="/ui/sessions">Back to today</a>` : nothing}
    <label class="day-pick small"><span class="dim">Newest day shown (UTC)</span>
      <input class="field" type="date" max=${today} .value=${live(s.from)} @change=${on.pickDay}></label>`;
  return html`<section aria-labelledby="ended-title">
    ${sectionHead('Ended', 'By the day they ended', { id: 'ended-title', end: tools })}
    <table class="table ended" aria-labelledby="ended-title">
      <colgroup><col><col class="col-status"><col class="col-shared"><col class="col-time"></colgroup>
      <thead><tr>
        <th scope="col"><span class="column-name">Session</span></th>
        <th scope="col"><span class="column-name">Outcome</span></th>
        <th scope="col"><span class="column-name">Shared with</span></th>
        <th scope="col" class="num"><span class="column-name">Ended (UTC)</span></th>
      </tr></thead>
      ${repeat(days, day => day, day => dayView(s, on, day, matches))}
    </table>
    ${s.count < DAYS_MOST
      ? html`<p class="more-days"><button type="button" class="button" @click=${on.more}>Show ${DAYS_MORE} earlier days</button></p>`
      : html`<p class="more-days small dim">For a day before these, pick it above.</p>`}
  </section>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      models: [],
      open: null, shared: [], openError: null,
      days: new Map(),
      from: utcDay(), count: DAYS_FIRST, pages: new Map(),
      find: '', kind: '',
    };
    const ask = asker({ draw: () => draw(), go: ctx.go, alive: ctx.alive, onFail: () => loadOpen() });

    const shownDays = () => Array.from({ length: s.count }, (_, i) => shiftDay(s.from, -i));

    function matches(x: Summary) {
      if (s.kind && x.kind !== s.kind) return false;
      const q = s.find.trim().toLowerCase();
      return !q || `${x.title || ''} ${nameOf(x.opener, x.opener_name)}`.toLowerCase().includes(q);
    }

    function draw() {
      const days = shownDays();
      const everyone = hasRole('state_viewer');
      const asked = new Set(questions.list().map(q => q.session));
      const loaded = [...(s.open || []), ...s.shared, ...days.flatMap(day => s.days.get(day)?.rows || [])];
      const kinds = SESSION_KINDS.filter(k => loaded.some(x => x.kind === k));
      const open = (s.open || []).filter(matches);
      const shared = s.shared.filter(matches);
      const nothingMatches = (s.find || s.kind) && loaded.length && !loaded.some(matches);
      ctx.render(html`<main class="page">
        ${ask.view(s.models, { hint: 'Enter starts it, Shift+Enter adds a line. It can only reach what you can.' })}
        ${pageHead({ title: 'Sessions', note: everyone ? 'As a state viewer you see everyone\'s sessions.' : 'The sessions you opened and the ones shared with you.' })}
        ${filtersView(s, on, loaded.length, kinds)}
        ${nothingMatches
          ? noMatch({ title: 'No session matches', note: 'Nothing among the open sessions and the days shown has that title, person or kind.', clear: on.clear })
          : html`${openView(s, on, open, asked)}${sharedView(shared, asked)}${endedView(s, on, days, matches)}`}
      </main>`);
    }

    const loadOpen = () => api.swr('/api/sessions', r => {
      if (!ctx.alive()) return;
      s.openError = r.error || null;
      if (!r.error) {
        s.open = (r.data.sessions || []).slice().sort(newest);
        s.shared = (r.data.shared || []).slice().sort(newest);
      }
      draw();
    }).catch(() => {});

    const loadDay = (day: string) => api.swr(to('/api/sessions', { day }), r => {
      if (!ctx.alive()) return;
      if (r.error) {
        if (!s.days.get(day)?.rows) s.days.set(day, { error: r.error });
      } else {
        // A session shared with the person is listed apart from the others; the day it ended on shows both.
        s.days.set(day, { rows: [...(r.data.sessions || []), ...(r.data.shared || [])].sort(lastEnded) });
      }
      draw();
    }).catch(() => {});

    const loadDays = () => shownDays().filter(day => !s.days.has(day)).forEach(loadDay);

    function readAddress() {
      const asked = ctx.query.get('day') || '';
      s.from = DAY_RE.test(asked) && asked <= utcDay() ? asked : utcDay();
      s.count = DAYS_FIRST;
      s.pages.clear();
    }

    function narrow(by: Partial<Pick<State, 'find' | 'kind'>>) {
      Object.assign(s, by);
      s.pages.clear();
      draw();
    }

    const on: Handlers = {
      find: value => narrow({ find: value }),
      kind: value => narrow({ kind: value }),
      clear: () => narrow({ find: '', kind: '' }),
      reload() { s.openError = null; draw(); loadOpen() },
      day(day) { s.days.delete(day); draw(); loadDay(day) },
      page(day, at) { s.pages.set(day, at); draw() },
      more() {
        s.count = Math.min(DAYS_MOST, s.count + DAYS_MORE);
        draw();
        loadDays();
      },
      pickDay(event) {
        const day = valueOf(event);
        if (!DAY_RE.test(day)) return;
        ctx.go(day >= utcDay() ? '/ui/sessions' : `/ui/sessions?day=${day}`);
      },
    };

    readAddress();
    draw();
    loadOpen();
    loadDays();
    api.swr('/api/models', r => {
      if (!ctx.alive() || r.error) return;
      s.models = (r.data && r.data.models) || [];
      draw();
    }).catch(() => {});
    ctx.onRoute(() => {
      readAddress();
      draw();
      loadDays();
    });
    ctx.onLeave(questions.onChange(() => { if (ctx.alive()) draw() }));
    ctx.every(POLL_LIST_MS, () => {
      loadOpen();
      if (shownDays().includes(utcDay())) loadDay(utcDay());
    });
  },
};
