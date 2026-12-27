import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { GithubAutomatedPR, GithubOrigin, OriginSource } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing } from '../view.js';
import { fmtInt, plural, errorSentence } from '../format.js';
import { finder } from '../lib/search.js';
import { own } from '../data.js';
import { nameOf } from '../lib/people.js';
import { origin, pullTitle, pullStanding } from '../lib/pulls.js';
import { pageHead } from '../parts/layout.js';
import { table, sortRows, nextSort } from '../parts/table.js';
import type { Column, Sort } from '../parts/table.js';
import { search, select } from '../parts/fields.js';
import { loading, couldNotLoad, noMatch, firstUse, notice } from '../parts/states.js';
import { statusBlock } from '../parts/marks.js';
import { ago } from '../parts/people.js';

type Pull = GithubAutomatedPR;

interface State {
  /** Null until the first answer. */
  list: Pull[] | null;
  error: ApiError | null;
  query: string;
  standing: string;
  kind: string;
  sort: Sort | null;
}

interface Handlers {
  query: (value: string) => void;
  standing: (value: string) => void;
  kind: (value: string) => void;
  sort: (key: string) => void;
  clear: () => void;
  retry: () => void;
}

const POLL_MS = 30000;

const SOURCES: Record<OriginSource, string> = { slack: 'Slack', chat: 'Console', workflow: 'Workflow run', dashboard: 'Dashboard render', project: 'Project session' };
const KINDS = [['user', 'People'], ['workflow', 'Workflows'], ['dashboard', 'Dashboards'], ['project', 'Projects'], ['none', 'Not recorded']];
const STANDINGS = [['open', 'Open'], ['draft', 'Draft'], ['merged', 'Merged'], ['closed', 'Closed without a merge']];

const sourceWord = (key: string | undefined) => own(SOURCES, key) || key || '';
const keyOf = (p: Pull) => `${p.repo}#${p.number}`;

function kindOf(p: Pull) {
  const o = p.origin;
  return o && KINDS.some(([kind]) => kind === o.kind) ? o.kind : 'none';
}

function openedFor(p: Pull) {
  const o: Partial<GithubOrigin> = p.origin || {};
  return [o.kind === 'user' ? nameOf(o.id, o.name) : o.name, o.id];
}

const find = finder<Pull>([
  { text: p => p.title },
  { text: p => [p.repo, '#' + p.number], weight: 0.8 },
  { text: p => [...openedFor(p), p.label, p.source, sourceWord(p.source), pullStanding(p).word], weight: 0.5 },
]);

function shownRows(s: State, list: Pull[]) {
  const rows = find(list.filter(p => (!s.standing || pullStanding(p).is === s.standing) && (!s.kind || kindOf(p) === s.kind)), s.query);
  return sortRows(rows, s.sort, { title: p => p.title || '', updated: p => Date.parse(p.updated_at) || 0 });
}

function countText(list: Pull[], rows: Pull[]) {
  const all = list.length;
  if (rows.length !== all) return `${fmtInt(rows.length)} of ${plural(all, 'pull request')}`;
  const drafts = list.filter(p => pullStanding(p).is === 'draft').length;
  return drafts && drafts < all ? `${plural(all, 'pull request')}, ${plural(drafts, 'draft')}` : plural(all, 'pull request');
}

const COLUMNS: Column<Pull>[] = [
  { name: 'Pull request', head: true, sort: 'title', cell: pullTitle },
  { name: 'Opened for', width: '19%', cell: origin },
  { name: 'Source', width: '12%', cell: p => sourceWord(p.source) || html`<span class="dim">Not recorded</span>` },
  { name: 'Status', width: '13%', cell: p => { const st = pullStanding(p); return statusBlock(st.mark, st.word) } },
  { name: 'Updated', sort: 'updated', width: '15%', cell: p => html`${ago(p.updated_at, 'Not recorded')}<div class="small dim">opened ${ago(p.created_at, 'at a time not recorded')}</div>` },
];

