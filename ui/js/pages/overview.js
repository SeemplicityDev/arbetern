import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, fmtInt, money, money4, tok, plural, timeAgo, timeCellHtml, safeExternalUrl, sessionPath, pillsHtml } from '../dom.js';
import { state, WINDOWS, windowLabel, hasRole } from '../state.js';
import {
  SOURCE_LABELS, sourceClass, sourceTagHtml, labelChip, userLabel, userNamesFrom, eventSubject, fillDaily, renderBars, perfGlanceHtml,
} from '../lib/usage.js';

const KIND_LABELS = { thread: 'Slack threads', console: 'Console', workflow: 'Workflow runs', dashboard: 'Dashboard renders', project: 'Project tasks' };

function paintRequests(sum) {
  const t = sum.totals || {};
  byId('ov-req').textContent = fmtInt(t.requests);
  byId('ov-req-sub').textContent = t.requests ? `${tok(t.total_tokens)} tokens · ${money(t.cost_usd)} estimated` : 'No turns recorded in this window';
  byId('req-meta').textContent = windowLabel();
  renderBars(byId('ov-bars'), fillDaily(sum.daily), d => d.counts.requests || 0, v => plural(v, 'request'), byId('ov-axis-from'), byId('ov-axis-to'));
}

function paintTopUsers(sum) {
  const el = byId('ov-users');
  const rows = (sum.by_user || []).filter(r => r.counts.requests > 0).sort((a, b) => b.counts.requests - a.counts.requests);
  byId('ov-users-meta').textContent = rows.length ? plural(rows.length, 'user') : '';
  if (!rows.length) { el.innerHTML = emptyHtml('No user-attributed turns yet.'); return; }
  el.innerHTML = rows.slice(0, 8).map((r, i) => `<div class="ur-row">
      <span class="ur-rank">${i + 1}</span>
      <div><div class="lb-name" title="${escapeHtml(r.key)}">${escapeHtml(userLabel(r))}</div>
        <div class="lb-sub">${tok(r.counts.total_tokens)} tokens · ${money4(r.counts.cost_usd)}</div></div>
      <span class="lb-num">${fmtInt(r.counts.requests)}</span>
    </div>`).join('');
}

function paintSources(sum) {
  const el = byId('ov-sources');
  const rows = (sum.by_source || []).filter(r => r.counts.requests > 0).sort((a, b) => b.counts.requests - a.counts.requests);
  const total = rows.reduce((s, r) => s + r.counts.requests, 0);
  if (!total) { el.innerHTML = emptyHtml('No requests in this window.'); return; }
  const seg = rows.map(r => `<i class="src-${sourceClass(r.key)}" data-css="width:${(r.counts.requests / total * 100).toFixed(2)}%" title="${escapeHtml(r.key)}: ${fmtInt(r.counts.requests)}"></i>`).join('');
  const legend = rows.map(r => `<span><span class="dot src-${sourceClass(r.key)}"></span>${escapeHtml(SOURCE_LABELS[sourceClass(r.key)] || r.key)}</span>
      <span class="n">${fmtInt(r.counts.requests)}</span><span class="pct">${Math.round(r.counts.requests / total * 100)}%</span>`).join('');
  el.innerHTML = `<div class="seg">${seg}</div><div class="seg-legend">${legend}</div>`;
}

function paintRecent(sum) {
  const el = byId('ov-recent');
  const names = userNamesFrom(sum);
  const all = sum.recent || [];
  const evs = all.slice(0, 10);
  byId('ov-recent-meta').textContent = all.length ? `${evs.length} of ${all.length}` : '';
  if (!evs.length) { el.innerHTML = emptyHtml('No turns recorded yet.'); return; }
  const who = e => {
    const subject = eventSubject(e);
    if (subject) return `${escapeHtml(subject.name || subject.id)}<span class="sub">${subject.label}</span>`;
    if (e.user_id) return `<span title="${escapeHtml(e.user_id)}">${escapeHtml(names.get(e.user_id) || e.user_id)}</span>`;
    return '<span class="muted">—</span>';
  };
  el.innerHTML = `<table class="data-table"><thead><tr><th>When</th><th>Who</th><th>Label</th><th>Source</th><th class="n">Tokens</th><th class="n">Cost</th></tr></thead><tbody>${
    evs.map(e => `<tr>
      ${timeCellHtml(e.at)}
      <td>${who(e)}</td>
      <td>${labelChip(e.agent)}</td>
      <td>${sourceTagHtml(e.source)}</td>
      <td class="n">${tok(e.total_tokens)}</td>
      <td class="n cost">${money4(e.cost_usd)}</td>
    </tr>`).join('')}</tbody></table>`;
}

