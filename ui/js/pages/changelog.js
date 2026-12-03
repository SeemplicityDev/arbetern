import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, timeAgo, safeExternalUrl } from '../dom.js';

export default {
  async render(ctx) {
    ctx.root.innerHTML = `<div class="page-head"><div>
        <h1 class="page-title">Changelog</h1>
        <p class="page-desc">The latest commits to the arbetern repository.</p>
      </div></div>
      <div class="changes-list" id="changes-list">${emptyHtml('Loading changes…', true)}</div>`;
    await api.swr('/api/changes', r => {
      if (!ctx.alive()) return;
      const list = byId('changes-list');
      if (r.error) {
        list.innerHTML = errorHtml(r.error, r.error.status === 503 ? 'GitHub is not configured, so the changelog is unavailable.' : 'The changes could not be loaded.');
        return;
      }
      const commits = r.data || [];
      if (!commits.length) { list.innerHTML = emptyHtml('No changes found.', true); return; }
      list.innerHTML = commits.map(c => {
        const url = safeExternalUrl(c.url);
        return `<div class="change-item">
          ${url ? `<a class="change-sha" href="${escapeHtml(url)}" target="_blank" rel="noopener">${escapeHtml(c.sha)}</a>` : `<span class="change-sha">${escapeHtml(c.sha)}</span>`}
          <div class="change-body">
            <div class="change-message" title="${escapeHtml(c.message)}">${escapeHtml(c.message)}</div>
            <div class="change-meta">${escapeHtml(c.author)}${c.date ? ' · ' + escapeHtml(timeAgo(c.date)) : ''}</div>
          </div>
        </div>`;
      }).join('');
    });
  },
};
