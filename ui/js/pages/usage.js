import * as api from '../api.js';
import { byId, escapeHtml, errorHtml, fmtInt, money, money4, tok, plural, pct, timeAgo, safeExternalUrl, pillsHtml } from '../dom.js';
import { state, WINDOWS, windowLabel } from '../state.js';
import {
  sourceTagHtml, labelChip, userNamesFrom, eventSubject, fillDaily, fillDailyLatency, renderBars, statTable, num, ms,
  renderHistogram, perfTurnTable, perfCallTable, perfPlannerTable, perfToolTable, perfOutcomes, perfQueue, perfDeps, perfSlowest,
} from '../lib/usage.js';
import { personHtml } from '../lib/people.js';

const COST_HTML = `<section class="ledger">
    <div class="meter">
      <div class="eyebrow">Estimated spend</div>
      <div class="total" id="total-cost">$0.00</div>
      <div class="sub" id="total-sub">Loading…</div>
      <div class="est" id="price-src"></div>
    </div>
    <div class="spark">
      <div class="lbl">Daily spend</div>
      <div class="bars" id="bars"></div>
      <div class="axis"><span id="axis-from">—</span><span id="axis-to">—</span></div>
    </div>
  </section>
  <section class="stats">
    <div class="stat"><div class="k">Requests</div><div class="v" id="s-req">0</div></div>
    <div class="stat"><div class="k">Tokens</div><div class="v" id="s-tok">0</div></div>
    <div class="stat"><div class="k">Avg / request</div><div class="v" id="s-avg">$0.00</div></div>
    <div class="stat"><div class="k">Cache hit</div><div class="v" id="s-cache">0%</div></div>
  </section>
  <div class="grid2">
    <div class="panel"><h2>By label <small>workflow and dashboard labels, or the kind of session</small></h2><div id="t-label"></div></div>
    <div class="panel"><h2>By source</h2><div id="t-source"></div></div>
  </div>
  <div class="grid2">
    <div class="panel"><h2>By user <small>Slack and console</small></h2><div id="t-user"></div></div>
    <div class="panel"><h2>By workflow, dashboard or project</h2><div id="t-wf"></div></div>
  </div>
  <div class="panel"><h2>By model</h2><div id="t-model"></div></div>
  <div class="panel"><h2>Recent activity <small id="recent-meta"></small></h2><div class="list-scroll" id="t-recent"></div></div>
  <div class="footer">Aggregated from recorded turns · refreshes every 30s · prices are estimates</div>`;

const PERF_HTML = `<section class="ledger">
    <div class="meter">
      <div class="eyebrow">Median response</div>
      <div class="total" id="perf-p50">—</div>
      <div class="sub" id="perf-sub">Loading…</div>
      <div class="est" id="perf-runtime"></div>
    </div>
    <div class="spark">
      <div class="lbl">Daily p95 response time</div>
      <div class="bars" id="perf-bars"></div>
      <div class="axis"><span id="perf-axis-from">—</span><span id="perf-axis-to">—</span></div>
    </div>
  </section>
  <section class="stats">
    <div class="stat"><div class="k">Turns</div><div class="v" id="p-turns">0</div></div>
    <div class="stat"><div class="k">p95 response</div><div class="v" id="p-p95">—</div></div>
    <div class="stat"><div class="k">First round</div><div class="v" id="p-first">—</div></div>
    <div class="stat"><div class="k">Answered</div><div class="v" id="p-ok">—</div></div>
    <div class="stat"><div class="k">Time in tools</div><div class="v" id="p-tools">—</div></div>
    <div class="stat"><div class="k">Output speed</div><div class="v" id="p-tps">—</div></div>
  </section>
  <div class="panel"><h2>Response time distribution <small id="p-hist-meta"></small></h2><div id="p-hist"></div></div>
  <div class="grid2">
    <div class="panel"><h2>By label</h2><div id="p-label"></div></div>
    <div class="panel"><h2>By entry path</h2><div id="p-source"></div></div>
  </div>
  <div class="grid2">
    <div class="panel"><h2>How turns end</h2><div id="p-outcome"></div></div>
    <div class="panel"><h2>Deferred work <small>queue backlog</small></h2><div id="p-queue"></div></div>
  </div>
  <div class="panel"><h2>Optional services <small>skipped while unhealthy</small></h2><div id="p-deps"></div></div>
  <div class="panel"><h2>Model backends <small>provider round-trips, each retry a call of its own</small></h2><div id="p-model"></div></div>
  <div class="panel"><h2>Inference model <small>how its calls ended, and the tokens each read, took from its cache and wrote on average</small></h2><div class="scroll-x" id="p-planner"></div></div>
  <div class="panel"><h2>Tool calls <small id="p-tool-meta"></small></h2><div class="list-scroll" id="p-tool"></div></div>
  <div class="panel"><h2>Slowest recent turns <small id="p-slow-meta"></small></h2><div class="list-scroll" id="p-slow"></div></div>
  <div class="footer">Aggregated from recorded turns · refreshes every 30s · percentiles are interpolated from a latency histogram</div>`;

