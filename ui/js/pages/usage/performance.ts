import type { PerformanceSummary, MetricsTurnRow, MetricsCountRow, MetricsCallRow, MetricsToolRow, MetricsTurn, QueueTopicStat, LlmHealth } from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { fmtInt, plural, pct, fmtDay, fmtDateTime, capital } from '../../format.js';
import type { Numeric } from '../../format.js';
import { windowLabel } from '../../state.js';
import { sourceName, ms, periodOf, trendSpec, spreadSpec, outcomeName, sharpPct } from '../../lib/usage.js';
import { outcomeLabel } from '../../lib/inference.js';
import { sectionHead, facts, tag } from '../../parts/layout.js';
import { none } from '../../parts/states.js';
import { table } from '../../parts/table.js';
import { status } from '../../parts/marks.js';
import { plot, rankBars } from '../../parts/figures.js';

/** What the page lends a view so that a table can be shown in full: the tables that are, and how to add one. */
export interface ViewTools {
  more: Set<string>;
  showMore: (name: string) => void;
}

const ROWS = 12;
const TOOLS = 15;
// Shares in percent above which a figure is marked as a failure.
const LIMITS = { unanswered: 10, retries: 10, calls: 5, tools: 20 };
const PLANNER_ENDS: [outcome: string, width: number][] = [['slow', 80], ['invalid', 80], ['down', 98], ['busy', 58]];
const ANSWERED = new Set(['completed', 'succeeded']);
const FAILED = new Set(['failed', 'error']);

const dec = (v: Numeric) => (Number(v) || 0).toFixed(2).replace(/\.?0+$/, '');
const bound = (v: number) => ms(v).replace('.0', '');
const share = (n: number, of: number) => (of ? (n / of) * 100 : 0);
const part = (title: unknown, id: string, note: unknown, body: unknown, roomy = false) => html`<section class=${roomy ? 'roomy' : nothing} aria-labelledby=${id}>${sectionHead(title, note, { id })}${body}</section>`;
const scroll = (content: unknown) => html`<div class="table-scroll">${content}</div>`;

function turnTable(label: string, rows: MetricsTurnRow[] | null, nameOf: (row: MetricsTurnRow) => unknown) {
  if (!rows || !rows.length) return none('No turn in this window.');
  return scroll(table({
    label, rows: rows.slice(0, ROWS), key: r => r.key,
    columns: [
      { name: 'Name', head: true, cell: nameOf },
      { name: 'Turns', width: '72px', num: true, cell: r => fmtInt(r.latency.count) },
      { name: 'Median', width: '78px', num: true, cell: r => ms(r.latency.p50_ms) },
      { name: 'p95', width: '78px', num: true, cell: r => ms(r.latency.p95_ms) },
      { name: 'Rounds', width: '74px', num: true, cell: r => dec(r.avg_rounds) },
      { name: 'Tools', width: '64px', num: true, cell: r => dec(r.avg_tool_calls) },
      { name: 'Unanswered', width: '104px', num: true, cell: r => sharpPct(r.latency.fail_pct, LIMITS.unanswered) },
    ],
  }));
}

function endsView(rows: MetricsCountRow[] | null) {
  if (!rows || !rows.length) return none('No turn in this window.');
  return rankBars({
    label: 'How turns end', rows, name: r => outcomeName(r.key), note: r => `${pct(r.pct)} of turns`, value: r => r.count,
    tone: r => (ANSWERED.has(r.key) ? 'now' : FAILED.has(r.key) ? 'failure' : 'quiet'),
  });
}

function queueView(rows: QueueTopicStat[] | undefined) {
  if (!rows || !rows.length) return none('No deferred work is registered.');
  return html`${table({
    label: 'Deferred work', rows, key: r => r.topic,
    columns: [
      { name: 'Topic', head: true, cell: r => html`<span class="code">${r.topic}</span>` },
      { name: 'Waiting', width: '92px', num: true, cell: r => fmtInt(r.pending) },
      { name: 'Oldest', width: '92px', num: true, cell: r => r.oldest_age || html`<span class="dim">None</span>` },
    ],
  })}<p class="small dim table-note">Work handed off so that nobody waits on it. A backlog that keeps growing means the fleet is behind.</p>`;
}