function paintSessions(r) {
  const el = byId('ov-sessions');
  if (r.error) { el.innerHTML = emptyHtml('The open sessions could not be listed.'); return; }
  const list = r.data.sessions || [];
  const everyone = hasRole('state_viewer');
  byId('ov-sessions-meta').textContent = everyone ? 'everyone' : 'yours';
  if (!list.length) { el.innerHTML = emptyHtml(everyone ? 'No session is open right now.' : 'You have no open session.'); return; }
  const byKind = new Map();
  list.forEach(s => byKind.set(s.kind, (byKind.get(s.kind) || 0) + 1));
  const starting = list.filter(s => s.state === 'starting').length;
  const newest = list.slice().sort((a, b) => String(b.created_at).localeCompare(String(a.created_at))).slice(0, 3);
  el.innerHTML = `<div class="kpis">
      <div class="kpi-big">${fmtInt(list.length)}<small>open now</small></div>
      ${[...byKind.entries()].map(([k, n]) => `<div class="kpi">${fmtInt(n)}<small>${escapeHtml(KIND_LABELS[k] || k)}</small></div>`).join('')}
    </div>
    <div class="ov-session-list">${newest.map(s => {
      const href = sessionPath(s.id);
      return `<a class="inst-row" ${href ? `href="${href}"` : ''}><span class="inst-label">${escapeHtml(s.title || '(untitled)')}</span><span class="inst-when">${escapeHtml(timeAgo(s.created_at))}</span></a>`;
    }).join('')}</div>
    ${starting ? `<div class="kpi-note">${plural(starting, 'session')} waiting for a pod.</div>` : ''}`;
}

function fleetRow(href, label, sub, value, dot) {
  return `<div class="fleet-row">
      <div><a href="${href}">${escapeHtml(label)}</a><div class="fleet-sub">${escapeHtml(sub)}</div></div>
      <span class="fleet-val"><span class="dot ${dot}"></span>${escapeHtml(value)}</span>
    </div>`;
}

