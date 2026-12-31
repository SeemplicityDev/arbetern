import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { GitOpsAnswer, InstructionsAnswer, SkillsSkill as Skill } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { own } from '../data.js';
import { html, nothing, trusted } from '../view.js';
import { mayManage } from '../state.js';
import { plural, hasTime, millisOf } from '../format.js';
import { gitopsApi, syncGitops } from '../lib/automation.js';
import { finder, hasWords } from '../lib/search.js';
import { renderMarkdownDoc } from '../lib/markdown.js';
import { act, toast } from '../lib/toast.js';
import { icon } from '../parts/icons.js';
import { status } from '../parts/marks.js';
import { pageHead, sectionHead, tabs, fold } from '../parts/layout.js';
import { loading, couldNotLoad, noMatch, firstUse, none } from '../parts/states.js';
import { table, nextSort, sortRows } from '../parts/table.js';
import type { Sort } from '../parts/table.js';
import { search as searchBox, select } from '../parts/fields.js';
import { gitopsProblems } from '../parts/gitops.js';
import { person, ago } from '../parts/people.js';
import { isBuiltin, isManaged, skillPath, audienceWords, needNames } from './skill/model.js';
import { loadReachCatalog, reachCatalog } from '../lib/integrations.js';
import type { ReachCatalog } from '../lib/integrations.js';
import { openSkillForm } from './skill/form.js';

const POLL_MS = 30000;
const HOME = '/ui/skills';
const INSTRUCTIONS = '/ui/skills?tab=instructions';
const KINDS = [['', 'Stored and built in'], ['stored', 'Stored'], ['builtin', 'Built in']];
const OUTPUTS: Record<string, string> = { slack: 'Slack answers', chat: 'Console answers', workflow: 'Workflow runs', dashboard: 'Dashboard renders', project: 'Project sessions' };
const NOTE = 'What every session is told, and the skills it can be offered on top. The planner picks the skills a request needs from those its asker is in the audience of.';

interface State {
  tab: '' | 'skills' | 'instructions';
  list: Skill[] | null;
  error: ApiError | null;
  gitops: GitOpsAnswer | null;
  syncing: boolean;
  catalog: ReachCatalog;
  query: string;
  kind: string;
  sort: Sort | null;
  rules: Partial<InstructionsAnswer> | null;
  rulesError: ApiError | null;
  /** The instruction blocks that are unfolded, by key. */
  open: Set<string>;
}

interface Handlers {
  reload: () => void;
  reloadRules: () => void;
  search: (value: string) => void;
  kind: (value: string) => void;
  sort: (key: string) => void;
  clear: () => void;
  toggleBlock: (key: string) => void;
  sync: () => Promise<void>;
  create: () => Promise<void>;
}

const nameOf = (k: Skill) => k.name || k.id;
const changedAt = (k: Skill) => k.updated_at || k.created_at;