function servicesView(deps: LlmHealth[] | undefined) {
  if (!deps || !deps.length) return none('No optional service is set up.');
  return html`${table({
    label: 'Optional services', rows: deps, key: d => d.service,
    columns: [
      { name: 'Service', head: true, cell: d => html`<span class="code">${d.service}</span>` },
      { name: 'State', width: '124px', cell: d => (d.healthy ? status('done', 'Healthy') : status('failed', 'Skipped')) },
      { name: 'Why', width: '44%', cell: d => (d.healthy ? nothing : `${plural(d.failures || 0, 'failure')}, next try in ${d.retry_in || 'a moment'}`) },
    ],
  })}<p class="small dim table-note">These run alongside a turn and their result is optional. One that starts failing is left out of the path, and tried again after the time shown.</p>`;
}

function callTable(rows: MetricsCallRow[]) {
  if (!rows.length) return none('No model call in this window.');
  return scroll(table({
    label: 'Model backends', rows: rows.slice(0, ROWS), key: r => r.key,
    columns: [
      { name: 'Model', head: true, cell: r => r.key },
      { name: 'Calls', width: '84px', num: true, cell: r => fmtInt(r.latency.count) },
      { name: 'Median', width: '84px', num: true, cell: r => ms(r.latency.p50_ms) },
      { name: 'p95', width: '84px', num: true, cell: r => ms(r.latency.p95_ms) },
      { name: 'Retried', width: '92px', num: true, cell: r => sharpPct(r.retry_pct, LIMITS.retries) },
      { name: 'Rate-limited', width: '112px', num: true, cell: r => fmtInt(r.rate_limited) },
      { name: 'Failed', width: '92px', num: true, cell: r => sharpPct(r.latency.fail_pct, LIMITS.calls) },
    ],
  }));
}

function plannerTable(rows: MetricsCallRow[]) {
  if (!rows.length) return none('No call to the inference model in this window.');
  const count = (name: string, width: number, value: (row: MetricsCallRow) => unknown) => ({ name, width: `${width}px`, num: true, cell: value });
  return html`<div class="table-scroll"><div class="usage-wide">${table({
    label: 'Inference model', rows, key: r => r.key,
    columns: [
      { name: 'Call', head: true, cell: r => r.key },
      count('Calls', 66, r => fmtInt(r.latency.count)),
      count('Median', 76, r => ms(r.latency.p50_ms)),
      count('p95', 70, r => ms(r.latency.p95_ms)),
      count('Slowest', 76, r => ms(r.latency.max_ms)),
      count('Answered', 84, r => { const answered = share((r.outcomes || {}).used || 0, r.latency.count); return 100 - answered > LIMITS.calls ? status('failed', pct(answered)) : pct(answered) }),
      ...PLANNER_ENDS.map(([key, width]) => count(capital(outcomeLabel(key)), width, r => fmtInt((r.outcomes || {})[key] || 0))),
      count('Not sent', 78, r => fmtInt(r.unsent || 0)),
      count('Read', 70, r => fmtInt(Math.round((r.read || 0) / (r.latency.count || 1)))),
      count('From cache', 94, r => pct(share(r.cached || 0, (r.read || 0) + (r.cached || 0)))),
      count('Written', 76, r => fmtInt(Math.round((r.wrote || 0) / (r.latency.count || 1)))),
    ],
  })}</div></div>`;
}

function toolTable(rows: MetricsToolRow[] | null, view: ViewTools) {
  if (!rows || !rows.length) return none('No tool call in this window.');
  const shown = view.more.has('tools') ? rows : rows.slice(0, TOOLS);
  return html`${scroll(table({
    label: 'Tool calls', rows: shown, key: r => r.key,
    columns: [
      { name: 'Tool', head: true, cell: r => html`<span class="code">${r.key}</span>` },
      { name: 'Calls', width: '84px', num: true, cell: r => fmtInt(r.latency.count) },
      { name: 'Median', width: '84px', num: true, cell: r => ms(r.latency.p50_ms) },
      { name: 'p95', width: '84px', num: true, cell: r => ms(r.latency.p95_ms) },
      { name: 'Slowest', width: '92px', num: true, cell: r => ms(r.latency.max_ms) },
      { name: 'Errors', width: '92px', num: true, cell: r => sharpPct(r.latency.fail_pct, LIMITS.tools) },
    ],
  }))}${rows.length > shown.length ? html`<p class="table-note"><button type="button" class="link" @click=${() => view.showMore('tools')}>Show all ${fmtInt(rows.length)} tools</button></p>` : nothing}`;
}

