import * as api from '../api.js';
import { escapeHtml, timeAgo, plural, hasTime, safeId } from '../dom.js';
import { mayManage } from '../state.js';
import { uiConfirm, uiError } from './dialog.js';

const GITOPS_POLL_MS = 3000;
const GITOPS_POLL_LIMIT = 100;

/** The service a project runs as when it names none. */
export const PROJECT_RUN_AS = 'projects';

/** Console path and API path of a workflow or dashboard; '' when label or id is not a valid segment. */
export function itemPath(kind, label, id) {
  return safeId(label) && safeId(id) ? `/ui/${label}/${kind}/${id}` : '';
}
export function itemApi(kind, label, id) {
  return `/api/${kind}s/${encodeURIComponent(label)}/${encodeURIComponent(id)}`;
}

function sourceRefToURL(ref) {
  if (!ref || typeof ref !== 'string') return null;
  const m = ref.match(/^([^/\s]+)\/([^@\s]+)@([^:\s]+):(.+)$/);
  if (!m) return null;
  return 'https://github.com/' + encodeURIComponent(m[1]) + '/' + encodeURIComponent(m[2]) +
    '/blob/' + encodeURIComponent(m[3]) + '/' + m[4].split('/').map(encodeURIComponent).join('/');
}

export const gitopsApi = plural_ => `/api/${plural_}/_gitops`;

export function loadGitops(plural_, revalidate = false) {
  return api.settle(api.get(gitopsApi(plural_), { revalidate })).then(r => r.data || null);
}

/** The one-line GitOps status with its sync button, or '' when the kind is not synced from git. */
export function gitopsLineHtml(plural_, g) {
  if (!g || !g.enabled) return '';
  const s = g.status || {};
  const synced = hasTime(s.last_sync) ? 'synced ' + timeAgo(s.last_sync) : 'not synced yet';
  const warnings = Object.keys(s.warnings || {}).length;
  return `<span>GitOps</span>
    <span>${escapeHtml(s.owner)}/${escapeHtml(s.repo)}@${escapeHtml(s.branch)}</span>
    <span>${plural(s.managed || 0, 'managed item')}</span>
    <span>${s.running ? 'syncing…' : escapeHtml(synced)}</span>
    ${s.last_error ? `<span class="err" title="${escapeHtml(s.last_error)}">last sync failed</span>` : ''}
    ${warnings ? `<span class="warn">${plural(warnings, 'warning')}</span>` : ''}
    ${mayManage(plural_) ? `<button class="btn-mini" type="button" data-action="gitops-sync" data-kind="${plural_}"${s.running ? ' disabled' : ''}>Sync now</button>` : ''}`;
}

/** Why the last sync failed, or the files it could not apply, and the warnings it left, as banners under the status line. */
export function gitopsProblemsHtml(g) {
  const s = (g && g.status) || {};
  const byKey = map => Object.entries(map || {}).sort(([a], [b]) => a.localeCompare(b));
  const listHtml = entries => `<ul class="warn-list">${entries.map(([key, msg]) => `<li><code>${escapeHtml(key)}</code> ${escapeHtml(msg)}</li>`).join('')}</ul>`;
  const failed = byKey(s.failed);
  const warnings = byKey(s.warnings);
  let out = '';
  if (failed.length) out += `<div class="detail-banner danger"><strong>The last sync could not apply ${plural(failed.length, 'file')}.</strong> Anything synced from there before is unchanged.${listHtml(failed)}</div>`;
  else if (s.last_error) out += `<div class="detail-banner danger"><strong>The last sync failed.</strong> ${escapeHtml(s.last_error)}</div>`;
  if (warnings.length) out += `<div class="detail-banner warn"><strong>The last sync left ${plural(warnings.length, 'warning')}.</strong>${listHtml(warnings)}</div>`;
  return out;
}

export function gitopsWarningFor(g, label, id) {
  const w = (g && g.status && g.status.warnings) || {};
  return w[label + '/' + id] || '';
}

function gitopsFailureFor(g, ref) {
  const failed = (g && g.status && g.status.failed) || {};
  return failed[String(ref || '').replace(/^[^:]*:/, '')] || '';
}

/**
 * Starts a reconcile and follows it through the shared status: the server answers at once because a sync runs for
 * minutes, and the status only changes once the reconcile itself has written it.
 */
export async function syncGitops(plural_, btn, alive, repaint) {
  btn.disabled = true;
  btn.textContent = 'Syncing…';
  const first = await loadGitops(plural_, true);
  const before = ((first || {}).status || {}).last_sync || '';
  try {
    await api.post(`/api/${plural_}/_gitops/sync`);
  } catch (err) {
    await uiError('The sync did not start', err);
    if (alive()) repaint();
    return;
  }
  for (let i = 0; i < GITOPS_POLL_LIMIT && alive(); i++) {
    await new Promise(done => setTimeout(done, GITOPS_POLL_MS));
    const g = await loadGitops(plural_, true);
    const s = g && g.status;
    if (!s || (!s.running && (s.last_sync || '') !== before)) break;
  }
  api.invalidate(plural_);
  if (alive()) repaint();
}

/** The file an item is synced from as a link to it, or plain text when it is not on GitHub. */
export function sourceFileHtml(ref, text = ref) {
  const url = sourceRefToURL(ref);
  return url ? `<a href="${escapeHtml(url)}" target="_blank" rel="noopener" title="${escapeHtml(ref)}">${escapeHtml(text)}</a>` : escapeHtml(text);
}