function firstLine(text: string, max: number) {
  const line = String(text || '').split('\n').map(l => l.trim().replace(/^[-•*#\s]+/, '')).find(Boolean) || '';
  return line.length > max ? line.slice(0, max - 1) + '…' : line;
}

const finderWith = (catalog: ReachCatalog) => finder<Skill>([
  { text: nameOf },
  { text: k => k.id, weight: 0.8 },
  { text: k => [k.description, ...needNames(k, catalog)], weight: 0.6 },
  { text: k => k.instructions, weight: 0.3, prose: true },
]);

const nameCell = (k: Skill) => html`${skillPath(k.id) ? html`<span class="title"><a href=${skillPath(k.id)}>${nameOf(k)}</a></span>` : nameOf(k)}
  <div class="dim">${k.description || firstLine(k.instructions, 120)}</div>`;

const needsCell = (catalog: ReachCatalog) => (k: Skill) => {
  const names = needNames(k, catalog);
  return names.length ? names.join(', ') : html`<span class="dim">Nothing</span>`;
};

function audienceCell(k: Skill) {
  const a = audienceWords(k.audience);
  return html`${a.words}${a.note ? html`<div class="dim">${a.note}</div>` : nothing}`;
}

const changedCell = (k: Skill) => html`${ago(changedAt(k), 'Not recorded')}
  <div class="dim wrap">${isManaged(k) ? 'Kept in git' : k.created_by ? html`Made by ${person(k.created_by)}` : nothing}</div>`;

function gitLine(s: State) {
  const st = (s.gitops && s.gitops.enabled && s.gitops.status) || null;
  if (!st) return nothing;
  const read = s.syncing || st.running ? 'They are being read now.' : hasTime(st.last_sync) ? html`They were last read ${ago(st.last_sync)}.` : 'They have not been read yet.';
  return html`<p class="git-line small dim">${icon('git', { size: 16 })}<span>${plural(st.managed || 0, 'skill')} ${st.managed === 1 ? 'is' : 'are'} kept in git, in ${st.owner}/${st.repo} on the branch ${st.branch}. ${read}</span></p>`;
}

function skillsView(s: State, on: Handlers) {
  const manage = mayManage('skills');
  if (s.error && !s.list) return couldNotLoad({ title: 'The skills could not be listed', error: s.error, note: 'Sessions are still offered their skills.', retry: on.reload });
  if (!s.list) return loading('skills');
  const searching = hasWords(s.query);
  const shown = finderWith(s.catalog)(s.list.filter(k => !s.kind || (s.kind === 'builtin') === isBuiltin(k)), s.query);
  const filtered = !!(searching || s.kind);
  const stored = sortRows(shown.filter(k => !isBuiltin(k)), s.sort, {
    name: k => nameOf(k).toLowerCase(), state: k => (k.enabled ? 0 : 1), changed: k => millisOf(changedAt(k)),
  });
  const builtin = shown.filter(isBuiltin);
  const all = { stored: s.list.filter(k => !isBuiltin(k)).length, builtin: s.list.filter(isBuiltin).length };
  const git = s.gitops && s.gitops.enabled ? s.gitops : null;
  const syncing = s.syncing || !!(git && git.status && git.status.running);
  const sync = git && manage ? html`<button type="button" class="button small" aria-busy=${syncing ? 'true' : nothing} @click=${act(on.sync, 'The sync did not start.')}>Read from git now</button>` : undefined;
  const count = (n: number, of: number) => (searching ? `${n} of ${of}` : plural(of, 'skill'));
  const showStored = s.kind !== 'builtin' && (stored.length > 0 || !searching);
  const showBuiltin = s.kind !== 'stored' && (builtin.length > 0 || !searching);

  return html`${gitopsProblems(s.gitops)}
    <form class="filters" role="search" @submit=${(e: Event) => e.preventDefault()}>
      ${searchBox({ label: 'Find a skill, by its name or by a word in it', placeholder: 'Find a skill', value: s.query, onInput: on.search })}
      ${select({ label: 'Kind', value: s.kind, options: KINDS, onChange: on.kind })}
      <p class="count small dim" aria-live="polite">${filtered ? `${shown.length} of ${s.list.length}` : plural(s.list.length, 'skill')}</p>
    </form>
    ${showStored || showBuiltin ? nothing : noMatch({ title: 'No skill matches', note: 'Try another word, or look in both kinds.', clear: on.clear })}
    ${!showStored ? nothing : html`<section aria-labelledby="stored-title">
      ${sectionHead('Stored skills', all.stored ? count(stored.length, all.stored) : null, { id: 'stored-title', end: sync })}
      ${gitLine(s)}
      ${stored.length ? table({
        label: 'Stored skills', rows: stored, key: k => k.id, sort: s.sort, onSort: on.sort,
        columns: [
          { name: 'Skill', head: true, sort: 'name', width: '36%', cell: nameCell },
          { name: 'Offered to', width: '23%', cell: audienceCell },
          { name: 'Needs', width: '15%', cell: needsCell(s.catalog) },
          { name: 'State', sort: 'state', width: '12%', cell: k => status(k.enabled ? 'done' : 'paused', k.enabled ? 'Enabled' : 'Disabled') },
          { name: 'Updated', sort: 'changed', width: '14%', cell: changedCell },
        ],
      }) : manage ? firstUse({
        title: 'No stored skills yet',
        note: 'Write one to teach arbetern how your organisation does something.',
        action: html`<button type="button" class="button primary" @click=${on.create}>${icon('plus', { size: 16, weight: 'bold' })}New skill</button>`,
      }) : none('No stored skills yet. A skill admin can write one.')}
    </section>`}
    ${!showBuiltin ? nothing : html`<section aria-labelledby="builtin-title">
      ${sectionHead('Built-in skills', all.builtin ? `${count(builtin.length, all.builtin)}, offered to every session that can read what they need` : null, { id: 'builtin-title' })}
      ${builtin.length ? table({
        label: 'Built-in skills', rows: builtin, key: k => k.id,
        columns: [
          { name: 'Skill', head: true, width: '72%', cell: nameCell },
          { name: 'Needs', width: '28%', cell: needsCell(s.catalog) },
        ],
      }) : none('No built-in skills.')}
    </section>`}`;
}

function blockRow(s: State, on: Handlers, key: string, title: string, id: string, body: string) {
  const open = s.open.has(key);
  return html`<li>
    <div class="block-head">
      ${fold({ open, text: title, onToggle: () => on.toggleBlock(key) })}
      <span class="code dim">${id}</span>
    </div>
    ${open ? html`<div class="prose">${trusted(renderMarkdownDoc(body))}</div>` : nothing}
  </li>`;
}

function instructionsView(s: State, on: Handlers) {
  if (s.rulesError && !s.rules) return couldNotLoad({ title: 'The instructions could not be read', error: s.rulesError, note: 'Sessions still run under them.', retry: on.reloadRules });
  if (!s.rules) return loading('the instructions');
  const blocks = s.rules.blocks || [];
  const outputs = Object.entries(s.rules.output || {}).filter(([, text]) => text);
  return html`<p class="lead">Every session runs under these. They ship with arbetern and cannot be edited here.</p>
    <section aria-labelledby="always-title">
      ${sectionHead('For every session', blocks.length ? plural(blocks.length, 'block') : null, { id: 'always-title' })}
      ${blocks.length ? html`<ul class="blocks">${blocks.map(b => blockRow(s, on, b.id, b.title || b.id, b.id, b.body))}</ul>` : none('No instruction blocks.')}
    </section>
    ${outputs.length ? html`<section aria-labelledby="where-title">
      ${sectionHead('Added for where the answer goes', null, { id: 'where-title' })}
      <ul class="blocks">${outputs.map(([key, text]) => blockRow(s, on, `out-${key}`, own(OUTPUTS, key) || key, key, text))}</ul>
    </section>` : nothing}`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      tab: '', list: null, error: null, gitops: null, syncing: false, catalog: new Map(),
      query: '', kind: '', sort: null,
      rules: null, rulesError: null, open: new Set(),
    };

    const draw = () => {
      const manage = mayManage('skills');
      const actions = manage ? html`<button type="button" class="button primary" @click=${on.create}>${icon('plus', { size: 16, weight: 'bold' })}New skill</button>` : undefined;
      ctx.render(html`<main class="page">
        ${pageHead({ title: 'Skills', note: manage ? NOTE : `${NOTE} Stored skills are managed by skill admins.`, actions })}
        ${tabs('Skills and instructions', [
          { href: HOME, name: 'Skills', count: s.list ? s.list.length : undefined },
          { href: INSTRUCTIONS, name: 'Global instructions', count: s.rules ? (s.rules.blocks || []).length : undefined },
        ], s.tab === 'instructions' ? INSTRUCTIONS : HOME)}
        ${s.tab === 'instructions' ? instructionsView(s, on) : skillsView(s, on)}
      </main>`);
    };

    const loadList = () => api.swr(['/api/skills', gitopsApi('skills')], ([list, gitops]) => {
      if (!ctx.alive()) return;
      s.error = list.error || null;
      if (!list.error) s.list = list.data || [];
      s.gitops = gitops.data || null;
      draw();
    });

    const loadRules = () => api.swr('/api/instructions', r => {
      if (!ctx.alive()) return;
      s.rulesError = r.error || null;
      if (!r.error) s.rules = r.data || {};
      draw();
    });

    const loadCatalog = () => api.swr(['/api/integrations', '/api/mcp'], ([cards, connectors]) => {
      if (!ctx.alive()) return;
      s.catalog = reachCatalog(cards.data, connectors.data);
      draw();
    });

    function tabFromAddress() {
      const next = ctx.query.get('tab') === 'instructions' ? 'instructions' : 'skills';
      if (next === s.tab) return;
      s.tab = next;
      ctx.title(next === 'instructions' ? 'Global instructions' : 'Skills');
      draw();
    }

    const on: Handlers = {
      reload: () => loadList(),
      reloadRules: () => loadRules(),
      search: value => { s.query = value; draw() },
      kind: value => { s.kind = value; draw() },
      sort: key => { s.sort = nextSort(s.sort, key); draw() },
      clear() {
        s.query = '';
        s.kind = '';
        draw();
      },
      toggleBlock(key) {
        if (!s.open.delete(key)) s.open.add(key);
        draw();
      },
      async sync() {
        s.syncing = true;
        draw();
        try {
          await syncGitops('skills', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) { await loadList(); draw() }
        }
      },
      async create() {
        const catalog = await loadReachCatalog();
        if (!ctx.alive()) return;
        openSkillForm(null, {
          catalog,
          onSaved(saved, sent) {
            toast(`${sent.name} was created`);
            const path = skillPath(saved?.id);
            if (path) ctx.go(path);
            else loadList();
          },
        });
      },
    };

    ctx.onRoute(tabFromAddress);
    ctx.every(POLL_MS, loadList);
    tabFromAddress();
    loadCatalog();
    return Promise.all([loadList(), loadRules()]);
  },
};