function slowestTable(turns: MetricsTurn[] | null) {
  if (!turns || !turns.length) return none('No turn has been recorded yet.');
  return scroll(table({
    label: 'Slowest turns', rows: turns, key: (e, i) => `${e.at}:${i}`,
    columns: [
      { name: 'When', width: '128px', cell: e => fmtDateTime(e.at, true) },
      { name: 'Team', cell: e => (e.label ? tag(e.label) : html`<span class="dim">None</span>`) },
      { name: 'From', cell: e => sourceName(e.source) },
      { name: 'How it ended', cell: e => outcomeName(e.outcome) },
      { name: 'Took', width: '84px', num: true, cell: e => ms(e.duration_ms) },
      { name: 'Model', width: '84px', num: true, cell: e => ms(e.model_ms) },
      { name: 'Tools', width: '84px', num: true, cell: e => ms(e.tool_ms) },
      { name: 'Rounds', width: '76px', num: true, cell: e => fmtInt(e.rounds) },
    ],
  }));
}

/** The Performance view of the Usage page, from the answer of /api/metrics/summary. */
export function performanceView(d: PerformanceSummary, view: ViewTools) {
  const t = d.turns || {};
  const l = t.latency || {};
  const rt = d.runtime || {};
  const points = d.daily || [];
  const calls = d.by_call || [];
  return html`<div class="split-columns usage-top">
      <div>
        <p class="figure">${l.count ? ms(l.p50_ms) : 'No turns'}</p>
        <p class="dim small">${l.count ? `Median response over ${plural(l.count, 'turn')}, ${windowLabel()}` : `No turn was recorded in the ${windowLabel()}.`}</p>
        ${l.count ? facts([
          ['95 of 100 turns answer within', ms(l.p95_ms)],
          ['Slowest turn', ms(l.max_ms)],
          ['First round', ms((t.first_response || {}).p50_ms)],
          ['Answered', (l.fail_pct || 0) > LIMITS.unanswered ? status('failed', pct(100 - l.fail_pct)) : pct(100 - (l.fail_pct || 0))],
          ['Time in tools', pct(t.tool_pct)],
          ['Output speed', t.tokens_per_sec ? `${Number(t.tokens_per_sec).toFixed(1)} tokens a second` : null],
        ]) : nothing}
        <p class="small dim usage-source">This replica has been up ${rt.uptime || 'an unknown time'}, with ${fmtInt(rt.goroutines)} goroutines and ${fmtInt(rt.heap_mb)} MB of heap.</p>
      </div>
      <div class="wide">${points.length ? plot(trendSpec({ label: `${periodOf(points)} p95 response time`, name: 'p95 response time', points,
        value: p => (p.latency && p.latency.count ? p.latency.p95_ms : 0), spans: true, height: 260 })) : nothing}</div>
    </div>
    <div class="split-columns">
      ${part('How long a turn takes', 'perf-spread', l.count ? `${plural(l.count, 'turn')}, ${windowLabel()}` : null,
        l.count && (l.buckets || []).length ? plot(spreadSpec({ label: 'Turns by how long they took', name: 'Turns', xName: 'Took', spread: l, bound, height: 240 })) : none('No turn in this window.'))}
      ${part('How turns end', 'perf-ends', null, endsView(d.by_outcome))}
    </div>
    ${d.estimated_through ? html`<p class="small dim usage-estimated">The two tables below are estimated for the days up to ${fmtDay(`${d.estimated_through}T00:00:00Z`)}, when these splits were only kept for each month.</p>` : nothing}
    <div class="split-columns">
      ${part('By team', 'perf-team', null, turnTable('Response time by team', d.by_label, r => r.key || 'None'), true)}
      ${part('By entry path', 'perf-source', null, turnTable('Response time by entry path', d.by_source, r => sourceName(r.key)), true)}
    </div>
    <div class="split-columns">
      ${part('Deferred work', 'perf-queue', 'what waits right now', queueView(d.queue))}
      ${part('Optional services', 'perf-services', 'right now', servicesView(d.deps))}
    </div>
    ${part('Model backends', 'perf-models', 'each retry counts as a call of its own', callTable(calls.filter(r => !r.outcomes)))}
    ${part('Inference model', 'perf-planner', 'how its calls ended, and the tokens a call read, took from its cache and wrote on average', plannerTable(calls.filter(r => r.outcomes)))}
    ${part('Tool calls', 'perf-tools', d.by_tool && d.by_tool.length ? plural(d.by_tool.length, 'tool') : null, toolTable(d.by_tool, view))}
    ${part('Slowest turns', 'perf-slowest', (d.slowest || []).length ? 'times in UTC' : null, slowestTable(d.slowest))}
    <p class="small dim usage-foot">Added up from the recorded turns. The medians and the p95 figures are worked out from counts by time range, so they are close and not exact.</p>`;
}
