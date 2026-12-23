import * as api from '../api.js';
import { byId, $, $$, escapeHtml, emptyHtml, errorHtml, fmtBytes, fmtInt, plural, timeCellHtml, debounce } from '../dom.js';

const COUNT_POLL_MS = 1500;

const FOLDER_ICON = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/></svg>';
const FILE_ICON = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M7 3h7l5 5v13a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z"/><path d="M14 3v5h5"/></svg>';

// path is the open folder. prefix is what is listed: path, or path and the start of a name when the folder is long,
// which is when it takes more than one page and only the server can search it.
const blank = () => ({
  ctx: null, tab: 'objects', path: '', prefix: '', query: '', long: false, seq: 0, paintedSeq: 0, asking: false,
  pages: [], totals: new Map(), file: null, summary: null, vectors: null, error: null,
});

let st = blank();

const nameOf = key => key.slice(st.path.length);
const matches = key => st.long || !st.query || nameOf(key).toLowerCase().includes(st.query.toLowerCase());
const counting = () => st.pages.some(p => !p.counted);
const hasMore = () => !!(st.pages.length && st.pages.at(-1).next);
const pageUrl = (what, after) => `/api/backend/${what}?prefix=${encodeURIComponent(st.prefix)}&after=${encodeURIComponent(after)}`;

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

const plus = (text, total) => text.replace(/^[\d,.]+/, n => (total.partial ? n + '+' : n));

function totalCellsHtml(key) {
  const t = st.totals.get(key);
  if (!t) return `<td class="muted">${counting() ? 'counting…' : '—'}</td><td class="n"></td><td></td>`;
  return `<td class="muted">${plus(plural(t.objects, 'object'), t)}</td><td class="n">${plus(fmtBytes(t.bytes), t)}</td>${timeCellHtml(t.last_modified)}`;
}

function folderRowHtml(key) {
  return `<tr data-folder="${escapeHtml(key)}"><td><button type="button" class="tree-name" data-action="state-dir" data-path="${escapeHtml(key)}">${FOLDER_ICON}<span>${escapeHtml(nameOf(key))}</span></button></td>${totalCellsHtml(key)}</tr>`;
}

function fileRowHtml(o) {
  return `<tr>
      <td><button type="button" class="tree-name" data-action="state-file" data-key="${escapeHtml(o.key)}">${FILE_ICON}<span>${escapeHtml(nameOf(o.key))}</span></button></td>
      <td class="muted">object</td>
      <td class="n">${fmtBytes(o.size)}</td>
      ${timeCellHtml(o.last_modified)}
    </tr>`;
}

function listPanel(strip, body) {
  return `<div class="list-panel">${strip ? `<div class="panel-strip">${strip}</div>` : ''}<div class="list-scroll">${body}</div></div>`;
}

function sumText() {
  if (st.error || !st.pages.length) return '';
  const names = st.pages.flatMap(p => [...p.folders, ...p.objects.map(o => o.key)]);
  if (st.query) {
    const found = names.filter(matches).length;
    return st.long ? `${fmtInt(found)}${hasMore() ? '+' : ''} starting with “${st.query}”` : `${fmtInt(found)} of ${fmtInt(names.length)} match “${st.query}”`;
  }
  if (hasMore()) return `first ${fmtInt(names.length)} names`;
  if (counting()) return 'counting…';
  const sum = { objects: 0, bytes: 0, partial: false };
  for (const p of st.pages) {
    for (const key of p.folders) {
      const t = st.totals.get(key);
      if (!t) return '';
      sum.objects += t.objects;
      sum.bytes += t.bytes;
      sum.partial ||= !!t.partial;
    }
    for (const o of p.objects) {
      sum.objects++;
      sum.bytes += o.size;
    }
  }
  return `${plus(plural(sum.objects, 'object'), sum)} · ${plus(fmtBytes(sum.bytes), sum)}`;
}

