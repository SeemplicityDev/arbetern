import { html, render, nothing } from '../js/view.js';
import { pageHead, sectionHead, facts, tabs, tag, outLink, fold } from '../js/parts/layout.js';
import { table, pickTable, nextSort, sortRows } from '../js/parts/table.js';
import type { Sort } from '../js/parts/table.js';
import { pageOf, pager } from '../js/parts/pager.js';
import { textField, textArea, selectField, checkField, search, select, textOf } from '../js/parts/fields.js';
import { none, noMatch } from '../js/parts/states.js';
import { mark, status } from '../js/parts/marks.js';
import type { MarkKind } from '../js/parts/marks.js';
import { icon } from '../js/parts/icons.js';
import { openSheet } from '../js/lib/sheet.js';
import { themePicker } from '../js/shell/menu.js';
import { theme } from '../js/theme.js';
import { fmtInt, initialsOf, money, plural } from '../js/format.js';
import { own } from '../js/data.js';
import { finder } from '../js/lib/search.js';
import '../js/elements/time.js';
import { readySheet } from './overlays.js';

interface Connector { id: string; name: string; does: string; standing: MarkKind; word: string; said: string; tested: string; access: string; by: string; tools: string[] }

const CONNECTORS: Connector[] = [
  { id: 'runbooks', name: 'Runbooks', does: 'Finds and reads the runbooks of every team', standing: 'done', word: 'Connected', said: 'Its tools are offered to the sessions the access policy grants it to.', tested: '2 h ago', access: 'Read', by: 'Dana Kim', tools: ['search_runbooks', 'read_runbook'] },
  { id: 'feature-flags', name: 'Feature flags', does: 'Reads the flags of each environment and turns them on or off', standing: 'failed', word: 'Sign-in refused', said: 'The server turned down the credentials arbetern holds. Edit the connector and enter them again.', tested: 'Yesterday', access: 'Read and write', by: 'Lin Chen', tools: ['list_flags', 'set_flag'] },
  { id: 'status-page', name: 'Status page', does: 'Reads the incidents that customers were told about', standing: 'working', word: 'Testing', said: 'arbetern is asking the server for its tools.', tested: 'Now', access: 'Read', by: 'Sam Okafor', tools: ['list_incidents'] },
  { id: 'old-wiki', name: 'Old wiki', does: 'Pages from before the move', standing: 'paused', word: 'Disabled', said: 'Its tools are offered to no session until it is enabled.', tested: '18 Dec', access: 'Not granted', by: 'Dana Kim', tools: ['search_pages', 'read_page'] },
];
const STATES = ['Connected', 'Sign-in refused', 'Testing', 'Disabled'];
const TEAMS = ['application', 'data', 'platform'];
const COSTS = [{ team: 'application', sessions: 214, cost: 21.4 }, { team: 'data', sessions: 96, cost: 12.9 }, { team: 'platform', sessions: 131, cost: 8.2 }, { team: 'support', sessions: 38, cost: 3.4 }];
const ENDED = [
  { title: 'Warehouse freshness', at: '12:58' }, { title: 'Did the orders export finish?', at: '12:51' }, { title: 'Upgrade axios in acme/web-storefront', at: '12:44' },
  { title: 'Release notes draft', at: '12:30' }, { title: 'Is the canary healthy enough to go on?', at: '12:12' }, { title: 'Certificate check', at: '11:58' },
  { title: 'Which release has the new tax rates?', at: '11:40' }, { title: 'Draft the write-up of the queue backlog', at: '11:26' },
];
const ENDED_A_PAGE = 3;
const PROMPT = 'List every certificate that expires within 14 days.\nPost the list to #platform, soonest first.';
const HERE = '#parts';

const stay = (event: Event) => event.preventDefault();

const findConnector = finder<Connector>([{ text: c => c.name }, { text: c => c.does, weight: 0.6 }]);

