import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, fmtBytes, plural, timeCellHtml } from '../dom.js';

const FOLDER_ICON = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/></svg>';
const FILE_ICON = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M7 3h7l5 5v13a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z"/><path d="M14 3v5h5"/></svg>';

const st = { tab: 'objects', path: '', query: '', summary: null, objects: null, truncated: false, file: null, vectors: null, error: null, ctx: null };

function children(objects, path) {
  const dirs = new Map();
  const files = [];
  for (const o of objects) {
    if (!o.key.startsWith(path)) continue;
    const rest = o.key.slice(path.length);
    const i = rest.indexOf('/');
    if (i < 0) { if (rest) files.push({ ...o, name: rest }); continue; }
    const name = rest.slice(0, i);
    const d = dirs.get(name) || { name, count: 0, size: 0, modified: '' };
    d.count++;
    d.size += o.size;
    if (o.last_modified > d.modified) d.modified = o.last_modified;
    dirs.set(name, d);
  }
  const byName = (a, b) => a.name.localeCompare(b.name);
  return { dirs: [...dirs.values()].sort(byName), files: files.sort(byName) };
}

function crumbsHtml(path) {
  const parts = path.split('/').filter(Boolean);
  let acc = '';
  const items = ['<button type="button" data-action="state-dir" data-path="">root</button>'];
  parts.forEach((p, i) => {
    acc += p + '/';
    items.push('›');
    items.push(i === parts.length - 1 ? `<span class="current">${escapeHtml(p)}</span>` : `<button type="button" data-action="state-dir" data-path="${escapeHtml(acc)}">${escapeHtml(p)}</button>`);
  });
  return `<div class="crumbs">${items.join(' ')}</div>`;
}

function fileRow(o, label) {
  return `<tr>
      <td><button type="button" class="tree-name" data-action="state-file" data-key="${escapeHtml(o.key)}">${FILE_ICON}<span>${escapeHtml(label)}</span></button></td>
      <td class="muted">object</td>
      <td class="n">${fmtBytes(o.size)}</td>
      ${timeCellHtml(o.last_modified)}
    </tr>`;
}

function listPanel(strip, body) {
  return `<div class="list-panel">${strip ? `<div class="panel-strip">${strip}</div>` : ''}<div class="list-scroll">${body}</div></div>`;
}

function listingHtml() {
  const { objects, path, query } = st;
  const head = '<table class="data-table"><thead><tr><th>Name</th><th>Kind</th><th class="n">Size</th><th>Modified</th></tr></thead><tbody>';
  if (query) {
    const hits = objects.filter(o => o.key.toLowerCase().includes(query)).slice(0, 500);
    const strip = `${plural(hits.length, 'match', 'matches')}${hits.length === 500 ? ' (first 500)' : ''} for “${escapeHtml(query)}”`;
    if (!hits.length) return listPanel(strip, emptyHtml('No object key matches this filter.', true));
    return listPanel(strip, head + hits.map(o => fileRow(o, o.key)).join('') + '</tbody></table>');
  }
  const { dirs, files } = children(objects, path);
  if (!dirs.length && !files.length) return listPanel(crumbsHtml(path), emptyHtml('This folder is empty.', true));
  const dirRows = dirs.map(d => `<tr>
      <td><button type="button" class="tree-name" data-action="state-dir" data-path="${escapeHtml(path + d.name + '/')}">${FOLDER_ICON}<span>${escapeHtml(d.name)}/</span></button></td>
      <td class="muted">${plural(d.count, 'object')}</td>
      <td class="n">${fmtBytes(d.size)}</td>
      ${timeCellHtml(d.modified)}
    </tr>`).join('');
  return listPanel(crumbsHtml(path), head + dirRows + files.map(o => fileRow(o, o.name)).join('') + '</tbody></table>');
}

function fileHtml() {
  const f = st.file;
  if (!f) return '';
  let body;
  if (f.loading) body = '<div class="empty tall">Loading…</div>';
  else if (f.error) body = errorHtml(f.error, f.error.status === 404 ? 'This object no longer exists.' : 'This object could not be read.');
  else if (f.kind === 'large') body = emptyHtml(`Too large to display here (${fmtBytes(f.size)}).`, true);
  else if (f.kind === 'binary') body = emptyHtml('Binary content.', true);
  else body = `<pre class="code-view">${escapeHtml(f.content || '')}</pre>`;
  const meta = f.size != null ? `<span>${fmtBytes(f.size)}</span><span>${escapeHtml(new Date(f.last_modified).toLocaleString())}</span><span>${escapeHtml(f.kind || '')}</span>` : '';
  return `<div class="list-panel"><div class="file-head"><b>${escapeHtml(f.key)}</b>${meta}<button type="button" class="btn-mini" data-action="state-close-file">Close</button></div>${body}</div>`;
}

