import * as api from '../api.js';
import { to } from '../api.js';
import type { Answer, ApiError } from '../api.js';
import type { DashboardsDashboard as Dashboard, DashboardsDataSource as DataSource, DashboardsSourceResult as SourceResult, GitOpsAnswer, SkillsSkill } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { isRecord } from '../data.js';
import { checkedOf } from '../dom.js';
import { html, nothing, trusted } from '../view.js';
import { mayManage, mayStart } from '../state.js';
import { fmtInt, fmtDateTime, fmtDuration, fmtClock, plural, hasTime } from '../format.js';
import { itemPath, loadGitops, syncGitops, runAsText } from '../lib/automation.js';
import { renderMarkdownDoc, renderRichText, renderCellValue } from '../lib/markdown.js';
import { isMetrics, metricsSites } from '../lib/metrics.js';
import type { MetricsAnswer, MetricsGroup } from '../lib/metrics.js';
import { openSheet } from '../lib/sheet.js';
import { toast, toastError } from '../lib/toast.js';
import { copyText } from '../lib/desktop.js';
import { icon } from '../parts/icons.js';
import { mark, statusBlock } from '../parts/marks.js';
import { pageHead, sectionHead, facts, tag, outLink, fold } from '../parts/layout.js';
import { loading, message, couldNotLoad, none, notice } from '../parts/states.js';
import { table } from '../parts/table.js';
import type { Column } from '../parts/table.js';
import { textField, changedFields, textOf } from '../parts/fields.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { gitopsFacts, managedNote } from '../parts/gitops.js';
import { plot } from '../parts/figures.js';
import { person, ago } from '../parts/people.js';
import { keyOf, nameOf, promptInputs, isTemplate, standing, refreshesEvery, sourceTypeName, plainName, viewersText } from './dashboard/model.js';