function listSample(host: HTMLElement) {
  const s: { query: string; state: string; picked: string; sort: Sort | null; tools: boolean } = { query: '', state: '', picked: 'runbooks', sort: null, tools: false };
  const clear = () => { s.query = ''; s.state = ''; draw() };
  const details = (c: Connector) => html`<h2 class="type-details">${c.name}</h2>
    <p class="small dim">${c.does}.</p>
    <div class="status-block">${mark(c.standing)}<div><h3>${c.word}</h3><p class="small wrap">${c.said}</p></div></div>
    <div class="actions"><button type="button" class="button primary">Test now</button><button type="button" class="button">Edit</button><button type="button" class="button">${c.standing === 'paused' ? 'Enable' : 'Disable'}</button></div>
    ${facts([
      ['Governed as', html`<span class="code">mcp-${c.id}</span>`],
      ['Your access', c.access],
      ['Last tested', c.tested],
      ['Added by', c.by],
    ])}
    <h3 class="subhead">${plural(c.tools.length, 'tool')}</h3>
    ${fold({ open: s.tools, text: s.tools ? 'Hide' : 'Show', onToggle: () => { s.tools = !s.tools; draw() } })}
    ${s.tools ? html`<p class="tags">${c.tools.map(tag)}</p>` : nothing}`;
  const draw = () => {
    const query = s.query.trim();
    const rows = sortRows(
      findConnector(CONNECTORS.filter(c => !s.state || c.word === s.state), query),
      s.sort,
      { name: c => c.name.toLowerCase(), access: c => `${c.access} ${c.name.toLowerCase()}` },
    );
    const picked = CONNECTORS.find(c => c.id === s.picked);
    render(html`<div class="sample-window workspace">
      <div class="page has-picks">
        ${pageHead({
          title: 'Connectors', note: 'Servers whose tools sessions can be offered.',
          actions: html`<button type="button" class="button primary">${icon('plus', { size: 16, weight: 'bold' })}Add connector</button>`,
        })}
        <form class="filters" role="search" @submit=${stay}>
          ${search({ label: 'Find a connector, by name or by what it does', placeholder: 'Find a connector', value: s.query, onInput: value => { s.query = value; draw() } })}
          ${select({ label: 'State', value: s.state, options: [['', 'Any state'], ...STATES], onChange: value => { s.state = value; draw() } })}
          <p class="count small dim" aria-live="polite">${query || s.state ? `${rows.length} of ${CONNECTORS.length}` : plural(rows.length, 'connector')}</p>
        </form>
        ${rows.length ? pickTable({
          label: 'Connectors',
          rows,
          key: c => c.id,
          picked: s.picked,
          onPick: c => { s.picked = c.id; s.tools = false; draw() },
          sort: s.sort,
          onSort: key => { s.sort = nextSort(s.sort, key); draw() },
          name: c => c.name,
          note: c => c.does,
          columns: [
            { name: 'Connector', sort: 'name', width: '46%', cell: () => nothing },
            { name: 'State', width: '32%', cell: c => html`${status(c.standing, c.word)}<div class="dim">${c.tested}</div>` },
            { name: 'Your access', sort: 'access', width: '22%', cell: c => c.access },
          ],
        }) : noMatch({ title: 'No connector matches', note: 'Try another name, or look in any state.', clear })}
      </div>
      <aside class="pane picks" aria-label="The picked connector">${picked ? details(picked) : nothing}</aside>
    </div>`, host);
  };
  draw();
}

function headSample(host: HTMLElement) {
  render(html`<div class="sample-window"><div class="page">
    ${pageHead({
      back: { href: HERE, label: 'All workflows' },
      title: 'Certificate check',
      note: 'Checks every certificate each morning and posts what expires within 14 days.',
      actions: html`<button type="button" class="button primary">Run now</button><button type="button" class="button">Pause</button>`,
    })}
    ${sectionHead('Runs', 'Times in UTC', { end: html`<a class="link" href=${HERE}>All runs</a>` })}
    ${none('No runs yet.')}
  </div></div>`, host);
}

function tabsSample(host: HTMLElement) {
  const views = [{ href: '#cost', name: 'Cost' }, { href: '#performance', name: 'Performance' }, { href: '#git', name: 'Git', count: 12 }];
  let current = '#cost';
  // In the console a tab is an address. Here the page stays, and the tab that was pressed becomes the current one.
  const pick = (event: Event) => {
    const link = event.target instanceof Element ? event.target.closest('a') : null;
    if (!link) return;
    event.preventDefault();
    current = link.getAttribute('href') ?? current;
    draw();
  };
  const draw = () => render(html`<div @click=${pick}>${tabs('Views of usage', views, current)}</div>
    <p class="small dim">${views.find(v => v.href === current)?.name} is the view on screen.</p>`, host);
  draw();
}

function tableSample(host: HTMLElement) {
  let sort: Sort | null = { key: 'cost', down: true };
  const total = COSTS.reduce((sum, row) => ({ sessions: sum.sessions + row.sessions, cost: sum.cost + row.cost }), { sessions: 0, cost: 0 });
  const draw = () => render(table({
    label: 'Cost by team over the last 7 days',
    rows: sortRows(COSTS, sort, { team: r => r.team, sessions: r => r.sessions, cost: r => r.cost }),
    key: r => r.team,
    sort,
    onSort: key => { sort = nextSort(sort, key); draw() },
    columns: [
      { name: 'Team', head: true, sort: 'team', width: '46%', cell: r => r.team },
      { name: 'Sessions', num: true, sort: 'sessions', cell: r => fmtInt(r.sessions) },
      { name: 'Cost', num: true, sort: 'cost', cell: r => money(r.cost) },
    ],
    foot: html`<tr><th scope="row">All teams</th><td class="num">${fmtInt(total.sessions)}</td><td class="num">${money(total.cost)}</td></tr>`,
  }), host);
  draw();
}

