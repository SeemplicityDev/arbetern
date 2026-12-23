import { escapeHtml, fmtInt, plural, safeExternalUrl, safeId } from '../dom.js';
import { itemPath } from './automation.js';
import { personHtml } from './people.js';

/** The series of a pull request chart. */
export const OPENED = { cls: 'pr-opened', label: 'Opened', of: p => p.opened || 0 };
export const MERGED = { cls: 'pr-merged', label: 'Merged', of: p => p.merged || 0 };
export const CLOSED = { cls: 'pr-closed', label: 'Closed without a merge', of: p => p.closed || 0 };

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

/** Whom or what a pull request, or a row of figures about several, was opened for. */
export function originHtml(p) {
  const o = p.origin;
  const html = o && Object.hasOwn(ORIGINS, o.kind) ? ORIGINS[o.kind](o, p) : '';
  return html || '<span class="muted">—</span>';
}

/** The title of a pull request, linked, over its repository and number. */
export function pullTitleHtml(p) {
  const url = escapeHtml(safeExternalUrl(p.url) || '#');
  return `<a href="${url}" target="_blank" rel="noopener">${escapeHtml(p.title)}</a>
    <span class="sub">${escapeHtml(p.repo)} #${fmtInt(p.number).replace(/,/g, '')}${p.comments ? ' · ' + plural(p.comments, 'comment') : ''}</span>`;
}

/** Where a pull request stands, for a status pill. */
export function pullStatus(p) {
  if (p.merged_at) return ['ok', 'merged'];
  if (p.closed_at) return ['failed', 'closed', 'Closed without a merge'];
  return p.draft ? ['paused', 'draft'] : ['open', 'open'];
}