function fleetRows(d) {
  const rows = [];
  if (d.integrations) {
    const total = d.integrations.length;
    const ok = d.integrations.filter(i => i.configured).length;
    rows.push(fleetRow('/ui/integrations', 'Integrations', ok === total ? 'all connected' : `${total - ok} not configured`, `${ok} / ${total}`, ok === total ? '' : ok ? 'warn' : 'bad'));
  }
  if (d.connectors) {
    const list = d.connectors;
    const enabled = list.filter(c => c.enabled).length;
    const failing = list.filter(c => c.enabled && c.last_error).length;
    const tools = list.filter(c => c.enabled && !c.last_error).reduce((n, c) => n + (c.tools || []).length, 0);
    const sub = list.length ? ([tools ? plural(tools, 'tool') : '', failing ? `${failing} failing` : ''].filter(Boolean).join(' · ') || 'no tools discovered') : 'none yet';
    rows.push(fleetRow('/ui/mcp', 'Connectors', sub, `${enabled} / ${list.length}`, failing ? 'bad' : !list.length ? 'off' : tools ? '' : 'warn'));
  }
  if (d.skills) {
    const stored = d.skills.filter(s => s.kind !== 'builtin');
    const waiting = stored.filter(s => (s.legacy_agents || []).length && !(s.audience || []).length).length;
    const sub = [plural(d.skills.length - stored.length, 'built-in', 'built-in'), plural(stored.length, 'stored', 'stored'), waiting ? `${waiting} without an audience` : ''].filter(Boolean).join(' · ');
    rows.push(fleetRow('/ui/skills', 'Skills', sub, fmtInt(d.skills.length), waiting ? 'warn' : d.skills.length ? '' : 'off'));
  }
  if (d.workflows) {
    const total = d.workflows.length;
    const enabled = d.workflows.filter(w => w.enabled).length;
    const failing = d.workflows.filter(w => w.last_error).length;
    const running = d.workflows.filter(w => w.running).length;
    const sub = [running ? `${running} running` : '', failing ? `${failing} failing` : '', total - enabled ? `${total - enabled} paused` : ''].filter(Boolean).join(' · ') || 'all healthy';
    rows.push(fleetRow('/ui/workflows', 'Workflows', total ? sub : 'none yet', `${enabled} / ${total}`, failing ? 'bad' : total - enabled ? 'warn' : total ? '' : 'off'));
  }
  if (d.dashboards) {
    const templates = d.dashboards.filter(x => x.kind === 'prompt' && !x.template_id).length;
    const instances = d.dashboards.filter(x => x.template_id).length;
    const failing = d.dashboards.filter(x => x.last_error).length;
    const parts = [templates ? plural(templates, 'template') : '', instances ? plural(instances, 'rendered report') : '', failing ? `${failing} failing` : ''].filter(Boolean).join(' · ');
    rows.push(fleetRow('/ui/dashboards', 'Dashboards', d.dashboards.length ? (parts || 'source dashboards') : 'none yet', fmtInt(d.dashboards.length), failing ? 'bad' : d.dashboards.length ? '' : 'off'));
  }
  if (d.projects) {
    const list = d.projects;
    const enabled = list.filter(p => p.enabled).length;
    const failing = list.filter(p => p.last_error || (!p.enabled && p.disabled_reason)).length;
    const working = list.filter(p => p.stats && p.stats.active_sessions > 0).length;
    const open = list.reduce((n, p) => n + ((p.stats && p.stats.prs_open) || 0), 0);
    const sub = [working ? `${working} working` : '', open ? plural(open, 'open PR') : '', failing ? `${failing} failing` : ''].filter(Boolean).join(' · ') || 'all quiet';
    rows.push(fleetRow('/ui/projects', 'Projects', list.length ? sub : 'none yet', `${enabled} / ${list.length}`, failing ? 'bad' : list.length - enabled ? 'warn' : list.length ? '' : 'off'));
  }
  if (d.pulls) {
    const prs = d.pulls;
    const drafts = prs.filter(p => p.draft).length;
    const stale = prs.filter(p => Date.now() - new Date(p.updated_at).getTime() > 7 * 86400000).length;
    const sub = prs.length ? ([drafts ? plural(drafts, 'draft') : '', stale ? `${stale} idle over a week` : ''].filter(Boolean).join(' · ') || 'awaiting review') : 'none open';
    rows.push(fleetRow('/ui/pulls', 'Pull requests', sub, fmtInt(prs.length), stale ? 'warn' : prs.length ? '' : 'off'));
  }
  if (d.tickets) {
    const issues = d.tickets;
    const urgent = issues.filter(i => /^(highest|high|critical|blocker)$/i.test(i.priority || '')).length;
    const assigned = issues.filter(i => i.assigned).length;
    const reported = issues.filter(i => i.reported).length;
    const sub = issues.length ? (urgent ? `${urgent} high priority` : `${assigned} assigned · ${reported} reported`) : 'none open';
    rows.push(fleetRow('/ui/tickets', 'Tickets', sub, fmtInt(issues.length), urgent ? 'warn' : issues.length ? '' : 'off'));
  }
  return rows.join('') || emptyHtml('Nothing could be read.');
}

function paintChange(r) {
  const el = byId('ov-change');
  if (r.error) { el.innerHTML = emptyHtml(r.error.status === 503 ? 'GitHub is not configured, so the changelog is unavailable.' : 'Changelog unavailable right now.'); return; }
  const c = (r.data || [])[0];
  if (!c) { el.innerHTML = emptyHtml('No commits found.'); return; }
  const url = safeExternalUrl(c.url);
  el.innerHTML = `${url ? `<a class="change-sha" href="${escapeHtml(url)}" target="_blank" rel="noopener">${escapeHtml(c.sha)}</a>` : `<span class="change-sha">${escapeHtml(c.sha)}</span>`}
    <div class="change-msg">${escapeHtml(c.message)}</div>
    <div class="change-meta">${escapeHtml(c.author)}${c.date ? ' · ' + escapeHtml(timeAgo(c.date)) : ''}</div>`;
}