function vectorsHtml() {
  const v = st.vectors;
  if (!v) return listPanel('', '<div class="empty tall">Loading vectors…</div>');
  if (v.error) return listPanel('', errorHtml(v.error, v.error.status === 503 ? 'No vector index is configured.' : 'Vectors are unavailable right now.'));
  const all = v.vectors || [];
  const rows = all.filter(x => !st.query || x.key.toLowerCase().includes(st.query) || JSON.stringify(x.metadata || {}).toLowerCase().includes(st.query));
  const strip = st.query ? `${plural(rows.length, 'match', 'matches')} for “${escapeHtml(st.query)}”` : v.truncated ? `Showing the first ${all.length} vectors.` : plural(all.length, 'vector');
  if (!rows.length) return listPanel(strip, emptyHtml(st.query ? 'No vector matches this filter.' : 'The index is empty.', true));
  return listPanel(strip, '<table class="data-table"><thead><tr><th>Key</th><th>Metadata</th></tr></thead><tbody>' +
    rows.map(x => {
      const meta = JSON.stringify(x.metadata || {});
      return `<tr><td class="meta-cell" title="${escapeHtml(x.key)}">${escapeHtml(x.key)}</td><td class="meta-cell" title="${escapeHtml(meta)}">${escapeHtml(meta)}</td></tr>`;
    }).join('') + '</tbody></table>');
}

function paint() {
  const body = byId('state-body');
  if (!body) return;
  const summaryEl = byId('state-summary');
  if (st.error) {
    summaryEl.innerHTML = '';
    body.innerHTML = errorHtml(st.error, st.error.status === 403 ? 'The server refused: this view takes the state_viewer role.' : 'The state store is unavailable right now.');
    return;
  }
  const s = st.summary;
  if (!s || !st.objects) return;
  byId('state-tabs').innerHTML = [['objects', 'Objects'], ['vectors', 'Vectors']].map(([id, label]) =>
    `<button type="button" class="pill${st.tab === id ? ' active' : ''}" data-action="state-tab" data-value="${id}">${label}</button>`).join('');
  const state = s.state || {};
  summaryEl.innerHTML = [
    `<span class="chip">bucket <b class="key">${escapeHtml(state.bucket)}</b></span>`,
    state.prefix ? `<span class="chip">prefix <b class="key">${escapeHtml(state.prefix)}</b></span>` : '',
    `<span class="chip">region <b class="key">${escapeHtml(state.region)}</b></span>`,
    `<span class="chip">${plural(state.objects, 'object')}${state.truncated ? '+' : ''} · ${fmtBytes(state.bytes)}</span>`,
    s.vectors ? `<span class="chip">vectors <b class="key">${escapeHtml(s.vectors.bucket || s.vectors.arn)}</b> / <b class="key">${escapeHtml(s.vectors.name || '')}</b> · ${escapeHtml(s.vectors.metric || '')}</span>` : '<span class="chip">vectors <b>not configured</b></span>',
  ].filter(Boolean).join('');
  if (st.tab === 'vectors') { body.innerHTML = vectorsHtml(); return; }
  const file = fileHtml();
  body.innerHTML = `<div class="backend-grid${file ? ' with-file' : ''}">${listingHtml()}${file}</div>`;
}

async function loadVectors() {
  const ctx = st.ctx;
  const r = await api.settle(api.get('/api/backend/vectors'));
  if (!ctx.alive()) return;
  st.vectors = r.error ? { error: r.error } : r.data;
  paint();
}

/** The read-only browser of the state bucket and the vector index. */
export async function renderState(ctx, root) {
  Object.assign(st, { ctx, tab: 'objects', path: '', query: '', file: null, vectors: null, error: null, summary: null, objects: null });
  root.innerHTML = `<p class="page-note">Everything arbetern stores: sessions, transcripts, workflows, projects, the access policy. Read-only.</p>
    <div class="state-bar"><div class="pills" id="state-tabs"></div><input class="search-input" id="state-search" type="search" placeholder="Filter by key" data-input="state-search"></div>
    <div class="chip-row" id="state-summary"></div>
    <div id="state-body">${emptyHtml('Loading…', true)}</div>`;
  await api.swr(['/api/backend', '/api/backend/objects'], ([summary, listing]) => {
    if (!ctx.alive()) return;
    st.error = summary.error || listing.error || null;
    if (!st.error) {
      st.summary = summary.data;
      st.objects = listing.data.objects || [];
      st.truncated = !!listing.data.truncated;
    }
    paint();
  });
}

export const stateActions = {
  'state-tab': el => {
    st.tab = el.dataset.value;
    paint();
    if (st.tab === 'vectors' && !st.vectors) loadVectors();
  },
  'state-dir': el => { st.path = el.dataset.path; st.file = null; paint(); },
  'state-close-file': () => { st.file = null; paint(); },
  'state-search': el => { st.query = el.value.trim().toLowerCase(); paint(); },
  async 'state-file'(el) {
    const ctx = st.ctx;
    const key = el.dataset.key;
    st.file = { key, loading: true };
    paint();
    const r = await api.settle(api.get('/api/backend/object?key=' + encodeURIComponent(key)));
    if (!ctx.alive() || !st.file || st.file.key !== key) return;
    st.file = r.error ? { key, error: r.error } : r.data;
    paint();
  },
};