function billingRows(el, data, nameOf) {
  statTable(el, 'No usage in this window',
    [{ label: 'Name' }, { label: 'Req', n: true }, { label: 'Tokens', n: true }, { label: 'Cost', n: true }],
    (data || []).slice(0, 12),
    r => [nameOf(r), num(fmtInt(r.counts.requests)), num(tok(r.counts.total_tokens)), num(money4(r.counts.cost_usd), 'cost')]);
}

function priceSrc(p) {
  if (!p || (!p.url && !p.last_sync && !p.error)) return 'Pricing: configured overrides only, no live price feed';
  let host = p.url;
  try { host = new URL(p.url).host; } catch (e) { /* shown as given */ }
  if (p.error) return `⚠ Pricing source unavailable (${escapeHtml(p.error)}) · ${fmtInt(p.models)} rates loaded · overrides take precedence`;
  const sourceUrl = safeExternalUrl(p.url);
  const src = sourceUrl ? `<a href="${escapeHtml(sourceUrl)}" target="_blank" rel="noopener noreferrer">${escapeHtml(host)}</a>` : escapeHtml(host);
  return `Prices: ${src} · ${fmtInt(p.models)} models${p.last_sync ? ' · synced ' + escapeHtml(timeAgo(p.last_sync)) : ''} · overrides take precedence`;
}

function paintCost(d) {
  const t = d.totals || {};
  const names = userNamesFrom(d);
  byId('total-cost').textContent = money(t.cost_usd);
  byId('total-sub').textContent = t.requests ? `${fmtInt(t.requests)} requests · ${tok(t.total_tokens)} tokens · ${windowLabel()}` : `No usage recorded · ${windowLabel()}`;
  byId('s-req').textContent = fmtInt(t.requests);
  byId('s-tok').textContent = tok(t.total_tokens);
  byId('s-avg').textContent = money4(t.requests ? t.cost_usd / t.requests : 0);
  const cin = t.cached_prompt_tokens || 0, pin = (t.prompt_tokens || 0) + cin;
  byId('s-cache').textContent = (pin ? Math.round(cin / pin * 100) : 0) + '%';
  renderBars(byId('bars'), fillDaily(d.daily), r => r.counts.cost_usd || 0, v => money4(v), byId('axis-from'), byId('axis-to'));
  billingRows(byId('t-label'), d.by_label, r => labelChip(r.key));
  billingRows(byId('t-source'), d.by_source, r => sourceTagHtml(r.key));
  billingRows(byId('t-user'), d.by_user, r => personHtml(r.key, r.name));
  billingRows(byId('t-model'), d.by_model, r => escapeHtml(r.key));
  billingRows(byId('t-wf'), d.by_workflow, r => escapeHtml(r.name || r.key) + (r.label ? ` <small class="muted">${escapeHtml(r.label)}</small>` : ''));
  statTable(byId('t-recent'), 'No turns recorded yet',
    [{ label: 'Time' }, { label: 'Label' }, { label: 'Source' }, { label: 'Model' }, { label: 'Tokens', n: true }, { label: 'Cost', n: true }],
    (d.recent || []).slice(0, 30),
    e => {
      const subject = eventSubject(e);
      const who = subject && subject.name ? ` · ${escapeHtml(subject.name)}` : (e.user_id ? ` · ${personHtml(e.user_id, names.get(e.user_id))}` : '');
      return [escapeHtml(new Date(e.at).toLocaleString()), labelChip(e.label), `${sourceTagHtml(e.source)}${who}`, escapeHtml(e.model),
        num(tok(e.total_tokens)), num(money4(e.cost_usd), 'cost')];
    });
  byId('recent-meta').textContent = d.recent && d.recent.length ? `${Math.min(30, d.recent.length)} shown` : '';
  byId('price-src').innerHTML = priceSrc(d.pricing);
}