async function load(ctx) {
  const days = state.days;
  const one = (url, age = 10000) => api.settle(api.cached(url, age));
  const alive = () => ctx.alive() && byId('ov-req');

  one(`/api/billing/summary?days=${days}`, 4000).then(r => {
    if (!alive()) return;
    if (r.error) { byId('ov-req-sub').textContent = 'The usage figures could not be read.'; ['ov-users', 'ov-sources', 'ov-recent'].forEach(id => { byId(id).innerHTML = emptyHtml(r.error.message); }); return; }
    paintRequests(r.data); paintTopUsers(r.data); paintSources(r.data); paintRecent(r.data);
  });
  one(`/api/metrics/summary?days=${days}`, 4000).then(r => {
    if (!alive()) return;
    byId('ov-perf-meta').textContent = windowLabel();
    byId('ov-perf').innerHTML = r.error ? emptyHtml('Performance figures unavailable.') : perfGlanceHtml(r.data);
  });
  api.settle(api.get('/api/sessions')).then(r => { if (alive()) paintSessions(r); });
  one('/api/changes', 60000).then(r => { if (alive()) paintChange(r); });

  const fleet = {};
  const sources = [['integrations', '/api/integrations'], ['connectors', '/api/mcp'], ['skills', '/api/skills'], ['workflows', '/api/workflows'],
    ['dashboards', '/api/dashboards'], ['pulls', '/api/pulls'], ['tickets', '/api/tickets']];
  if (state.settings.projects) sources.push(['projects', '/api/projects']);
  await Promise.all(sources.map(([key, url]) => one(url).then(r => {
    if (!r.error && Array.isArray(r.data)) fleet[key] = r.data;
    if (alive()) byId('ov-fleet').innerHTML = fleetRows(fleet);
  })));
}

export default {
  render(ctx) {
    ctx.root.innerHTML = `<div class="page-head">
        <div>
          <h1 class="page-title">Overview</h1>
          <p class="page-desc">Who is putting the assistant to work, through which door, and how much.</p>
        </div>
        <div class="page-actions"><div class="pills">${pillsHtml(WINDOWS, state.days, 'set-days')}</div></div>
      </div>
      <div class="overview-grid">
        <section class="panel panel-requests span-4">
          <h2>Requests <small id="req-meta"></small></h2>
          <div class="hero-num" id="ov-req">0</div>
          <div class="hero-sub" id="ov-req-sub">Loading…</div>
          <div class="bars" id="ov-bars"></div>
          <div class="axis"><span id="ov-axis-from">—</span><span id="ov-axis-to">—</span></div>
        </section>
        <section class="panel span-4">
          <h2>Open sessions <small id="ov-sessions-meta"></small><a class="h2-link" href="/ui/sessions">Sessions</a></h2>
          <div id="ov-sessions">${emptyHtml('Loading…')}</div>
        </section>
        <div class="span-4 stack">
          <section class="panel">
            <h2>Where requests come from</h2>
            <div id="ov-sources">${emptyHtml('Loading…')}</div>
          </section>
          <section class="panel">
            <h2>Top users <small id="ov-users-meta"></small></h2>
            <div id="ov-users"></div>
          </section>
        </div>
        <section class="panel panel-perf span-12">
          <h2>Response time <small id="ov-perf-meta"></small><a class="h2-link" href="/ui/performance">Performance</a></h2>
          <div id="ov-perf">${emptyHtml('Loading…')}</div>
        </section>
        <section class="panel panel-recent span-7">
          <h2>Recent activity <small id="ov-recent-meta"></small></h2>
          <div class="list-scroll" id="ov-recent"></div>
        </section>
        <div class="span-5 stack loose">
          <section class="panel">
            <h2>At a glance</h2>
            <div id="ov-fleet">${emptyHtml('Loading…')}</div>
          </section>
          <section class="panel change-hero">
            <h2>Latest change <a class="h2-link" href="/ui/changelog">All changes</a></h2>
            <div id="ov-change"></div>
          </section>
        </div>
      </div>`;
    ctx.every(30000, () => load(ctx));
    return load(ctx);
  },
};
