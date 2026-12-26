import { html, render, nothing } from '../js/view.js';
import { pageHead, sectionHead, facts, tabs, tag, outLink, fold } from '../js/parts/layout.js';
import { table, pickTable, nextSort, sortRows } from '../js/parts/table.js';
import type { Sort } from '../js/parts/table.js';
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
import '../js/elements/time.js';
import { readySheet } from './overlays.js';

interface Workflow { id: string; name: string; does: string; team: string; standing: MarkKind; word: string; said: string; ran: string; starts: string; by: string }

const WORKFLOWS: Workflow[] = [
  { id: 'certificate-check', name: 'Certificate check', does: 'Posts what expires within 14 days', team: 'platform', standing: 'done', word: 'Done', said: 'Last run 2 h ago.', ran: '2 h ago', starts: 'Every day 07:00', by: 'Dana Kim' },
  { id: 'weekly-cost-report', name: 'Weekly cost report', does: 'Cost by team, every Monday', team: 'data', standing: 'failed', word: 'Failed', said: 'The billing export was not ready.', ran: 'Yesterday', starts: 'Mondays 08:00', by: 'Lin Chen' },
  { id: 'review-reminder', name: 'Review reminder', does: 'Pull requests that wait for a review', team: 'application', standing: 'working', word: 'Working', said: 'A run is in progress.', ran: 'Now', starts: 'Weekdays 09:00', by: 'Sam Okafor' },
  { id: 'page-audit', name: 'Page audit', does: 'Checks every new page and posts what it finds', team: 'application', standing: 'paused', word: 'Paused', said: 'It does not start by itself until it is resumed.', ran: '18 Dec', starts: 'Only by hand', by: 'Dana Kim' },
];
const TEAMS = ['application', 'data', 'platform'];
const COSTS = [{ team: 'application', sessions: 214, cost: 21.4 }, { team: 'data', sessions: 96, cost: 12.9 }, { team: 'platform', sessions: 131, cost: 8.2 }, { team: 'support', sessions: 38, cost: 3.4 }];
const PROMPT = 'List every certificate that expires within 14 days.\nPost the list to #platform, soonest first.';
const HERE = '#parts';

const stay = (event: Event) => event.preventDefault();

function listSample(host: HTMLElement) {
  const s: { query: string; team: string; picked: string; sort: Sort | null; prompt: boolean } = { query: '', team: '', picked: 'certificate-check', sort: null, prompt: false };
  const clear = () => { s.query = ''; s.team = ''; draw() };
  const details = (w: Workflow) => html`<h2 class="type-details">${w.name}</h2>
    <p class="small dim">${w.does}.</p>
    <div class="status-block">${mark(w.standing)}<div><h3>${w.word}</h3><p class="small wrap">${w.said}</p></div></div>
    <div class="actions"><button type="button" class="button primary">Run now</button><button type="button" class="button">Pause</button><button type="button" class="button">Edit</button></div>
    ${facts([
      ['Team', w.team],
      ['Starts (UTC)', w.starts],
      ['Model', 'Chosen for each run'],
      ['Pinned skills', html`<span class="tags end">${['oncall', 'release-notes'].map(tag)}</span>`],
      ['Created by', w.by],
      ['Workflow ID', html`<span class="code">${w.id}</span>`],
    ])}
    <h3 class="subhead">Prompt</h3>
    ${fold({ open: s.prompt, text: s.prompt ? 'Hide' : 'Show', onToggle: () => { s.prompt = !s.prompt; draw() } })}
    ${s.prompt ? html`<pre class="output mono as-written" tabindex="0">${PROMPT}</pre>` : nothing}`;
  const draw = () => {
    const query = s.query.trim().toLowerCase();
    const rows = sortRows(
      WORKFLOWS.filter(w => (!s.team || w.team === s.team) && (!query || `${w.name} ${w.does}`.toLowerCase().includes(query))),
      s.sort,
      { name: w => w.name.toLowerCase(), team: w => `${w.team} ${w.name.toLowerCase()}` },
    );
    const picked = WORKFLOWS.find(w => w.id === s.picked);
    render(html`<div class="sample-window workspace">
      <div class="page has-picks">
        ${pageHead({
          title: 'Workflows', note: 'Jobs that run on a schedule, or when something happens.',
          actions: html`<button type="button" class="button primary">${icon('plus', { size: 16, weight: 'bold' })}New workflow</button>`,
        })}
        <form class="filters" role="search" @submit=${stay}>
          ${search({ label: 'Find a workflow, by name or by what it does', placeholder: 'Find a workflow', value: s.query, onInput: value => { s.query = value; draw() } })}
          ${select({ label: 'Team', value: s.team, options: [['', 'All teams'], ...TEAMS], onChange: value => { s.team = value; draw() } })}
          <p class="count small dim" aria-live="polite">${query || s.team ? `${rows.length} of ${WORKFLOWS.length}` : plural(rows.length, 'workflow')}</p>
        </form>
        ${rows.length ? pickTable({
          label: 'Workflows',
          rows,
          key: w => w.id,
          picked: s.picked,
          onPick: w => { s.picked = w.id; s.prompt = false; draw() },
          sort: s.sort,
          onSort: key => { s.sort = nextSort(s.sort, key); draw() },
          name: w => w.name,
          note: w => w.does,
          columns: [
            { name: 'Workflow', sort: 'name', width: '44%', cell: () => nothing },
            { name: 'Last run', width: '32%', cell: w => html`${status(w.standing, w.word)}<div class="dim">${w.ran}</div>` },
            { name: 'Team', sort: 'team', width: '24%', cell: w => w.team },
          ],
        }) : noMatch({ title: 'No workflow matches', note: 'Try another name, or look in all teams.', clear })}
      </div>
      <aside class="pane picks" aria-label="The picked workflow">${picked ? details(picked) : nothing}</aside>
    </div>`, host);
  };
  draw();
}

function headSample(host: HTMLElement) {
  render(html`<div class="sample-window"><div class="page">
    ${pageHead({
      back: { href: HERE, label: 'Workflows' },
      title: 'Certificate check',
      note: 'Checks every certificate each morning and posts what expires within 14 days.',
      actions: html`<button type="button" class="button primary">Run now</button><button type="button" class="button">Pause</button>`,
    })}
    ${sectionHead('Runs', 'Times in UTC', { end: html`<a class="link" href=${HERE}>All runs</a>` })}
    ${none('No runs yet.')}
  </div></div>`, host);
}

function tabsSample(host: HTMLElement) {
  const views = [{ href: '#cost', name: 'Cost' }, { href: '#performance', name: 'Performance' }, { href: '#pulls', name: 'Pull requests', count: 12 }];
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
