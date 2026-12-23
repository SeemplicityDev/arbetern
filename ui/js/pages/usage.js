import * as api from '../api.js';
import { byId, $$, escapeHtml, errorHtml, fmtInt, money, money4, tok, plural, pct, timeAgo, safeExternalUrl, pillsHtml } from '../dom.js';
import { state, WINDOWS, windowLabel } from '../state.js';
import {
  sourceTagHtml, labelChip, userNamesFrom, eventSubject, statTable, num, ms, p95TrendHtml,
  renderHistogram, perfTurnTable, perfCallTable, perfPlannerTable, perfToolTable, perfOutcomes, perfQueue, perfDeps, perfSlowest,
} from '../lib/usage.js';
import { trendHtml, oneBar, periodOf } from '../lib/chart.js';
import { personHtml } from '../lib/people.js';
import { GIT_HTML, paintGit } from './usage-git.js';

const COST_HTML = `<section class="ledger">
    <div class="meter">
      <div class="eyebrow">Estimated spend</div>
      <div class="total" id="total-cost">$0.00</div>
      <div class="sub" id="total-sub">Loading…</div>
      <div class="est" id="price-src"></div>
    </div>
    <div class="spark">
      <div class="lbl" id="trend-lbl">Daily spend</div>
      <div class="trend" id="trend"></div>
    </div>
  </section>
  <section class="stats">
    <div class="stat"><div class="k">Requests</div><div class="v" id="s-req">0</div></div>
    <div class="stat"><div class="k">Tokens</div><div class="v" id="s-tok">0</div></div>
    <div class="stat"><div class="k">Avg / request</div><div class="v" id="s-avg">$0.00</div></div>
    <div class="stat"><div class="k">Cache hit</div><div class="v" id="s-cache">0%</div></div>
  </section>
  <p class="page-note" id="split-note" hidden></p>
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
      <div class="lbl" id="perf-trend-lbl">Daily p95 response time</div>
      <div class="trend" id="perf-trend"></div>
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
  <p class="page-note" id="split-note" hidden></p>
  <div class="grid2">
    <div class="panel"><h2>By label</h2><div id="p-label"></div></div>
    <div class="panel"><h2>By entry path</h2><div id="p-source"></div></div>
  </div>
  <div class="grid2">
    <div class="panel"><h2>How turns end</h2><div id="p-outcome"></div></div>
    <div class="panel"><h2>Deferred work <small>queue backlog right now</small></h2><div id="p-queue"></div></div>
  </div>
  <div class="panel"><h2>Optional services <small>right now, skipped while unhealthy</small></h2><div id="p-deps"></div></div>
  <div class="panel"><h2>Model backends <small>provider round-trips, each retry a call of its own</small></h2><div id="p-model"></div></div>
  <div class="panel"><h2>Inference model <small>how its calls ended, and the tokens each read, took from its cache and wrote on average</small></h2><div class="scroll-x" id="p-planner"></div></div>
  <div class="panel"><h2>Tool calls <small id="p-tool-meta"></small></h2><div class="list-scroll" id="p-tool"></div></div>
  <div class="panel"><h2>Slowest turns <small id="p-slow-meta"></small></h2><div class="list-scroll" id="p-slow"></div></div>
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

function paintSplitNote(through) {
  const note = byId('split-note');
  note.hidden = !through;
  note.textContent = through ? `The tables below are estimated for the days up to ${through}, when these breakdowns were only kept per month.` : '';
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
  byId('trend-lbl').textContent = `${periodOf(d.daily)} spend`;
  byId('trend').innerHTML = trendHtml(d.daily, oneBar(r => r.counts.cost_usd), r => money4(r.counts.cost_usd));
  paintSplitNote(d.estimated_through);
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
  byId('perf-trend-lbl').textContent = `${periodOf(sum.daily)} p95 response time`;
  byId('perf-trend').innerHTML = p95TrendHtml(sum.daily);
  paintSplitNote(sum.estimated_through);
  renderHistogram(byId('p-hist'), l, ms, 'turn');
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

// every is how often an open tab asks again; cache.js keeps the answer for less than that.
const TABS = {
  cost: {
    label: 'Cost', path: '/ui/billing', api: '/api/billing/summary', html: COST_HTML, paint: paintCost, every: 30000,
    about: 'Estimated model spend by label, source, user, model and workflow.',
    failed: () => 'The usage figures could not be read.',
  },
  performance: {
    label: 'Performance', path: '/ui/performance', api: '/api/metrics/summary', html: PERF_HTML, paint: paintPerf, every: 30000,
    about: 'How long requests take, where that time goes, and how often a turn ends without an answer. Nothing here is tied to a person, a channel or a prompt.',
    failed: () => 'The performance figures could not be read.',
  },
  git: {
    label: 'Git', path: '/ui/git', api: '/api/pulls/summary', html: GIT_HTML, paint: paintGit, every: 300000,
    about: 'Every pull request arbetern opened on GitHub: how many were merged or closed, for whom, in which repository and how fast.',
    failed: err => (err.status === 503 ? 'GitHub is not configured, so there are no pull requests to count.' : 'The pull request figures could not be read.'),
  },
};

const urlOf = tab => `${tab.api}?days=${state.days}`;

function load(ctx) {
  const tab = TABS[ctx.params.tab];
  const days = state.days;
  return api.swr(urlOf(tab), r => {
    if (!ctx.alive() || days !== state.days) return;
    const body = byId('usage-body');
    body.classList.remove('waiting');
    if (r.error) { body.innerHTML = errorHtml(r.error, tab.failed(r.error)); return; }
    if (!body.querySelector('.ledger')) body.innerHTML = tab.html;
    tab.paint(r.data);
  });
}

function readAhead(ctx) {
  ctx.later(400, () => Object.values(TABS).forEach(tab => { if (tab !== TABS[ctx.params.tab]) api.get(urlOf(tab)).catch(() => {}); }));
}

export default {
  render(ctx) {
    const { tab } = ctx.params;
    const pills = Object.entries(TABS).map(([key, t]) => `<a class="pill${key === tab ? ' active' : ''}" href="${t.path}">${t.label}</a>`).join('');
    ctx.root.innerHTML = `<div class="billing ${tab}">
      <div class="page-head">
        <div>
          <h1 class="page-title">Usage</h1>
          <p class="page-desc">${TABS[tab].about}</p>
        </div>
        <div class="page-actions">
          <div class="pills">${pills}</div>
          <div class="pills">${pillsHtml(WINDOWS, state.days, 'set-days')}</div>
        </div>
      </div>
      <div id="usage-body">${TABS[tab].html}</div>
    </div>`;
    ctx.every(TABS[tab].every, () => load(ctx));
    readAhead(ctx);
    return load(ctx);
  },

  actions: {
    // Keeps the figures on the page until those of the other window are there.
    'set-days': (el, e, ctx) => {
      state.days = Number(el.dataset.value) || 0;
      $$('[data-action="set-days"]').forEach(pill => pill.classList.toggle('active', pill === el));
      byId('usage-body').classList.add('waiting');
      readAhead(ctx);
      return load(ctx);
    },
  },
};