const DELETE_NOTE = 'This stops its refreshes and removes its stored data. You cannot undo it.';
const POLL_MS = 15000;
const POLL_WAITING_MS = 5000;
const REFRESH_WATCH_MS = 15 * 60 * 1000;
const ROWS_SHOWN = 20;
const ROWS_MOST = 100;
const COLUMNS_MOST = 10;
const SERIES_SHOWN = 12;
const LINES_SHOWN = 40;
const RICH = /[*<`:]/;
const MOMENT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})$/;
const BACK = { href: '/ui/dashboards', label: 'All dashboards' };

/** One row of what a source brought back, by column. */
type Row = Record<string, unknown>;

type RenderAnswer = Answer<'POST', '/api/dashboards/{label}/{id}/render'>;

/** A refresh that was started here and has not landed yet. */
interface Watch {
  /** The dashboard as "label/id". */
  key: string;
  /** The dashboard's last sync when the refresh started. */
  since: string;
  /** The moment the page stops waiting, in milliseconds. */
  until: number;
}

interface State {
  item: Dashboard | null;
  error: ApiError | null;
  /** The same dashboard under another team, when the address names a team it has left. */
  moved: Dashboard | null;
  /** The last read failed, and the page shows the one before it. */
  lost: boolean;
  readAt: string;
  gitops: GitOpsAnswer | null;
  syncing: boolean;
  starting: boolean;
  watch: Watch | null;
  /** The reports made from this template. */
  reports: Dashboard[] | null;
  reportsError: ApiError | null;
  /** The rows, lines and series that are shown in full, by key. */
  open: Set<string>;
  showPrompt: boolean;
}

interface Handlers {
  reload: () => void;
  reloadReports: () => void;
  open: (key: string) => void;
  togglePrompt: () => void;
  print: () => void;
  copy: (query: string) => Promise<void>;
  refresh: () => Promise<void>;
  render: () => void;
  edit: () => Promise<void>;
  remove: () => void;
  sync: () => Promise<void>;
}

const hasReport = (d: Dashboard) => d.kind === 'prompt' && !!(d.markdown && d.markdown.trim());
const sourceName = (src: DataSource, i: number) => src.name || `${src.type}_${i}`;
const sourceErrors = (d: Dashboard) => (d.sources || []).filter((src, i) => {
  const res: Partial<SourceResult> = (d.data || {})[sourceName(src, i)] || {};
  return res.error;
}).length;
const isScalar = (v: unknown) => v == null || typeof v !== 'object';
const amount = (v: number) => (Number.isInteger(v) ? fmtInt(v) : v.toLocaleString('en-US', { maximumFractionDigits: 2 }));
// Jira writes the offset of a moment without its colon, which not every browser reads.
const momentOf = (text: string) => text.replace(/([+-]\d{2})(\d{2})$/, '$1:$2');
const waitsForReport = (d: Dashboard) => d.kind === 'prompt' && !isTemplate(d) && !hasReport(d) && !d.last_error;

function scalarText(v: unknown) {
  if (v == null || v === '') return html`<span class="dim">None</span>`;
  if (typeof v === 'boolean') return v ? 'Yes' : 'No';
  if (typeof v === 'number') return amount(v);
  return String(v);
}

// One row of nothing but numbers is the answer of a count or a sum: it reads as figures, not as a table of one row.
function singleValues(rows: Row[]) {
  if (rows.length !== 1) return null;
  const entries = Object.entries(rows[0] ?? {}).filter(([key, v]) => !(key === 'attributes' && isRecord(v)));
  if (!entries.length || !entries.every((e): e is [string, number] => typeof e[1] === 'number')) return null;
  if (entries.length > 1) return facts(entries.map(([key, v]) => [plainName(key), amount(v)]));
  const [key = '', v = 0] = entries[0] ?? [];
  return html`<p class="figure">${amount(v)}</p>${/^expr\d+$/.test(key) ? nothing : html`<p class="small dim">${plainName(key)}</p>`}`;
}

function columnOf(key: string, rows: Row[]): Column<Row> {
  const values = rows.map(r => (r || {})[key]).filter(v => v != null && v !== '');
  const numbers = values.length > 0 && values.every(v => typeof v === 'number');
  const moments = values.length > 0 && values.every(v => typeof v === 'string' && MOMENT.test(v));
  return {
    name: plainName(key) + (moments ? ' (UTC)' : ''),
    num: numbers,
    cell(row) {
      const v = (row || {})[key];
      if (v == null || v === '') return '';
      if (moments && typeof v === 'string') return hasTime(momentOf(v)) ? fmtDateTime(momentOf(v), true) : '';
      if (typeof v === 'boolean') return v ? 'Yes' : 'No';
      if (typeof v === 'number') return Number.isInteger(v) ? String(v) : String(Number(v.toFixed(4)));
      return trusted(renderCellValue(v));
    },
  };
}

function tableView(rows: Row[], name: string, s: State, on: Handlers) {
  const keys = [...new Set(rows.flatMap(r => Object.keys(r || {})))];
  const capped = rows.slice(0, ROWS_MOST);
  const all = s.open.has(`rows:${name}`) || capped.length <= ROWS_SHOWN;
  const shown = all ? capped : capped.slice(0, ROWS_SHOWN);
  const left = [
    keys.length > COLUMNS_MOST ? `The first ${COLUMNS_MOST} of ${keys.length} columns.` : '',
    all && rows.length > capped.length ? `The first ${capped.length} of ${fmtInt(rows.length)} rows.` : '',
    all ? '' : `${shown.length} of ${fmtInt(rows.length)} rows.`,
  ].filter(Boolean).join(' ');
  return html`<div class="table-scroll">${table({ label: plainName(name), rows: shown, columns: keys.slice(0, COLUMNS_MOST).map(key => columnOf(key, capped)) })}</div>
    ${left || !all ? html`<p class="table-more small dim">${left}${all ? nothing : html` <button type="button" class="link" @click=${() => on.open(`rows:${name}`)}>Show ${capped.length < rows.length ? `the first ${capped.length}` : `all ${capped.length}`}</button>`}</p>` : nothing}`;
}

function textView(text: string, name: string, s: State, on: Handlers) {
  const lines = text.split('\n');
  const all = s.open.has(`lines:${name}`) || lines.length <= LINES_SHOWN + 10;
  const shown = all ? text : lines.slice(0, LINES_SHOWN).join('\n');
  return html`${RICH.test(text)
    ? html`<div class="rich-text as-written">${trusted(renderRichText(shown))}</div>`
    : html`<pre class="output plain-text" tabindex="0">${shown}</pre>`}
    ${all ? nothing : html`<p class="table-more small dim">${LINES_SHOWN} of ${fmtInt(lines.length)} lines. <button type="button" class="link" @click=${() => on.open(`lines:${name}`)}>Show all</button></p>`}`;
}

function groupView(group: MetricsGroup, key: string, name: string, s: State, on: Handlers) {
  const all = s.open.has(`series:${key}`) || group.rows.length <= SERIES_SHOWN;
  const rows = all ? group.rows : group.rows.slice(0, SERIES_SHOWN);
  return html`<div class="metric-group">
    ${group.warning ? message({ kind: 'info', title: 'Shown in CPU cores, not as a percentage', note: group.warning }) : nothing}
    <p class="small dim">${group.summary}</p>
    ${group.plot ? plot(group.plot) : nothing}
    <div class="table-scroll">${table({
      label: `${group.plot ? group.plot.label : plainName(name)}, each series`,
      rows,
      columns: [
        { name: 'Series', head: true, cell: r => html`<span class="series-name"><i class="swatch line ${r.swatch}"></i><span class="wrap">${r.name}</span></span>` },
        { name: 'Average', num: true, width: '14%', cell: r => r.avg },
        { name: 'Lowest', num: true, width: '14%', cell: r => r.min },
        { name: 'Highest', num: true, width: '14%', cell: r => r.max },
        { name: 'Latest', num: true, width: '14%', cell: r => r.last },
        { name: 'Points', num: true, width: '9%', cell: r => fmtInt(r.count) },
      ],
    })}</div>
    ${all ? nothing : html`<p class="table-more small dim">${rows.length} of ${group.rows.length} series, highest average first. <button type="button" class="link" @click=${() => on.open(`series:${key}`)}>Show all</button></p>`}
  </div>`;
}

function metricsView(payload: MetricsAnswer, name: string, s: State, on: Handlers) {
  const sites = metricsSites(payload, plainName(name));
  if (!sites.length) return none('No metric series came back.');
  return sites.map((site, k) => html`<div class="metric-site">
    <div class="metric-head">
      <p class="metric-query">${site.label ? tag(site.label) : nothing}<span class="code wrap">${site.query}</span></p>
      <span class="section-tools">
        ${site.query ? html`<button type="button" class="link" @click=${() => on.copy(site.query)}>Copy query</button>` : nothing}
        <span class="link">${outLink(site.exploreUrl, 'Open in Datadog')}</span>
      </span>
    </div>
    ${site.error ? message({ kind: 'alert', title: `Datadog${site.label ? ` ${site.label}` : ''} did not answer this query`, note: site.error }) : nothing}
    ${site.error || site.groups.length ? nothing : none('No data came back. The metric may not exist in this site, the tag filter may match nothing, or the hours asked for may be empty.')}
    ${site.groups.map((group, j) => groupView(group, `${name}/${k}/${j}`, name, s, on))}
    ${site.hidden ? html`<p class="small dim">${plural(site.hidden, 'more series is', 'more series are')} left out: the source keeps those with the highest average, as many as its top_n says.</p>` : nothing}
  </div>`);
}

function contentView(content: unknown, name: string, s: State, on: Handlers) {
  if (content == null) return none('It came back empty.');
  if (isMetrics(content)) return metricsView(content, name, s, on);
  if (typeof content === 'string') return content.trim() ? textView(content, name, s, on) : none('It came back empty.');
  if (typeof content === 'number') return html`<p class="figure">${amount(content)}</p>`;
  if (typeof content === 'boolean') return html`<p class="figure">${content ? 'Yes' : 'No'}</p>`;
  if (Array.isArray(content)) {
    if (!content.length) return none('No results.');
    if (content.every(isRecord)) return singleValues(content) || tableView(content, name, s, on);
  } else if (isRecord(content) && Object.keys(content).length && Object.values(content).every(isScalar)) {
    return facts(Object.entries(content).map(([key, v]) => [plainName(key), scalarText(v)]));
  }
  return html`<pre class="output mono plain-text" tabindex="0">${JSON.stringify(content, null, 2)}</pre>`;
}

function sourcesView(d: Dashboard, s: State, on: Handlers) {
  const sources = d.sources || [];
  if (!sources.length) return none('This dashboard has no sources.');
  return sources.map((src, i) => {
    const name = sourceName(src, i);
    const res: Partial<SourceResult> = (d.data || {})[name] || {};
    const read = hasTime(res.fetched_at);
    return html`<section class="source" aria-labelledby="source-${i}">
      ${sectionHead(plainName(name), read ? html`${sourceTypeName(src.type)}, read ${ago(res.fetched_at)}${res.duration_ms != null ? ` in ${fmtDuration(res.duration_ms)}` : ''}` : sourceTypeName(src.type), { id: `source-${i}` })}
      ${res.error ? message({ kind: 'alert', title: 'This source could not be read', note: html`<span class="wrap">${res.error}</span>` })
        : read || res.content != null ? contentView(res.content, name, s, on)
          : none('Not read yet. It is read on the next refresh.')}
    </section>`;
  });
}

function reportView(d: Dashboard) {
  const inputs = Object.keys(d.inputs || {}).sort();
  const failedAt = hasTime(d.last_sync) ? `${fmtDateTime(d.last_sync)}: ` : '';
  return html`
    ${inputs.length ? html`<dl class="report-inputs">${inputs.map(key => html`<div><dt>${plainName(key)}</dt><dd>${(d.inputs || {})[key]}</dd></div>`)}</dl>` : nothing}
    ${d.last_error ? message({ kind: 'alert', title: 'The last render failed', note: html`<span class="wrap">${failedAt}${d.last_error}</span>${hasReport(d) ? ' The report below is the last one that was written.' : ''}` }) : nothing}
    ${hasReport(d) ? html`<p class="print-only small">As of ${fmtDateTime(d.last_sync)}</p><article class="prose report">${trusted(renderMarkdownDoc(d.markdown))}</article>` : nothing}
    ${waitsForReport(d) ? html`<div class="status-block waiting">${mark('working')}<div><h3>The report is being written</h3><p class="small dim">This can take up to a minute. The page shows it as soon as it is there.</p></div></div>` : nothing}`;
}

function reportState(x: Dashboard) {
  const st = standing(x);
  if (!st.mark) return html`<div class="status-block">${icon('clock', { size: 18, cls: 'dim' })}<div><span>${st.word}</span></div></div>`;
  return statusBlock(st.mark, st.word, hasTime(x.last_sync) ? ago(x.last_sync) : '');
}

function reportsView(d: Dashboard, s: State, on: Handlers) {
  if (s.reportsError && !s.reports) return couldNotLoad({ title: 'The reports could not be listed', error: s.reportsError, retry: on.reloadReports });
  if (!s.reports) return loading('reports', 2);
  if (!s.reports.length) return none(mayStart('dashboards', d) ? 'None yet. “Render a report” makes the first one.' : 'None yet.');
  const keys = [...new Set(s.reports.flatMap(x => Object.keys(x.inputs || {})))].sort();
  const link = (x: Dashboard, text: unknown) => {
    const url = itemPath('dashboard', x.label, x.id);
    return html`<span class="title">${url ? html`<a href=${url}>${text}</a>` : text}</span>`;
  };
  const named: Column<Dashboard>[] = keys.length
    ? keys.map((key, i) => ({ name: plainName(key), head: i === 0, cell: x => (i === 0 ? link(x, (x.inputs || {})[key] || nameOf(x)) : (x.inputs || {})[key] || '') }))
    : [{ name: 'Report', head: true, cell: x => link(x, nameOf(x)) }];
  return html`<div class="table-scroll">${table({
    label: 'Reports made from this template',
    rows: s.reports,
    key: x => x.id,
    columns: [
      ...named,
      { name: 'Last refresh', width: '24%', cell: reportState },
      { name: 'Refreshes', width: '17%', cell: x => refreshesEvery(x.sync_interval) },
      { name: 'Made by', width: '19%', cell: x => (x.created_by ? person(x.created_by) : '') },
    ],
  })}</div>`;
}

function templateView(d: Dashboard, s: State, on: Handlers) {
  const inputs = promptInputs(d.prompt).map(plainName);
  return html`
    ${mayStart('dashboards', d) ? nothing : message({ kind: 'lock', title: 'You may not render reports from this template', note: `That takes the Dashboard admin role, or a place on the trigger list of ${runAsText(d)}, the service it runs as.` })}
    <section aria-labelledby="reports-head">
      ${sectionHead('Reports made from it', s.reports ? plural(s.reports.length, 'report') : '', { id: 'reports-head' })}
      <p class="section-note small dim">Each one is this prompt with ${inputs.length === 1 ? `its input, ${inputs[0]},` : `its inputs, ${inputs.join(' and ')},`} filled in.</p>
      ${reportsView(d, s, on)}
    </section>`;
}

function promptView(d: Dashboard, s: State, on: Handlers) {
  if (d.kind !== 'prompt' || !d.prompt) return nothing;
  return html`<section class="prompt">
    ${fold({ open: s.showPrompt, text: s.showPrompt ? 'Hide the prompt' : 'Show the prompt', onToggle: on.togglePrompt })}
    ${s.showPrompt ? html`${d.template_id ? html`<p class="small dim">Kept from when this report was first made. A refresh uses the template’s prompt as it is then.</p>` : nothing}
      <pre class="output mono as-written prompt-text" tabindex="0">${d.prompt}</pre>` : nothing}
  </section>`;
}

function headView(d: Dashboard, s: State, on: Handlers) {
  const template = isTemplate(d);
  const start = mayStart('dashboards', d);
  const busy = s.starting || !!s.watch;
  const buttons = [];
  if (!template && start) {
    buttons.push(html`<button type="button" class="button primary" aria-busy=${busy ? 'true' : nothing} @click=${on.refresh}
      title=${d.template_id ? 'Writes this report again, with its saved inputs and the template’s prompt as it is now.' : 'Refreshes it now. Its schedule stays as it is.'}>${busy ? 'Refreshing' : 'Refresh now'}</button>`);
  }
  if (template && start) buttons.push(html`<button type="button" class="button primary" @click=${on.render}>${icon('plus', { size: 16, weight: 'bold' })}Render a report</button>`);
  if (hasReport(d)) buttons.push(html`<button type="button" class="button" @click=${on.print}>Print or save as PDF</button>`);
  if (mayManage('dashboards') && d.source !== 'gitops') buttons.push(html`<button type="button" class="button" @click=${on.edit}>Edit</button>`);
  return pageHead({ title: nameOf(d), note: d.description, actions: buttons.length ? buttons : null, back: BACK });
}

function errorView(s: State, on: Handlers) {
  const head = pageHead({ title: 'Dashboard', back: BACK });
  const status = s.error?.status;
  if (s.moved) {
    return html`${head}${message({
      kind: 'info', title: `This dashboard is under the team ${s.moved.label} now`,
      action: html`<a class="button" href=${itemPath('dashboard', s.moved.label, s.moved.id)}>Open it there</a>`,
    })}`;
  }
  if (status === 403) return html`${head}${message({ kind: 'lock', title: 'You may not see this dashboard', note: 'It is shown only to the viewers it names. A dashboard admin can add you to them.' })}`;
  if (status === 404) return html`${head}${couldNotLoad({ title: 'There is no such dashboard', note: 'It may have been deleted, or its address mistyped.' })}`;
  return html`${head}${couldNotLoad({ title: 'The dashboard could not be read', error: s.error, note: 'It still refreshes on its schedule.', retry: on.reload })}`;
}

function pageView(s: State, on: Handlers) {
  if (s.error) return errorView(s, on);
  const d = s.item;
  if (!d) return html`<a class="back-link" href=${BACK.href}>${icon('back', { size: 16 })}${BACK.label}</a>${loading('the dashboard', 3)}`;
  const prompt = d.kind === 'prompt';
  const every = (s.watch || waitsForReport(d) ? POLL_WAITING_MS : POLL_MS) / 1000;
  return html`
    ${s.lost ? notice({ kind: 'alert', text: `The dashboard could not be read again just now. This is what was read at ${fmtClock(s.readAt)} UTC, and the page keeps trying.` }) : nothing}
    ${headView(d, s, on)}
    ${d.last_error && !prompt ? message({ kind: 'alert', title: 'The last refresh failed', note: html`<span class="wrap">${hasTime(d.last_sync) ? `${fmtDateTime(d.last_sync)}: ` : ''}${d.last_error}</span>` }) : nothing}
    ${isTemplate(d) ? templateView(d, s, on) : prompt ? reportView(d) : sourcesView(d, s, on)}
    ${promptView(d, s, on)}
    <p class="page-foot small dim">This page reads the dashboard again every ${every} seconds, last at ${fmtClock(s.readAt)} UTC.</p>`;
}

function stateOf(d: Dashboard, watching: boolean) {
  const prompt = d.kind === 'prompt';
  if (isTemplate(d)) return { lead: icon('info', { size: 18, cls: 'dim' }), word: 'Template', more: 'It is not rendered itself. A report is made from it by filling in its inputs, and then refreshes on its own.' };
  if (watching) return { lead: mark('working'), word: 'Refreshing', more: 'This page shows the result when it lands.' };
  if (d.last_error) return { lead: mark('failed'), word: prompt ? 'The last render failed' : 'The last refresh failed', more: d.last_error };
  if (waitsForReport(d)) return { lead: mark('working'), word: 'Writing the report', more: 'This can take up to a minute.' };
  const broken = sourceErrors(d);
  if (broken) return { lead: mark('failed'), word: `${broken} of ${plural((d.sources || []).length, 'source')} could not be read`, more: html`Refreshed ${ago(d.last_sync)}.` };
  if (hasTime(d.last_sync)) return { lead: mark('done'), word: 'Refreshed', more: ago(d.last_sync) };
  return { lead: icon('clock', { size: 18, cls: 'dim' }), word: 'Not refreshed yet', more: mayStart('dashboards', d) ? 'Refresh it now, or wait for its schedule.' : 'It refreshes on its schedule.' };
}

function showsText(d: Dashboard) {
  if (d.template_id) {
    const url = itemPath('dashboard', d.label, d.template_id);
    return html`A report from the template ${url ? html`<a href=${url}>${d.template_id}</a>` : d.template_id}`;
  }
  if (isTemplate(d)) return 'A template for reports';
  if (d.kind === 'prompt') return 'A report written from a prompt';
  return plural((d.sources || []).length, 'source');
}

function paneView(s: State, on: Handlers, confirm: Confirmer) {
  const d = s.item;
  if (!d) return nothing;
  const st = stateOf(d, !!s.watch);
  const prompt = d.kind === 'prompt';
  const template = isTemplate(d);
  const managed = d.source === 'gitops';
  const skills = d.skills || [];
  const viewers = d.viewers || [];
  return html`<h2 class="type-details">About this dashboard</h2>
    <div class="status-block">${st.lead}<div><h3>${st.word}</h3><p class="small wrap">${st.more}</p></div></div>
    ${managed ? managedNote('dashboards', s.gitops, d) : nothing}
    ${facts([
      ['Team', d.label],
      ['Shows', showsText(d)],
      ['Inputs', template ? promptInputs(d.prompt).map(plainName).join(', ') : null],
      [template ? 'Its reports refresh' : 'Refreshes', refreshesEvery(d.sync_interval)],
      ['Last refresh', hasTime(d.last_sync) ? fmtDateTime(d.last_sync) : null],
      ['Runs as', prompt ? html`${runAsText(d)}${d.run_as ? nothing : html` <span class="dim">(its team)</span>`}` : null],
      ['Pinned skills', prompt ? (skills.length ? html`<span class="tags end">${skills.map(tag)}</span>` : 'None') : null],
      ['Shown to', viewers.length ? html`Only ${viewersText(viewers)}` : 'Everyone who may use the console'],
      ['Created by', d.created_by ? person(d.created_by) : null],
      ['Created', hasTime(d.created_at) ? fmtDateTime(d.created_at) : null],
      ['Dashboard ID', html`<span class="code wrap">${d.id}</span>`],
    ])}
    ${managed && s.gitops && s.gitops.enabled ? html`<h3 class="subhead">Read from git</h3>${gitopsFacts('dashboards', s.gitops, { syncing: s.syncing, onSync: on.sync })}` : nothing}
    ${mayManage('dashboards') && !managed ? (confirm.isOpen('delete') ? confirm.view('delete') : html`<div class="actions end"><button type="button" class="button danger" @click=${on.remove}>Delete dashboard</button></div>`) : nothing}`;
}

interface Fields {
  label: string;
  run_as: string;
}

interface OfferedSkill {
  id: string;
  name: string;
  description?: string;
  /** Pinned, but no longer among the skills. */
  missing?: boolean;
}

function openRenderForm(d: Dashboard, onStarted: (answer: RenderAnswer) => void) {
  const inputs = promptInputs(d.prompt);
  openSheet({
    title: 'Render a report',
    note: nameOf(d),
    saveLabel: 'Render report',
    view: () => html`<p class="small">The report is written by a session of ${runAsText(d)}, which counts toward usage. It then refreshes on its own.</p>
      ${inputs.map(name => textField({ name: `input.${name}`, label: plainName(name), maxlength: 200, required: true, hint: `Takes the place of {{${name}}} in the prompt.` }))}
      ${textField({ name: 'interval', label: 'Refresh interval', placeholder: d.sync_interval || '5m', code: true, hint: `Optional, such as 5m or 1h. Left empty, the report refreshes ${refreshesEvery(d.sync_interval).toLowerCase()}, as the template says.` })}`,
    async save(values) {
      const given = Object.fromEntries(inputs.map(name => [name, textOf(values, `input.${name}`)]));
      const missing = inputs.filter(name => !given[name]);
      if (missing.length) throw new Error(`Fill in ${missing.map(plainName).join(' and ')}.`);
      const answer = await api.post(to('/api/dashboards/{label}/{id}/render', d), { inputs: given, interval: textOf(values, 'interval') });
      return () => onStarted(answer);
    },
  });
}

function openEditForm(d: Dashboard, skills: SkillsSkill[], onSaved: (saved: Dashboard) => void) {
  const ownRun = d.kind === 'prompt' && !d.template_id;
  const picked = new Set(d.skills || []);
  const known = new Set(skills.map(k => k.id));
  const offered: OfferedSkill[] = [...skills.filter(k => k.kind === 'builtin' || k.enabled), ...[...picked].filter(id => !known.has(id)).map(id => ({ id, name: id, missing: true }))];
  const read = (values: Fields) => ({
    label: values.label,
    ...(ownRun ? { run_as: values.run_as, skills: offered.filter(k => picked.has(k.id)).map(k => k.id) } : {}),
  });
  const before = read({ label: d.label || '', run_as: d.run_as || '' });
  openSheet({
    title: 'Edit dashboard',
    note: nameOf(d),
    saveLabel: 'Save changes',
    view: () => html`
      ${textField({ name: 'label', label: 'Team', value: d.label || '', maxlength: 63, code: true, required: true,
        hint: `Lowercase letters, digits and hyphens. A new team moves the dashboard${ownRun ? ', and every report made from it,' : ''} to a new address with its data.` })}
      ${ownRun ? html`
        ${textField({ name: 'run_as', label: 'Runs as', value: d.run_as || '', placeholder: d.label || '', code: true, hint: 'The service principal its renders act as. It must be a service in the access policy. Empty runs it as its team.' })}
        <fieldset class="form-row checks">
          <legend class="field-label">Pinned skills</legend>
          ${offered.length ? offered.map(k => html`<label class="check" title=${k.missing ? 'This skill no longer exists' : k.description || nothing}><input type="checkbox" .checked=${picked.has(k.id)}
            @change=${(e: Event) => { if (checkedOf(e)) picked.add(k.id); else picked.delete(k.id) }}><span>${k.name || k.id}${k.missing ? html` <span class="dim">(no longer exists)</span>` : nothing}</span></label>`) : html`<p class="small dim">No skills exist yet.</p>`}
          <p class="field-hint small dim">Pinned to every render, which loads the first four its service may use.</p>
        </fieldset>` : nothing}
      <p class="form-row small dim">Its sources, prompt and schedule are changed by asking arbetern in a session, or in the repository that dashboards are read from.</p>`,
    async save(values) {
      const body = read({ label: textOf(values, 'label'), run_as: textOf(values, 'run_as') });
      if (!body.label) throw new Error('Name the team that owns it.');
      const changes = changedFields(before, body);
      if (!changes) return undefined;
      const saved = await api.patch(to('/api/dashboards/{label}/{id}', d), changes);
      return () => onSaved(saved);
    },
  });
}

function openTemplateNote(d: Dashboard, from: Dashboard) {
  const url = itemPath('dashboard', d.label, d.template_id);
  const sheet = openSheet({
    title: 'Edit dashboard',
    note: nameOf(d),
    view: () => html`<p>This report is made from the template <strong>${nameOf(from)}</strong> and takes its team, the service it runs as and its skills from it. A new team on the template moves this report with it.</p>
      ${url ? html`<p class="form-row"><a href=${url} @click=${() => sheet.close()}>Open the template</a></p>` : nothing}`,
  });
}

export default {
  mount(ctx: PageContext) {
    const s: State = {
      item: null, error: null, moved: null, lost: false, readAt: '', gitops: null, syncing: false,
      starting: false, watch: null, reports: null, reportsError: null, open: new Set(), showPrompt: false,
    };
    let timer = 0;
    const confirm = confirmer(() => draw());

    const draw = () => ctx.render(html`<main class="page">${pageView(s, on)}</main>
      ${s.error ? nothing : html`<aside class="pane" aria-label="About this dashboard">${s.item ? paneView(s, on, confirm) : nothing}</aside>`}`);

    async function loadReports() {
      const d = s.item;
      if (!d || !isTemplate(d)) return;
      const all = await api.settle(api.get(to('/api/dashboards', { label: d.label })));
      if (!ctx.alive() || s.item !== d) return;
      s.reportsError = all.error || null;
      if (!all.error) s.reports = (all.data || []).filter(x => x.template_id === d.id).sort((a, b) => nameOf(a).localeCompare(nameOf(b)));
      draw();
    }

    // A refresh that was started here is watched until the dashboard's last sync moves, or for a quarter of an hour.
    function settleWatch(d: Dashboard) {
      const w = s.watch;
      if (!w) return;
      const landed = (d.last_sync || '') !== w.since;
      if (!landed && w.key === keyOf(d) && Date.now() <= w.until) return;
      s.watch = null;
      if (landed) toast(d.last_error ? `The refresh of ${nameOf(d)} failed` : `${nameOf(d)} was refreshed`, { alert: !!d.last_error });
    }

    async function fail(error: ApiError, id: string) {
      s.error = error;
      s.moved = null;
      if (error.status === 404) {
        const all = await api.settle(api.get('/api/dashboards'));
        if (!ctx.alive()) return;
        const found = (all.data || []).filter(d => d.id === id);
        s.moved = (found.length === 1 && found[0]) || null;
      }
      draw();
    }

    async function load(quiet = false) {
      clearTimeout(timer);
      const { label = '', id = '' } = ctx.params;
      const [item, gitops] = await Promise.all([api.settle(api.get(to('/api/dashboards/{label}/{id}', { label, id }))), loadGitops('dashboards')]);
      if (!ctx.alive()) return;
      if (item.error) {
        // A dashboard that is gone, or was taken from the person's view, must not stay on screen; any other failure of a later read may.
        const gone = item.error.status === 404 || item.error.status === 403;
        if (!quiet || !s.item || gone) { await fail(item.error, id); return }
        s.lost = true;
      } else {
        const first = !s.item;
        s.item = item.data;
        s.error = null;
        s.lost = false;
        s.readAt = new Date().toISOString();
        s.gitops = gitops;
        if (first) s.showPrompt = isTemplate(item.data);
        settleWatch(item.data);
        ctx.title(nameOf(item.data));
        loadReports();
      }
      draw();
      timer = ctx.later(s.watch || waitsForReport(s.item) ? POLL_WAITING_MS : POLL_MS, () => load(true));
    }

    const on: Handlers = {
      reload: () => { s.error = null; draw(); return load() },
      reloadReports: () => loadReports(),
      open: key => { s.open.add(key); draw() },
      togglePrompt: () => { s.showPrompt = !s.showPrompt; draw() },
      print: () => window.print(),
      async copy(query) {
        try {
          await copyText(query);
          toast('The query was copied. “Open in Datadog” shows the same hours; paste the query there.');
        } catch (err) {
          toastError(err, 'The query was not copied.');
        }
      },
      async refresh() {
        const d = s.item;
        if (!d || s.starting || s.watch) return;
        s.starting = true;
        draw();
        let running = false;
        try {
          await api.post(to('/api/dashboards/{label}/{id}/refresh', d));
        } catch (err) {
          // 409: a refresh of it runs already, and the page waits for that one like for its own.
          running = err instanceof api.ApiError && err.status === 409;
          if (!running) {
            s.starting = false;
            if (ctx.alive()) draw();
            toastError(err, 'The refresh did not start.');
            return;
          }
        }
        s.starting = false;
        if (!ctx.alive()) return;
        s.watch = { key: keyOf(d), since: d.last_sync || '', until: Date.now() + REFRESH_WATCH_MS };
        toast(running ? `A refresh of ${nameOf(d)} is running already. This page shows its result when it lands.` : `Refreshing ${nameOf(d)}. This page shows the result when it lands.`);
        draw();
        clearTimeout(timer);
        timer = ctx.later(POLL_WAITING_MS, () => load(true));
      },
      render() {
        const d = s.item;
        if (!d) return;
        openRenderForm(d, answer => {
          toast('The report is being written');
          const url = itemPath('dashboard', d.label, answer && answer.id);
          if (url) ctx.go(url); else loadReports();
        });
      },
      async edit() {
        const d = s.item;
        if (!d) return;
        const ownRun = d.kind === 'prompt' && !d.template_id;
        const [skills, from] = await Promise.all([
          ownRun ? api.settle(api.get('/api/skills')) : null,
          d.template_id ? api.settle(api.get(to('/api/dashboards/{label}/{id}', { label: d.label, id: d.template_id }))) : null,
        ]);
        if (!ctx.alive() || s.item !== d) return;
        if (from && !from.error) { openTemplateNote(d, from.data); return }
        openEditForm(d, (skills && skills.data) || [], saved => {
          toast(`${nameOf(d)} was saved`);
          if (saved && saved.label && saved.label !== d.label) { ctx.go(itemPath('dashboard', saved.label, saved.id) || BACK.href); return }
          if (ctx.alive()) load(true);
        });
      },
      remove() {
        const d = s.item;
        if (!d) return;
        confirm.ask('delete', {
          title: `Delete ${nameOf(d)}?`, note: DELETE_NOTE, yes: 'Delete dashboard', failed: 'The dashboard was not deleted.',
          run: async () => {
            await api.del(to('/api/dashboards/{label}/{id}', d));
            toast(`${nameOf(d)} was deleted`);
            ctx.go(BACK.href);
          },
        });
      },
      async sync() {
        s.syncing = true;
        draw();
        try {
          await syncGitops('dashboards', ctx.alive);
        } finally {
          s.syncing = false;
          if (ctx.alive()) load(true);
        }
      },
    };

    draw();
    return load();
  },
};
