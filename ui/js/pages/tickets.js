import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, timeCellHtml, plural, safeExternalUrl, pillsHtml } from '../dom.js';

const view = { list: null, query: '', project: '', role: 'all' };

function statusClass(status) {
  const s = (status || '').toLowerCase();
  if (/progress|review|doing|active/.test(s)) return 'running';
  if (/block|wait|hold/.test(s)) return 'auto';
  return 'paused';
}

function paint() {
  const el = byId('ticket-list');
  if (!el || !view.list) return;
  const list = view.list;
  const mixed = list.some(t => t.assigned) && list.some(t => t.reported);
  if (!mixed) view.role = 'all';
  byId('ticket-role').innerHTML = mixed ? pillsHtml([['all', 'All tickets'], ['assigned', 'Assigned'], ['reported', 'Reported']], view.role, 'ticket-role') : '';
  const projects = [...new Set(list.map(t => t.project).filter(Boolean))].sort((a, b) => a.localeCompare(b));
  if (view.project && !projects.includes(view.project)) view.project = '';
  byId('ticket-filter').innerHTML = projects.length > 1 ? pillsHtml([['', 'All projects'], ...projects.map(p => [p, p])], view.project, 'ticket-project') : '';
  const words = view.query.split(/\s+/).filter(Boolean);
  const rows = list.filter(t => (view.role === 'all' || t[view.role]) && (!view.project || t.project === view.project)).filter(t => {
    if (!words.length) return true;
    const hay = [t.key, t.summary, t.status, t.priority, t.issue_type, t.assignee, t.reporter, t.project, ...(t.labels || [])].join('\n').toLowerCase();
    return words.every(w => hay.includes(w));
  });
  const note = byId('ticket-note');
  note.hidden = !words.length;
  if (words.length) note.textContent = `${plural(rows.length, 'match', 'matches')} for “${view.query}”`;
  if (!rows.length) {
    el.innerHTML = emptyHtml(words.length ? 'No ticket matches this filter.' : list.length ? 'No open tickets match this selection.' : 'No open tickets are assigned to or reported by arbetern\'s Jira account right now.', true);
    return;
  }
  el.innerHTML = `<table class="data-table"><thead><tr>
      <th>Ticket</th><th>Type</th><th>Status</th><th>Priority</th><th>Assignee</th><th>Reporter</th><th>Updated</th><th>Created</th><th></th>
    </tr></thead><tbody>${rows.map(t => {
      const url = escapeHtml(safeExternalUrl(t.browse) || '#');
      const labels = (t.labels || []).length ? ' · ' + t.labels.map(escapeHtml).join(', ') : '';
      return `<tr>
        <td><a href="${url}" target="_blank" rel="noopener">${escapeHtml(t.summary)}</a>
          <span class="sub">${escapeHtml(t.key)}${t.team ? ' · ' + escapeHtml(t.team) : ''}${t.sprint ? ' · ' + escapeHtml(t.sprint) : ''}${labels}</span></td>
        <td>${escapeHtml(t.issue_type || '—')}</td>
        <td><span class="status-pill ${statusClass(t.status)}">${escapeHtml(t.status || 'unknown')}</span></td>
        <td>${t.priority ? escapeHtml(t.priority) : '<span class="muted">—</span>'}</td>
        <td>${t.assignee ? escapeHtml(t.assignee) : '<span class="muted">—</span>'}</td>
        <td>${t.reporter ? escapeHtml(t.reporter) : '<span class="muted">—</span>'}</td>
        ${timeCellHtml(t.updated)}
        ${timeCellHtml(t.created)}
        <td><div class="actions"><a class="btn-mini" href="${url}" target="_blank" rel="noopener">Open</a></div></td>
      </tr>`;
    }).join('')}</tbody></table>`;
}

async function load(ctx) {
  const r = await api.settle(api.cached('/api/tickets', 10000));
  if (!ctx.alive()) return;
  if (r.error) {
    byId('ticket-list').innerHTML = errorHtml(r.error, r.error.status === 503 ? 'Jira is not configured, so tickets are unavailable.' : 'Tickets are unavailable right now.');
    return;
  }
  view.list = r.data || [];
  paint();
}

export default {
  render(ctx) {
    Object.assign(view, { list: null, query: '', project: '', role: 'all' });
    ctx.root.innerHTML = `<div class="page-head">
        <div>
          <h1 class="page-title">Tickets</h1>
          <p class="page-desc">Unresolved Jira issues assigned to or reported by arbetern's own account, most recently updated first.</p>
        </div>
        <div class="page-actions">
          <div class="pills" id="ticket-role"></div>
          <div class="pills" id="ticket-filter"></div>
          <input class="search-input" type="search" placeholder="Filter tickets…" autocomplete="off" aria-label="Filter tickets" data-input="ticket-search">
        </div>
      </div>
      <p class="search-note" id="ticket-note" hidden></p>
      <div class="list-panel list-scroll" id="ticket-list"><div class="empty tall">Loading tickets…</div></div>`;
    ctx.every(30000, () => load(ctx));
    return load(ctx);
  },

  actions: {
    'ticket-search': el => { view.query = el.value.trim().toLowerCase(); paint(); },
    'ticket-role': el => { view.role = el.dataset.value; paint(); },
    'ticket-project': el => { view.project = el.dataset.value; paint(); },
  },
};
