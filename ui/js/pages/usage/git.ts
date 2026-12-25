import type { PullstatsSummary, PullstatsFigures, PullstatsRow, PullstatsSyncInfo, GithubAuthoredPR } from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { fmtInt, fmtHours, hasTime, pct, sharePct, plural, tok } from '../../format.js';
import { windowLabel } from '../../state.js';
import { sourceParts, periodOf, pointLabel, spreadSpec } from '../../lib/usage.js';
import { OPENED, MERGED, CLOSED, origin, pullTitle, pullStanding } from '../../lib/pulls.js';
import { sectionHead } from '../../parts/layout.js';
import { none } from '../../parts/states.js';
import { table } from '../../parts/table.js';
import { person, ago } from '../../parts/people.js';
import { status } from '../../parts/marks.js';
import { plot, splitBar, spark } from '../../parts/figures.js';

interface Measure {
  name: string;
  of: (f: PullstatsFigures) => number;
  text: (value: number) => string;
  known?: (f: PullstatsFigures) => boolean;
  level?: boolean;
}

const SERIES = [OPENED, MERGED, CLOSED];
// known says whether there is anything to work the figure out from; level marks a figure of one moment, not of the window.
const MEASURES: Measure[] = [
  { name: 'Merged', of: f => f.merged, text: fmtInt },
  { name: 'Closed without a merge', of: f => f.closed, text: fmtInt },
  { name: 'Merge rate', of: f => f.merge_rate * 100, text: pct, known: f => f.merged + f.closed > 0 },
  { name: 'Median time to a merge', of: f => f.median_merge_hours, text: fmtHours, known: f => f.merged > 0 },
  { name: 'Open now', of: f => f.open, text: fmtInt, level: true },
  { name: 'Lines merged', of: f => f.additions + f.deletions, text: tok },
];

const known = (m: Measure, f: PullstatsFigures) => !m.known || m.known(f);
const textOf = (m: Measure, f: PullstatsFigures) => (known(m, f) ? m.text(m.of(f)) : html`<span class="dim">Nothing to count</span>`);
const lines = (f: Pick<PullstatsFigures, 'additions' | 'deletions'>) => `+${tok(f.additions)} −${tok(f.deletions)}`;
const hours = (h: number) => (h < 24 ? `${h} h` : plural(h / 24, 'day'));
const took = (p: GithubAuthoredPR) => (p.closed_at ? fmtHours((Date.parse(p.closed_at) - Date.parse(p.created_at)) / 3600000) : html`<span class="dim">Still open</span>`);
const part = (title: unknown, id: string, note: unknown, body: unknown, roomy = false) => html`<section class=${roomy ? 'roomy' : nothing} aria-labelledby=${id}>${sectionHead(title, note, { id })}${body}</section>`;
const scroll = (content: unknown) => html`<div class="table-scroll">${content}</div>`;

function syncLine(s: PullstatsSyncInfo) {
  if (!hasTime(s.synced_at)) return s.error ? html`${status('failed', 'GitHub could not be read')}<br>${s.error}` : 'Waiting for the first read of GitHub.';
  if (s.error) return html`${status('failed', 'The last read of GitHub failed')}<br>${s.error}. The figures are from ${ago(s.synced_at)}.`;
  const every = s.every_minutes % 60 ? plural(s.every_minutes, 'minute') : plural(s.every_minutes / 60, 'hour');
  return html`Read from GitHub ${ago(s.synced_at)}, and again every ${every}.`;
}

function changeLine(d: PullstatsSummary) {
  if (!d.previous || !d.days) return nothing;
  const by = d.totals.opened - d.previous.opened;
  const than = `the ${d.days} days before`;
  return html`<p class="dim small">${by === 0 ? `The same as in ${than}.` : `${fmtInt(Math.abs(by))} ${by > 0 ? 'more' : 'fewer'} than in ${than}.`}</p>`;
}

function trendPlot(d: PullstatsSummary) {
  const points = d.trend || [];
  if (!points.length) return nothing;
  return plot({
    kind: 'line', label: `${periodOf(points)} pull requests`, xAs: 'day', xName: periodOf(points) === 'Daily' ? 'Day (UTC)' : 'Days (UTC)', height: 260,
    x: points.map(p => Date.parse(`${p.key}T00:00:00Z`) / 1000),
    xLabel: i => {
      const p = points[i];
      return p ? pointLabel(p) : '';
    },
    series: SERIES.map(s => ({ name: s.name, slot: s.slot, values: points.map(s.of) })),
  });
}

function measuresView(d: PullstatsSummary) {
  const before = d.previous && d.days ? d.previous : null;
  const trend = d.trend || [];
  return scroll(table({
    label: 'Pull request figures', rows: MEASURES, key: m => m.name,
    columns: [
      { name: 'Figure', head: true, cell: m => m.name },
      { name: d.days ? `Last ${d.days} days` : 'All time', width: '20%', num: true, cell: m => textOf(m, d.totals) },
      before && { name: `The ${d.days} days before`, width: '24%', num: true,
        cell: m => (known(m, before) ? html`${m.text(m.of(before))}${m.level ? html`<div class="small dim">${d.days} days ago</div>` : nothing}` : html`<span class="dim">Nothing to count</span>`) },
      { name: 'Over the window', width: '150px', cell: m => spark(trend.map(p => (known(m, p) ? m.of(p) : 0)), { label: `${m.name} over the window` }) },
    ],
  }));
}

