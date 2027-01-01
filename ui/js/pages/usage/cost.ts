import type { BillingSummary, BillingRow, BillingEvent, BillingPriceSource } from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { fmtInt, money, money4, moneyTick, tok, pct, fmtDay, fmtDateTime, safeExternalUrl } from '../../format.js';
import { windowLabel } from '../../state.js';
import { sourceName, userNames, eventSubject, periodOf, trendSpec } from '../../lib/usage.js';
import { sectionHead, facts, outLink, tag } from '../../parts/layout.js';
import { none } from '../../parts/states.js';
import { table } from '../../parts/table.js';
import { person, ago } from '../../parts/people.js';
import { status } from '../../parts/marks.js';
import { plot } from '../../parts/figures.js';

const ROWS = 12;
const RECENT = 30;

function priceSource(p: BillingPriceSource) {
  if (!p || (!p.url && !p.last_sync && !p.error)) return html`Prices come from the configured overrides only; no price list is read.`;
  let host = p.url || '';
  try { host = new URL(host).host } catch { /* shown as given */ }
  if (p.error) return html`${status('failed', 'The price list could not be read')}<br>${p.error}. ${fmtInt(p.models)} prices are loaded, and configured overrides come first.`;
  return html`Prices from ${outLink(safeExternalUrl(p.url), host)} for ${fmtInt(p.models)} models${p.last_sync ? html`, read ${ago(p.last_sync)}` : nothing}. Configured overrides come first.`;
}

function countsTable(label: string, rows: BillingRow[] | null, nameOf: (row: BillingRow) => unknown) {
  const all = (rows || []).filter(r => r.counts);
  if (!all.length) return none('Nothing was used in this window.');
  return html`<div class="table-scroll">${table({
    label, rows: all.slice(0, ROWS), key: r => r.key,
    columns: [
      { name: 'Name', head: true, cell: nameOf },
      { name: 'Requests', width: '92px', num: true, cell: r => fmtInt(r.counts.requests) },
      { name: 'Tokens', width: '88px', num: true, cell: r => tok(r.counts.total_tokens) },
      { name: 'Cost', width: '96px', num: true, cell: r => money4(r.counts.cost_usd) },
    ],
  })}</div>${all.length > ROWS ? html`<p class="small dim table-note">The ${ROWS} that cost most, of ${fmtInt(all.length)}.</p>` : nothing}`;
}

const part = (title: unknown, id: string, note: unknown, body: unknown) => html`<section aria-labelledby=${id}>${sectionHead(title, note, { id })}${body}</section>`;

function recentView(d: BillingSummary) {
  const names = userNames(d);
  const all = d.recent || [];
  const rows = all.slice(0, RECENT);
  const whoOf = (e: BillingEvent) => {
    const subject = eventSubject(e);
    if (subject) return html`${subject.name}<div class="small dim">${subject.kind}</div>`;
    return e.user_id ? person(e.user_id, names.get(e.user_id)) : html`<span class="dim">Not recorded</span>`;
  };
  return part('Recent activity', 'cost-recent', rows.length ? `${rows.length < all.length ? `the newest ${rows.length} of ${all.length}` : `${rows.length} turns`}, times in UTC` : null,
    rows.length ? html`<div class="table-scroll">${table({
      label: 'Recent activity', rows, key: (e, i) => `${e.at}:${i}`,
      columns: [
        { name: 'When', width: '128px', cell: e => fmtDateTime(e.at, true) },
        { name: 'Who', head: true, cell: whoOf },
        { name: 'Team', width: '15%', cell: e => (e.label ? tag(e.label) : html`<span class="dim">None</span>`) },
        { name: 'From', width: '17%', cell: e => sourceName(e.source) },
        { name: 'Model', width: '13%', cell: e => e.model },
        { name: 'Tokens', width: '88px', num: true, cell: e => tok(e.total_tokens) },
        { name: 'Cost', width: '96px', num: true, cell: e => money4(e.cost_usd) },
      ],
    })}</div>` : none('No turn has been recorded yet.'));
}

/** The Cost view of the Usage page, from the answer of /api/billing/summary. */
export function costView(d: BillingSummary) {
  const t = d.totals || {};
  const points = d.daily || [];
  const read = (t.prompt_tokens || 0) + (t.cache_write_tokens || 0) + (t.cached_prompt_tokens || 0);
  return html`<div class="split-columns usage-top">
      <div>
        <p class="figure">${money(t.cost_usd)}</p>
        <p class="dim small">${t.requests ? `Estimated cost, ${windowLabel()}` : `Nothing was used in the ${windowLabel()}.`}</p>
        ${facts([
          ['Requests', fmtInt(t.requests)],
          ['Tokens', tok(t.total_tokens)],
          ['Average for a request', money4(t.requests ? t.cost_usd / t.requests : 0)],
          ['Prompt tokens read from the cache', pct(read ? ((t.cached_prompt_tokens || 0) / read) * 100 : 0)],
        ])}
        <p class="small dim usage-source">${priceSource(d.pricing)}</p>
      </div>
      <div class="wide">${points.length ? plot(trendSpec({ label: `${periodOf(points)} cost`, name: 'Cost', points, value: p => p.counts.cost_usd, format: money4, tick: moneyTick, height: 260 })) : nothing}</div>
    </div>
    ${d.estimated_through ? html`<p class="small dim usage-estimated">The tables below are estimated for the days up to ${fmtDay(`${d.estimated_through}T00:00:00Z`)}, when these splits were only kept for each month.</p>` : nothing}
    <div class="split-columns">
      ${part('By team', 'cost-team', 'the label of a workflow or a dashboard, or the kind of session', countsTable('Cost by team', d.by_label, r => r.key || 'None'))}
      ${part('By entry path', 'cost-source', null, countsTable('Cost by entry path', d.by_source, r => sourceName(r.key)))}
    </div>
    <div class="split-columns">
      ${part('By person', 'cost-person', 'Slack and this console', countsTable('Cost by person', d.by_user, r => person(r.key, r.name)))}
      ${part('By workflow, dashboard or project', 'cost-automation', null, countsTable('Cost by workflow, dashboard or project', d.by_workflow,
        r => html`${r.name || r.key}${r.label ? html`<div class="small dim">${r.label}</div>` : nothing}`))}
    </div>
    ${part('By model', 'cost-model', null, countsTable('Cost by model', d.by_model, r => r.key))}
    ${recentView(d)}
    <p class="small dim usage-foot">Added up from the recorded turns. Prices are estimates.</p>`;
}
