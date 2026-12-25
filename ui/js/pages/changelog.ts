import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { GithubCommitSummary } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html } from '../view.js';
import { plural, errorSentence, safeExternalUrl } from '../format.js';
import { state } from '../state.js';
import { pageHead, outLink } from '../parts/layout.js';
import { table } from '../parts/table.js';
import type { Column } from '../parts/table.js';
import { loading, couldNotLoad, none } from '../parts/states.js';
import { ago } from '../parts/people.js';

interface State {
  list: GithubCommitSummary[] | null;
  error: ApiError | null;
}

interface Handlers {
  retry: () => unknown;
}

const COLUMNS: Column<GithubCommitSummary>[] = [
  { name: 'Change', head: true, cell: c => c.message || html`<span class="dim">No message</span>` },
  { name: 'By', width: '17%', cell: c => c.author || html`<span class="dim">Not recorded</span>` },
  { name: 'When', width: '13%', cell: c => ago(c.date, 'Not recorded') },
  { name: 'Commit', width: '12%', cell: c => html`<span class="code">${outLink(safeExternalUrl(c.url), c.sha)}</span>` },
];

function listView(s: State, on: Handlers) {
  if (!s.list) {
    if (!s.error) return loading('changes', 8);
    const off = s.error.status === 503;
    return couldNotLoad({
      title: off ? 'GitHub is not connected, so the changes cannot be listed' : 'The changes could not be read',
      note: off ? 'The rest of the console works. Whoever runs arbetern connects GitHub; Connections shows what is set up.' : `${errorSentence(s.error)} Nothing else in the console depends on this list.`,
      retry: on.retry,
    });
  }
  if (!s.list.length) return none('No change was found in arbetern’s repository.');
  return html`<div class="table-scroll">${table({ label: 'Latest changes to arbetern', columns: COLUMNS, rows: s.list, key: c => c.sha })}</div>
    <p class="small dim shown">${plural(s.list.length, 'change')}, the newest first.</p>`;
}

function pageView(s: State, on: Handlers) {
  const version = state.settings.version;
  return html`<main class="page">
    ${pageHead({ title: 'What’s new', note: `The latest commits to arbetern’s own code.${version ? ` This console runs ${version}.` : ''}` })}
    ${listView(s, on)}
  </main>`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { list: null, error: null };
    const draw = () => ctx.render(pageView(s, on));
    const load = (revalidate = false) => api.swr('/api/changes', r => {
      if (!ctx.alive()) return;
      s.error = r.error || null;
      if (!r.error) s.list = Array.isArray(r.data) ? r.data : [];
      draw();
    }, { revalidate });
    const on: Handlers = { retry: () => load(true) };
    draw();
    return load();
  },
};