function pagerSample(host: HTMLElement) {
  let at = 0;
  const draw = () => {
    const page = pageOf(ENDED, at, ENDED_A_PAGE);
    render(html`${table({
      label: 'Sessions that ended today',
      rows: page.rows,
      key: r => r.title,
      columns: [{ name: 'Session', head: true, cell: r => r.title }, { name: 'Ended (UTC)', width: '104px', num: true, cell: r => r.at }],
    })}
    ${pager(page, { label: 'Pages of the sessions that ended today', headId: 'part-pager', onPage: next => { at = next; draw() } })}`, host);
  };
  draw();
}

function factsSample(host: HTMLElement) {
  render(facts([
    ['Team', 'platform'],
    ['Starts (UTC)', html`Every day 07:00<div class="dim code">0 7 * * *</div>`],
    ['Runs as', html`platform-automation <span class="dim">(its team)</span>`],
    ['Created by', 'Dana Kim'],
    ['Paused by', null],
    ['Workflow ID', html`<span class="code">certificate-check</span>`],
  ]), host);
}

function tagsSample(host: HTMLElement) {
  render(html`<div class="tags">${['application', 'data', 'platform'].map(tag)}</div>
    <p class="sample-line">Review reminder ${tag('Script')}</p>`, host);
}

function linksSample(host: HTMLElement) {
  render(html`<p class="sample-line"><a href=${HERE}>Certificate check</a> ran 2 h ago.</p>
    <p class="sample-line">${outLink('https://example.com/acme/checkout/pull/5880', 'acme/checkout #5880')}</p>
    <p class="sample-line"><a class="back-link" href=${HERE}>${icon('back', { size: 16 })}All sessions</a></p>
    <p class="sample-line"><button type="button" class="link">Show all 12</button></p>`, host);
}

function foldSample(host: HTMLElement) {
  let open = false;
  const draw = () => render(html`${fold({ open, text: open ? 'Hide the prompt' : 'Show the prompt', controls: 'fold-sample', onToggle: () => { open = !open; draw() } })}
    <div id="fold-sample">${open ? html`<pre class="output mono as-written" tabindex="0">${PROMPT}</pre>` : nothing}</div>`, host);
  draw();
}

function formSample(host: HTMLElement) {
  render(html`<form novalidate autocomplete="off" @submit=${stay}>
    <div class="form-row form-pair">
      ${textField({ name: 'name', label: 'Name', value: 'Certificate check', hint: 'Shown in lists and in Slack.' })}
      ${selectField({ name: 'team', label: 'Team', value: 'platform', options: TEAMS })}
    </div>
    ${textField({ name: 'starts', label: 'Starts (UTC)', value: 'every monday at 7ish', error: 'arbetern cannot read this time. Write it like “Mondays 07:00”.' })}
    ${textField({ name: 'repository', label: 'Repository', value: 'acme/checkout', code: true })}
    ${textArea({ name: 'prompt', label: 'What it does', rows: 3, value: PROMPT })}
    ${checkField({ name: 'post', label: 'Post the result to Slack', checked: true, hint: 'In the channel of the workflow’s team.' })}
    ${checkField({ name: 'git', label: 'Kept in git', checked: true, disabled: true })}
  </form>`, host);
}

function sheetSample(host: HTMLElement) {
  let made = '';
  const open = () => {
    readySheet();
    openSheet({
      title: 'New workflow',
      note: 'It runs on a schedule, or when something happens.',
      saveLabel: 'Create workflow',
      view: () => html`${textField({ name: 'workflow', label: 'Name', placeholder: 'Certificate check' })}
        ${selectField({ name: 'label', label: 'Team', value: 'platform', options: TEAMS })}
        ${textField({ name: 'schedule', label: 'Starts (UTC)', value: 'Mondays 07:00', hint: 'A time in words, or a cron line.' })}
        ${checkField({ name: 'notify', label: 'Post the result to Slack', checked: true })}`,
      save: values => {
        const name = textOf(values, 'workflow');
        if (!name) throw new Error('Give the workflow a name.');
        return () => { made = name; draw() };
      },
    });
  };
  const draw = () => render(html`<div class="actions">
    <button type="button" class="button" @click=${open}>${icon('plus', { size: 16, weight: 'bold' })}New workflow</button>
    <span class="small dim" role="status">${made ? `“${made}” would be created now. This example stores nothing.` : 'Press it to open a sheet.'}</span>
  </div>`, host);
  draw();
}