export function gitopsBannerHtml(plural_, g, e) {
  const src = sourceRefToURL(e.source_ref) ? `Edit it at ${sourceFileHtml(e.source_ref)}.` : 'Edits here would be overwritten on the next sync.';
  const line = gitopsLineHtml(plural_, g);
  const failure = gitopsFailureFor(g, e.source_ref);
  const warning = gitopsWarningFor(g, e.label || plural_, e.id);
  return `<div class="detail-banner"><strong>Managed via GitOps.</strong> ${src}${line ? `<div class="gitops-line">${line}</div>` : ''}</div>`
    + (failure ? `<div class="detail-banner danger"><strong>The last sync could not apply this file.</strong> This page shows what was synced before. ${escapeHtml(failure)}</div>` : '')
    + (warning ? `<div class="detail-banner warn"><strong>The last sync warned about this item.</strong> ${escapeHtml(warning)}</div>` : '');
}

export function labelPillsHtml(items, current) {
  const labels = [...new Set(items.map(x => x.label || ''))].sort();
  if (labels.length < 2) return '';
  return `<button type="button" class="pill${current === '' ? ' active' : ''}" data-action="label-filter" data-value="">All labels</button>`
    + labels.map(l => `<button type="button" class="pill${current === l ? ' active' : ''}" data-action="label-filter" data-value="${escapeHtml(l)}">${escapeHtml(l || '(no label)')}</button>`).join('');
}

/** Items in label order, each label's group preceded by a header row spanning cols columns. */
export function groupedRowsHtml(items, cols, rowHtml) {
  const groups = new Map();
  for (const x of items) {
    const key = x.label || '';
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(x);
  }
  return [...groups.keys()].sort().map(label =>
    `<tr class="group-row"><th colspan="${cols}"><span class="label-chip">${escapeHtml(label || '(no label)')}</span><small>${groups.get(label).length}</small></th></tr>`
    + groups.get(label).map(rowHtml).join('')).join('');
}

/** Ranks items by a semantic search answer when there is one, else filters them by plain text. */
export function searchRank(st, items) {
  if (!st.q) return items;
  if (st.order) {
    const rank = new Map(st.order.map((k, i) => [k, i]));
    const key = x => x.label + '/' + x.id;
    return items.filter(x => rank.has(key(x))).sort((a, b) => rank.get(key(a)) - rank.get(key(b)));
  }
  const words = st.q.toLowerCase().split(/\s+/).filter(Boolean);
  return items.filter(x => {
    const hay = [x.name, x.short_name, x.description, x.prompt, x.cron, x.label].join('\n').toLowerCase();
    return words.every(w => hay.includes(w));
  });
}

export async function runSearch(plural_, st, q) {
  st.q = q.trim();
  st.order = null;
  st.semantic = false;
  if (!st.q) return;
  const asked = st.q;
  const r = await api.settle(api.get(`/api/${plural_}/_search?q=${encodeURIComponent(asked)}`));
  if (st.q !== asked || r.error) return;
  st.order = (r.data.hits || []).map(h => h.label + '/' + h.id);
  st.semantic = true;
}

export function searchNoteText(st, shown) {
  return st.q ? `${plural(shown, 'match', 'matches')} for “${st.q}” · ${st.semantic ? 'ranked by meaning' : 'text match'}` : '';
}

export async function confirmDelete(kind, label, id, note) {
  if (!(await uiConfirm(note, { title: `Delete this ${kind}?`, tone: 'danger', okLabel: 'Delete' }))) return false;
  try {
    await api.del(itemApi(kind, label, id));
  } catch (err) {
    await uiError(`The ${kind} was not deleted`, err);
    return false;
  }
  return true;
}

export function detailHeadHtml({ parent, parentTitle, label, name, description, tags, actions }) {
  return `<div class="page-head detail-head">
      <div class="detail-title">
        <div class="crumbs"><a href="/ui/${parent}">${escapeHtml(parentTitle)}</a>${label ? `<span class="crumb-sep">/</span><span class="label-chip">${escapeHtml(label)}</span>` : ''}</div>
        <h1 class="page-title">${escapeHtml(name)}</h1>
        ${description ? `<p class="page-desc">${escapeHtml(description)}</p>` : ''}
        <div class="detail-tags">${tags}</div>
      </div>
      <div class="page-actions detail-actions">${actions}</div>
    </div>`;
}

/** Skill ids as a chip picker; catalog is the answer of GET /api/skills. */
export function skillPickerHtml(id, catalog, selected) {
  const known = new Set((catalog || []).map(s => s.id));
  const extra = (selected || []).filter(s => !known.has(s)).map(s => ({ id: s, name: s, missing: true }));
  const all = [...(catalog || []).filter(s => s.kind === 'builtin' || s.enabled), ...extra];
  if (!all.length) return `<div class="chip-select" id="${id}"><span class="muted small">No skills exist yet.</span></div>`;
  return `<div class="chip-select" id="${id}">${all.map(s =>
    `<button type="button" class="chip${(selected || []).includes(s.id) ? ' on' : ''}" data-action="chip-toggle" data-id="${escapeHtml(s.id)}" title="${escapeHtml(s.missing ? 'This skill no longer exists' : s.description || '')}">${escapeHtml(s.name || s.id)}</button>`).join('')}</div>`;
}

export function pickedSkills(id) {
  return [...document.querySelectorAll(`#${id} .chip.on`)].map(b => b.dataset.id);
}

export function runAsText(e) {
  return e.run_as || e.label || '';
}
