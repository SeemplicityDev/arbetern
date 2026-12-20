import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, timeCellHtml, plural, safeExternalUrl, safeId, fmtInt } from '../dom.js';
import { sourceTagHtml } from '../lib/usage.js';
import { itemPath } from '../lib/automation.js';
import { nameOf, personHtml } from '../lib/people.js';

const view = { list: null, query: '' };

function originLink(o, title, unnamed, href) {
  if (!o.name) return `<span class="muted">${unnamed}</span>`;
  if (!href) return `<span title="${title}">${escapeHtml(o.name)}</span>`;
  return `<a href="${href}" title="${title}">${escapeHtml(o.name)}</a>`;
}

const ORIGINS = {
  user: o => (o.name || o.id ? `${personHtml(o.id, o.name)}<span class="sub">a person's session</span>` : ''),
  workflow: (o, p) => originLink(o, 'Workflow', 'a workflow', itemPath('workflow', p.label, o.id)) + '<span class="sub">workflow</span>',
  dashboard: (o, p) => originLink(o, 'Dashboard', 'a dashboard', itemPath('dashboard', p.label, o.id)) + '<span class="sub">dashboard</span>',
  project: o => originLink(o, 'Project', 'a project', safeId(o.id) ? '/ui/project/' + o.id : '') + '<span class="sub">project</span>',
};

function originHtml(p) {
  const o = p.origin;
  const html = o && Object.hasOwn(ORIGINS, o.kind) ? ORIGINS[o.kind](o, p) : '';
  return html || '<span class="muted">—</span>';
}

function paint() {
  const el = byId('pr-list');
  if (!el || !view.list) return;
  const note = byId('pr-note');
  const words = view.query.split(/\s+/).filter(Boolean);
  const rows = view.list.filter(p => {
    if (!words.length) return true;
    const o = p.origin || {};
    const hay = [p.title, p.repo, '#' + p.number, o.kind === 'user' ? nameOf(o.id, o.name) : o.name, o.id, p.label, p.source].join('\n').toLowerCase();
    return words.every(w => hay.includes(w));
  });
  note.hidden = !words.length;
  if (words.length) note.textContent = `${plural(rows.length, 'match', 'matches')} for “${view.query}”`;
  if (!rows.length) {
    el.innerHTML = emptyHtml(words.length ? 'No pull request matches this filter.' : 'No open pull requests. Every pull request arbetern opens shows up here until it is merged or closed.', true);
    return;
  }
  el.innerHTML = `<table class="data-table"><thead><tr>
      <th>Pull request</th><th>Opened for</th><th>Source</th><th>Review</th><th>Opened</th><th>Updated</th><th></th>
    </tr></thead><tbody>${rows.map(p => {
      const url = escapeHtml(safeExternalUrl(p.url) || '#');
      return `<tr>
        <td><a href="${url}" target="_blank" rel="noopener">${escapeHtml(p.title)}</a>
          <span class="sub">${escapeHtml(p.repo)} #${fmtInt(p.number).replace(/,/g, '')}${p.comments ? ' · ' + plural(p.comments, 'comment') : ''}</span></td>
        <td>${originHtml(p)}</td>
        <td>${p.source ? sourceTagHtml(p.source) : '<span class="muted">—</span>'}</td>
        <td><span class="status-pill ${p.draft ? 'paused' : 'ok'}">${p.draft ? 'draft' : 'ready for review'}</span></td>
        ${timeCellHtml(p.created_at)}
        ${timeCellHtml(p.updated_at)}
        <td><div class="actions"><a class="btn-mini" href="${url}" target="_blank" rel="noopener">Open</a></div></td>
      </tr>`;
    }).join('')}</tbody></table>`;
}

function load(ctx) {
  return api.swr('/api/pulls', r => {
    if (!ctx.alive()) return;
    if (r.error) {
      byId('pr-list').innerHTML = errorHtml(r.error, r.error.status === 503 ? 'GitHub is not configured, so pull requests are unavailable.' : 'Pull requests are unavailable right now.');
      return;
    }
    view.list = r.data || [];
    paint();
  });
}

export default {
  render(ctx) {
    view.query = '';
    view.list = null;
    ctx.root.innerHTML = `<div class="page-head">
        <div>
          <h1 class="page-title">Pull requests</h1>
          <p class="page-desc">Open pull requests arbetern authored: from people's sessions, from workflow runs and from projects. Ready-for-review ones come first, drafts last; merged or closed ones drop off.</p>
        </div>
        <div class="page-actions">
          <input class="search-input" type="search" placeholder="Filter by title, repo or requester…" autocomplete="off" aria-label="Filter pull requests" data-input="pr-search">
        </div>
      </div>
      <p class="search-note" id="pr-note" hidden></p>
      <div class="list-panel list-scroll" id="pr-list"><div class="empty tall">Loading pull requests…</div></div>`;
    ctx.every(30000, () => load(ctx));
    return load(ctx);
  },

  actions: {
    'pr-search': el => { view.query = el.value.trim().toLowerCase(); paint(); },
  },
};