// A preview of one part has no directory to ask for names, so this writes what face() of ../js/parts/people.ts ends up drawing.
// An id is given only for someone the directory cannot name: where the element is loaded, it then keeps the question mark.
const face = (name: string, text = initialsOf(name), kind = '', id = '') => html`<arb-person class="avatar" face=${kind} person=${id || nothing} fallback=${name} role="img" aria-label=${name} title=${name}>${text}</arb-person>`;

function peopleSample(host: HTMLElement) {
  const group = face('Platform on-call', '#', 'group');
  const earlier = new Date(Date.now() - 125 * 60 * 1000).toISOString();
  render(html`<ul class="people-list">
    <li>${face('Dana Kim')}<strong>Dana Kim</strong><span class="dim small">A person, with the first letters of the name</span></li>
    <li>${group}<strong>Platform on-call</strong><span class="dim small">A Slack group</span></li>
    <li>${face('Someone', '?', '', 'U0EXAMPLE99')}<strong>Someone</strong><span class="dim small">A person the directory cannot name</span></li>
    <li><span class="faces">${face('Dana Kim')}${face('Lin Chen')}${face('Sam Okafor')}${group}<span class="avatar more" aria-label="and 3 more">+3</span></span><strong>Seven watch it</strong><span class="dim small">Four faces at most, then a count</span></li>
    <li><span class="small"><arb-time at=${earlier}></arb-time></span><strong>How long ago</strong><span class="dim small">Kept current while it is on screen. The date and time are its title.</span></li>
  </ul>`, host);
}

// A form of its own keeps the picker's choices apart from those of the menu's picker on the same page.
function pickerSample(host: HTMLElement) {
  const stayOnLinks = (event: Event) => { if (event.target instanceof Element && event.target.closest('a')) event.preventDefault() };
  const draw = () => render(html`<form class="profile-menu picker-demo" @submit=${stay} @click=${stayOnLinks}>${themePicker()}</form>`, host);
  theme.onChange(draw);
  draw();
}

interface Sample { title: string; note: string; place?: 'across' | 'left' | 'right'; draw: (host: HTMLElement) => void }

const SAMPLES: Record<string, Sample> = {
  list: { title: 'A list and its pane', note: 'Search, filter and sort the list. The row you pick touches the pane that shows it.', place: 'across', draw: listSample },
  head: { title: 'Page and section heads', note: 'A way back, the name, one line, and the page’s main buttons', place: 'across', draw: headSample },
  table: { title: 'Table', note: 'Facts to read. A heading you can press sorts by its column.', place: 'left', draw: tableSample },
  pager: { title: 'Pager', note: 'Shows a long list a page at a time, and moves nothing else on the page', place: 'left', draw: pagerSample },
  form: { title: 'Form', note: 'A label above each field, a hint under it, and the reason when a value is wrong', place: 'left', draw: formSample },
  people: { title: 'People', note: 'By name, never by an ID', place: 'left', draw: peopleSample },
  tabs: { title: 'Tabs', note: 'Views of one page. Each has an address.', place: 'right', draw: tabsSample },
  facts: { title: 'Facts', note: 'Names and their values. A row without a value is left out.', place: 'right', draw: factsSample },
  sheet: { title: 'Sheet', note: 'A form opens over the page, at the right', place: 'right', draw: sheetSample },
  tags: { title: 'Tags', note: 'A short word that sorts a row into a kind', place: 'right', draw: tagsSample },
  links: { title: 'Links', note: 'A link that leaves the console says so with its icon', place: 'right', draw: linksSample },
  fold: { title: 'Fold', note: 'Opens and closes what follows it', place: 'right', draw: foldSample },
  picker: { title: 'Theme picker', note: 'Six themes, and light, dark or the computer’s own', draw: pickerSample },
};

const titled = ([name, { title, note, place }]: [string, Sample]) => html`<section class=${place === 'across' ? 'span-all' : nothing} aria-labelledby="part-${name}">
  <div class="section-head"><h3 id="part-${name}">${title}</h3><span class="dim small">${note}</span></div>
  <div class="part-sample" data-part=${name}></div>
</section>`;

/** Every page part with its title, as the guide shows them: the wide ones first, then two columns. */
export function drawPartSamples(host: HTMLElement) {
  const at = (place: Sample['place']) => Object.entries(SAMPLES).filter(([, sample]) => sample.place === place).map(titled);
  host.replaceChildren();
  render(html`<div class="guide-grid">${at('across')}<div class="part-column">${at('left')}</div><div class="part-column">${at('right')}</div></div>`, host);
  host.querySelectorAll<HTMLElement>('[data-part]').forEach(el => drawPartSample(el, el.dataset.part ?? ''));
}

/** One page part by its name, without a title. */
export function drawPartSample(host: HTMLElement, name: string) {
  const sample = own(SAMPLES, name);
  if (!sample) throw new Error(`The guide has no page part named "${name}".`);
  host.replaceChildren();
  sample.draw(host);
}