function figuresTable(label: string, what: string, rows: PullstatsRow[] | null, nameOf: (row: PullstatsRow) => unknown, withLines = false) {
  if (!rows || !rows.length) return none('No pull request in this window.');
  const count = (name: string, value: (row: PullstatsRow) => unknown, width = '72px') => ({ name, width, num: true, cell: value });
  return scroll(table({
    label, rows, key: (r, i) => `${r.key}:${i}`,
    columns: [
      { name: what, head: true, cell: nameOf },
      count('Opened', r => fmtInt(r.opened)),
      count('Merged', r => fmtInt(r.merged)),
      count('Closed', r => fmtInt(r.closed)),
      count('Merge rate', r => sharePct(r.merge_rate, r.merged + r.closed), '92px'),
      count('Median', r => fmtHours(r.median_merge_hours), '76px'),
      count('Open', r => fmtInt(r.open), '56px'),
      withLines && count('Lines merged', r => lines(r), '128px'),
    ],
  }));
}

function pullsTable(d: PullstatsSummary) {
  const rows = d.pulls || [];
  if (!rows.length) return none('No pull request in this window.');
  return scroll(table({
    label: 'Pull requests', rows, key: p => `${p.repo}#${p.number}`,
    columns: [
      { name: 'Pull request', head: true, cell: pullTitle },
      { name: 'Opened for', width: '17%', cell: origin },
      { name: 'State', width: '15%', cell: p => { const at = pullStanding(p); return status(at.mark, at.word) } },
      { name: 'Lines', width: '118px', num: true, cell: lines },
      { name: 'Opened', width: '104px', cell: p => ago(p.created_at) },
      { name: 'Ended', width: '104px', cell: p => (hasTime(p.closed_at) ? ago(p.closed_at) : html`<span class="dim">Open</span>`) },
      { name: 'Took', width: '92px', num: true, cell: took },
    ],
  }));
}

/** The Git view of the Usage page, from the answer of /api/pulls/summary. */
export function gitView(d: PullstatsSummary) {
  const synced = hasTime(d.sync.synced_at);
  const t = d.totals;
  const head = html`<div class="split-columns usage-top">
    <div>
      <p class="figure">${synced ? fmtInt(t.opened) : 'Not read yet'}</p>
      <p class="dim small">${synced ? `${t.opened === 1 ? 'Pull request' : 'Pull requests'} opened, ${windowLabel()}. ${fmtInt(t.merged)} merged, ${fmtInt(t.closed)} closed without a merge.`
        : 'The figures appear once every pull request has been read.'}</p>
      ${synced ? changeLine(d) : nothing}
      <p class="small dim usage-source">${syncLine(d.sync)}</p>
    </div>
    <div class="wide">${synced ? trendPlot(d) : nothing}</div>
  </div>`;
  if (!synced) return head;

  const people = d.by_user || [];
  const automations = d.by_automation || [];
  const unnamed = t.opened - [...people, ...automations].reduce((n, r) => n + r.opened, 0);
  const sources = sourceParts(d.by_source, OPENED.of);
  const shown = (d.pulls || []).length;
  return html`${head}
    ${part('The window in figures', 'git-figures', null, measuresView(d))}
    <div class="split-columns">
      ${part('How long a merge takes', 'git-spread', d.merge_time.count ? `${plural(d.merge_time.count, 'merge')}, ${windowLabel()}` : null,
        d.merge_time.count ? plot(spreadSpec({ label: 'Merged pull requests by how long they took', name: 'Pull requests', xName: 'Took', spread: d.merge_time, bound: hours, height: 220 })) : none('No pull request was merged in this window.'))}
      ${part('Where they come from', 'git-source', null, sources.length ? splitBar({ label: 'Pull requests opened, by where they came from', parts: sources }) : none('No pull request was opened in this window.'))}
    </div>
    <div class="split-columns">
      ${part('By person', 'git-person', people.length ? plural(people.length, 'person', 'people') : null, html`${figuresTable('Pull requests by person', 'Person', people, r => person(r.origin && r.origin.id, r.origin && r.origin.name))}
        ${unnamed > 0 ? html`<p class="small dim table-note">${plural(unnamed, 'more was', 'more were')} opened without saying for whom.</p>` : nothing}`, true)}
      ${part('By workflow, dashboard or project', 'git-automation', null, figuresTable('Pull requests by workflow, dashboard or project', 'Name', automations, origin), true)}
    </div>
    ${part('By repository', 'git-repo', d.by_repo && d.by_repo.length ? plural(d.by_repo.length, 'repository', 'repositories') : null, figuresTable('Pull requests by repository', 'Repository', d.by_repo, r => r.key, true))}
    ${part('Pull requests', 'git-pulls', d.active ? `${shown < d.active ? `the newest ${fmtInt(shown)} of ${fmtInt(d.active)}` : fmtInt(d.active)}, ${windowLabel()}` : null, pullsTable(d))}
    <p class="small dim usage-foot">Opened, merged and closed each count on the UTC day they happened. Closed means closed without a merge.</p>`;
}