function paintPerf(sum) {
  const t = sum.turns || {};
  const l = t.latency || {};
  byId('perf-p50').textContent = l.count ? ms(l.p50_ms) : '—';
  byId('perf-sub').textContent = l.count
    ? `${plural(l.count, 'turn')} · p95 ${ms(l.p95_ms)} · slowest ${ms(l.max_ms)} · ${windowLabel()}`
    : `No turns recorded · ${windowLabel()}`;
  const rt = sum.runtime || {};
  byId('perf-runtime').textContent = `this replica up ${rt.uptime || '—'} · ${fmtInt(rt.goroutines)} goroutines · ${fmtInt(rt.heap_mb)} MB heap`;
  byId('p-turns').textContent = fmtInt(l.count);
  byId('p-p95').textContent = l.count ? ms(l.p95_ms) : '—';
  byId('p-first').textContent = ms((t.first_response || {}).p50_ms);
  byId('p-ok').textContent = l.count ? pct(100 - (l.fail_pct || 0)) : '—';
  byId('p-tools').textContent = pct(t.tool_pct);
  byId('p-tps').textContent = t.tokens_per_sec ? Number(t.tokens_per_sec).toFixed(1) + ' tok/s' : '—';
  renderBars(byId('perf-bars'), fillDailyLatency(sum.daily), d => d.latency.p95_ms || 0, v => ms(v), byId('perf-axis-from'), byId('perf-axis-to'));
  renderHistogram(byId('p-hist'), l);
  byId('p-hist-meta').textContent = l.count ? `${plural(l.count, 'turn')} · ${windowLabel()}` : '';
  perfTurnTable(byId('p-label'), sum.by_label, r => labelChip(r.key));
  perfTurnTable(byId('p-source'), sum.by_source, r => sourceTagHtml(r.key));
  perfOutcomes(byId('p-outcome'), sum.by_outcome);
  perfQueue(byId('p-queue'), sum.queue);
  perfDeps(byId('p-deps'), sum.deps);
  const reported = r => !!r.outcomes;
  perfCallTable(byId('p-model'), (sum.by_call || []).filter(r => !reported(r)));
  perfPlannerTable(byId('p-planner'), (sum.by_call || []).filter(reported));
  perfToolTable(byId('p-tool'), sum.by_tool);
  byId('p-tool-meta').textContent = (sum.by_tool || []).length ? plural(sum.by_tool.length, 'tool') : '';
  perfSlowest(byId('p-slow'), sum.slowest);
  byId('p-slow-meta').textContent = (sum.slowest || []).length ? `${sum.slowest.length} shown` : '';
}

function load(ctx, tab) {
  const url = tab === 'performance' ? '/api/metrics/summary' : '/api/billing/summary';
  return api.swr(`${url}?days=${state.days}`, r => {
    if (!ctx.alive()) return;
    const body = byId('usage-body');
    if (r.error) {
      body.innerHTML = errorHtml(r.error, tab === 'performance' ? 'The performance figures could not be read.' : 'The usage figures could not be read.');
      return;
    }
    if (!byId(tab === 'performance' ? 'perf-p50' : 'total-cost')) body.innerHTML = tab === 'performance' ? PERF_HTML : COST_HTML;
    if (tab === 'performance') paintPerf(r.data); else paintCost(r.data);
  });
}

export default {
  render(ctx) {
    const tab = ctx.params.tab === 'performance' ? 'performance' : 'cost';
    ctx.root.innerHTML = `<div class="billing${tab === 'performance' ? ' perf' : ''}">
      <div class="page-head">
        <div>
          <h1 class="page-title">Usage</h1>
          <p class="page-desc">${tab === 'performance'
            ? 'How long requests take, where that time goes, and how often a turn ends without an answer. Nothing here is tied to a person, a channel or a prompt.'
            : 'Estimated model spend by label, source, user, model and workflow.'}</p>
        </div>
        <div class="page-actions">
          <div class="pills"><a class="pill${tab === 'cost' ? ' active' : ''}" href="/ui/billing">Cost</a><a class="pill${tab === 'performance' ? ' active' : ''}" href="/ui/performance">Performance</a></div>
          <div class="pills">${pillsHtml(WINDOWS, state.days, 'set-days')}</div>
        </div>
      </div>
      <div id="usage-body">${tab === 'performance' ? PERF_HTML : COST_HTML}</div>
    </div>`;
    ctx.every(30000, () => load(ctx, tab));
    return load(ctx, tab);
  },
};