function listingHtml() {
  const strip = `${crumbsHtml(st.path)}<span id="state-sum">${escapeHtml(sumText())}</span>`;
  if (st.error) return listPanel(strip, errorHtml(st.error, st.error.status === 403 ? 'The server refused: this view takes the state_viewer role.' : 'This folder could not be listed.'));
  if (!st.pages.length) return listPanel(strip, emptyHtml('Loading…', true));
  const rows = st.pages.flatMap(p => [...p.folders.filter(matches).map(folderRowHtml), ...p.objects.filter(o => matches(o.key)).map(fileRowHtml)]);
  if (!rows.length) {
    return listPanel(strip, emptyHtml(st.query ? `No name in this folder ${st.long ? 'starts with' : 'contains'} “${st.query}”.` : 'This folder is empty.', true));
  }
  return listPanel(strip, `<table class="data-table"><thead><tr><th>Name</th><th>Kind</th><th class="n">Size</th><th>Modified</th></tr></thead><tbody>${rows.join('')}</tbody></table>${
    hasMore() ? '<div class="list-more"><button type="button" class="btn-mini" data-action="state-more">Show more</button></div>' : ''}`);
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
  const query = st.query.toLowerCase();
  const rows = all.filter(x => !query || x.key.toLowerCase().includes(query) || JSON.stringify(x.metadata || {}).toLowerCase().includes(query));
  const strip = query ? `${plural(rows.length, 'match', 'matches')} for “${escapeHtml(st.query)}”` : v.truncated ? `Showing the first ${all.length} vectors.` : plural(all.length, 'vector');
  if (!rows.length) return listPanel(strip, emptyHtml(query ? 'No vector matches this filter.' : 'The index is empty.', true));
  return listPanel(strip, '<table class="data-table"><thead><tr><th>Key</th><th>Metadata</th></tr></thead><tbody>' +
    rows.map(x => {
      const meta = JSON.stringify(x.metadata || {});
      return `<tr><td class="meta-cell" title="${escapeHtml(x.key)}">${escapeHtml(x.key)}</td><td class="meta-cell" title="${escapeHtml(meta)}">${escapeHtml(meta)}</td></tr>`;
    }).join('') + '</tbody></table>');
}

function paintSummary() {
  const el = byId('state-summary');
  if (!el || !st.summary) return;
  const { state, vectors } = st.summary;
  el.innerHTML = [
    `<span class="chip">bucket <b class="key">${escapeHtml(state.bucket)}</b></span>`,
    state.prefix ? `<span class="chip">prefix <b class="key">${escapeHtml(state.prefix)}</b></span>` : '',
    `<span class="chip">region <b class="key">${escapeHtml(state.region)}</b></span>`,
    vectors ? `<span class="chip">vectors <b class="key">${escapeHtml(vectors.bucket || vectors.arn)}</b> / <b class="key">${escapeHtml(vectors.name || '')}</b> · ${escapeHtml(vectors.metric || '')}</span>` : '<span class="chip">vectors <b>not configured</b></span>',
  ].filter(Boolean).join('');
}

function paint() {
  const body = byId('state-body');
  if (!body) return;
  byId('state-tabs').innerHTML = [['objects', 'Objects'], ['vectors', 'Vectors']].map(([id, label]) =>
    `<button type="button" class="pill${st.tab === id ? ' active' : ''}" data-action="state-tab" data-value="${id}">${label}</button>`).join('');
  byId('state-search').placeholder = st.tab === 'vectors' ? 'Filter vectors' : st.long ? 'Name starts with…' : 'Filter this folder';
  if (st.tab === 'vectors') { body.innerHTML = vectorsHtml(); return; }
  const scrolled = st.paintedSeq === st.seq ? ($('.list-scroll', body) || {}).scrollTop : 0;
  const file = fileHtml();
  body.innerHTML = `<div class="backend-grid${file ? ' with-file' : ''}">${listingHtml()}${file}</div>`;
  $('.list-scroll', body).scrollTop = scrolled || 0;
  st.paintedSeq = st.seq;
}

// Only the cells of the totals change, so that a count coming in leaves focus and scroll where they are.
function paintTotals() {
  const body = byId('state-body');
  if (!body || st.tab !== 'objects' || !byId('state-sum')) return;
  for (const row of $$('tr[data-folder]', body)) {
    while (row.children.length > 1) row.lastElementChild.remove();
    row.insertAdjacentHTML('beforeend', totalCellsHtml(row.dataset.folder));
  }
  byId('state-sum').textContent = sumText();
}

function takeTotals(data) {
  for (const [key, total] of Object.entries(data.folders)) st.totals.set(key, total);
}