function filtersView(s: State, on: Handlers, list: Pull[], rows: Pull[]) {
  const standings = STANDINGS.filter(([is]) => list.some(p => pullStanding(p).is === is));
  const kinds = KINDS.filter(([kind]) => list.some(p => kindOf(p) === kind));
  return html`<form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
    ${search({ label: 'Find a pull request', value: s.query, onInput: on.query })}
    ${standings.length > 1 ? select({ label: 'Status', value: s.standing, options: [['', 'Any status'], ...standings], onChange: on.standing }) : nothing}
    ${kinds.length > 1 ? select({ label: 'Opened for', value: s.kind, options: [['', 'Opened for anyone'], ...kinds], onChange: on.kind }) : nothing}
    <p class="count small dim" aria-live="polite">${countText(list, rows)}</p>
  </form>`;
}

function failedView(error: ApiError, on: Handlers) {
  const off = error.status === 503;
  return couldNotLoad({
    title: off ? 'GitHub is not connected, so pull requests cannot be listed' : 'The pull requests could not be read',
    note: off ? 'The rest of the console works. Whoever runs arbetern connects GitHub; Connections shows what is set up.' : `${errorSentence(error)} Sessions and workflows still open pull requests; only this list is missing.`,
    retry: on.retry,
  });
}

function listView(s: State, on: Handlers) {
  const list = s.list;
  if (!list) return s.error ? failedView(s.error, on) : loading('pull requests', 6);
  if (!list.length) {
    return firstUse({
      title: 'No open pull requests',
      note: 'Every pull request arbetern opens is listed here until it is merged or closed. Ask for a change in a session and it opens one.',
      action: html`<a class="button" href="/ui/sessions">Go to sessions</a>`,
    });
  }
  const rows = shownRows(s, list);
  return html`${filtersView(s, on, list, rows)}
    ${rows.length
      ? html`<div class="table-scroll">${table({ label: 'Pull requests', columns: COLUMNS, rows, key: keyOf, sort: s.sort, onSort: on.sort })}</div>`
      : noMatch({ title: 'No pull request matches', note: 'Try another word, or look at every status and origin.', clear: on.clear })}`;
}

function pageView(s: State, on: Handlers) {
  return html`<main class="page">
    ${s.error && s.list ? notice({
      kind: 'alert',
      text: `The list could not be refreshed, so it shows what was read before. ${errorSentence(s.error)}`,
      action: html`<button type="button" class="button" @click=${on.retry}>Try again</button>`,
    }) : nothing}
    ${pageHead({
      title: 'Pull requests',
      note: html`Open pull requests that arbetern opened for a person, a workflow, a dashboard or a project. Those ready for review come first, drafts last. Merged and closed ones leave this list and stay counted under <a href="/ui/git">Usage</a>.`,
    })}
    ${listView(s, on)}
  </main>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { list: null, error: null, query: '', standing: '', kind: '', sort: null };
    const draw = () => ctx.render(pageView(s, on));

    const load = (revalidate = false) => api.swr('/api/pulls', r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) {
        s.list = Array.isArray(r.data) ? r.data : [];
        if (s.standing && !s.list.some(p => pullStanding(p).is === s.standing)) s.standing = '';
        if (s.kind && !s.list.some(p => kindOf(p) === s.kind)) s.kind = '';
      }
      draw();
    }, { revalidate });

    const on: Handlers = {
      query: value => { s.query = value; draw() },
      standing: value => { s.standing = value; draw() },
      kind: value => { s.kind = value; draw() },
      sort: key => { s.sort = nextSort(s.sort, key); draw() },
      clear: () => { s.query = ''; s.standing = ''; s.kind = ''; draw() },
      retry: () => load(true),
    };

    ctx.every(POLL_MS, () => load());
    draw();
    return load();
  },
};