async function loadTotals() {
  const { ctx, seq } = st;
  const open = st.pages.filter(p => !p.counted);
  if (st.asking || !open.length) return;
  st.asking = true;
  const answers = await Promise.all(open.map(p => api.settle(api.get(pageUrl('totals', p.after)))));
  if (!ctx.alive() || seq !== st.seq) return;
  st.asking = false;
  answers.forEach((r, i) => {
    open[i].counted = !!r.error || !r.data.counting;
    if (r.data) takeTotals(r.data);
  });
  paintTotals();
}

function pageOf(after, listing) {
  const kept = api.peek(pageUrl('totals', after));
  if (kept) takeTotals(kept.data);
  return { after, ...listing, counted: !listing.folders.length };
}

async function list(prefix) {
  const { ctx } = st;
  const seq = ++st.seq;
  Object.assign(st, { prefix, pages: [], totals: new Map(), error: null, asking: false });
  paint();
  await api.swr(pageUrl('objects', ''), r => {
    if (!ctx.alive() || seq !== st.seq) return;
    st.error = r.error || null;
    if (r.data) {
      st.pages = [pageOf('', r.data)];
      if (prefix === st.path) st.long = !!r.data.next;
      if (prefix === st.path && st.long && st.query) search();
    }
    paint();
    loadTotals();
  });
}

const search = debounce(() => { if (st.ctx && st.ctx.alive()) list(st.path + st.query); }, 250);

function openFolder(path) {
  Object.assign(st, { path, query: '', long: false, file: null });
  byId('state-search').value = '';
  return list(path);
}

async function loadVectors() {
  const { ctx } = st;
  const r = await api.settle(api.get('/api/backend/vectors'));
  if (!ctx.alive()) return;
  st.vectors = r.error ? { error: r.error } : r.data;
  paint();
}

/** The read-only browser of the state bucket and the vector index. */
export async function renderState(ctx, root) {
  st = { ...blank(), ctx };
  root.innerHTML = `<p class="page-note">Everything arbetern stores: sessions, transcripts, workflows, projects, the access policy. Read-only.</p>
    <div class="state-bar"><div class="pills" id="state-tabs"></div><input class="search-input" id="state-search" type="search" aria-label="Filter" autocomplete="off" autocapitalize="off" spellcheck="false" data-input="state-search"></div>
    <div class="chip-row" id="state-summary"></div>
    <div id="state-body"></div>`;
  ctx.every(COUNT_POLL_MS, loadTotals);
  await Promise.all([openFolder(''), api.swr('/api/backend', r => {
    if (!ctx.alive() || !r.data) return;
    st.summary = r.data;
    paintSummary();
  })]);
}

/** Lets go of what the section loaded, which can be a lot of listing. */
export function leaveState() { st = blank(); }

export const stateActions = {
  'state-tab': el => {
    if (st.tab === el.dataset.value) return;
    st.tab = el.dataset.value;
    st.query = '';
    byId('state-search').value = '';
    if (st.tab === 'vectors' && !st.vectors) loadVectors();
    if (st.tab === 'objects' && st.prefix !== st.path) list(st.path);
    else paint();
  },
  'state-dir': el => openFolder(el.dataset.path),
  'state-close-file': () => { st.file = null; paint(); },
  'state-search': el => {
    st.query = el.value.trim();
    if (st.tab === 'objects' && st.long) search();
    else paint();
  },
  async 'state-more'(el) {
    const { ctx, seq } = st;
    const after = st.pages.at(-1).next;
    el.disabled = true;
    try {
      const listing = await api.get(pageUrl('objects', after));
      if (!ctx.alive() || seq !== st.seq) return;
      st.pages.push(pageOf(after, listing));
      paint();
      loadTotals();
    } finally {
      el.disabled = false;
    }
  },
  async 'state-file'(el) {
    const { ctx } = st;
    const key = el.dataset.key;
    st.file = { key, loading: true };
    paint();
    const r = await api.settle(api.get('/api/backend/object?key=' + encodeURIComponent(key)));
    if (!ctx.alive() || !st.file || st.file.key !== key) return;
    st.file = r.error ? { key, error: r.error } : r.data;
    paint();
  },
};
