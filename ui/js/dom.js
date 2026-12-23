export const byId = id => document.getElementById(id);
export const $ = (sel, root = document) => root.querySelector(sel);
export const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];

export function escapeHtml(str) {
  return String(str == null ? '' : str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

/** http(s) URL as an absolute href, or '' for anything else. */
export function safeExternalUrl(value) {
  if (!String(value || '').trim()) return '';
  try {
    const url = new URL(String(value), window.location.origin);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : '';
  } catch (e) {
    return '';
  }
}

const SAFE_ID_RE = /^[a-z0-9][a-z0-9-]{0,62}$/;
const SESSION_ID_RE = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;

/** The id when it matches the alphabet the server validates ids against, else null. */
export function safeId(id) { return typeof id === 'string' && SAFE_ID_RE.test(id) ? id : null; }

export function sessionPath(id) {
  return typeof id === 'string' && SESSION_ID_RE.test(id) ? '/ui/session/' + id : '';
}

export function elem(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text != null) node.textContent = text;
  return node;
}

const num = n => { const v = Number(n); return Number.isFinite(v) ? v : 0; };

export const fmtInt = n => num(n).toLocaleString('en-US');
export const money = n => '$' + num(n).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
export const money4 = n => (num(n) >= 1 ? money(n) : '$' + num(n).toFixed(4));
export function tok(n) {
  n = num(n);
  if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n);
}
export const pct = v => num(v).toFixed(num(v) && num(v) < 10 ? 1 : 0) + '%';
/** A share from 0 to 1 as a percentage, or a dash when it is a share of nothing. */
export const sharePct = (share, of) => (of ? pct(num(share) * 100) : '—');
export const plural = (n, word, many) => `${fmtInt(n)} ${num(n) === 1 ? word : many || word + 's'}`;

export function fmtBytes(n) {
  n = num(n);
  const units = ['B', 'KB', 'MB', 'GB'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return `${i ? n.toFixed(1) : n} ${units[i]}`;
}

export function timeAgo(iso) {
  const t = new Date(iso).getTime();
  if (!t || t < 0) return '';
  const s = Math.max(0, (Date.now() - t) / 1000);
  if (s < 60) return 'just now';
  if (s < 3600) return Math.floor(s / 60) + 'm ago';
  if (s < 86400) return Math.floor(s / 3600) + 'h ago';
  if (s < 2592000) return Math.floor(s / 86400) + 'd ago';
  return new Date(t).toLocaleDateString();
}

/** Go encodes an unset time as year 1; treat that as absent. */
export function hasTime(iso) {
  if (!iso) return false;
  const t = new Date(iso).getTime();
  return Number.isFinite(t) && t > 0;
}

export function fmtDateTime(iso) {
  if (!hasTime(iso)) return '—';
  return new Date(iso).toLocaleString();
}

export function fmtClock(iso) {
  if (!hasTime(iso)) return '';
  return new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

export function fmtDuration(ms) {
  ms = num(ms);
  if (ms < 1000) return ms + ' ms';
  if (ms < 60000) return (ms / 1000).toFixed(1) + ' s';
  return `${Math.floor(ms / 60000)}m ${Math.round((ms % 60000) / 1000)}s`;
}

export function fmtHours(h) {
  h = num(h);
  if (!h) return '—';
  if (h < 1) return Math.max(1, Math.round(h * 60)) + 'm';
  if (h < 48) return (h < 10 ? h.toFixed(1) : Math.round(h)) + 'h';
  return (h / 24).toFixed(1) + 'd';
}

/** Today, or a day offset from it, as YYYY-MM-DD in UTC (the server's day boundary). */
export function utcDay(offset = 0) {
  return new Date(Date.now() + offset * 86400000).toISOString().slice(0, 10);
}

export const emptyHtml = (text, tall) => `<div class="empty${tall ? ' tall' : ''}">${escapeHtml(text)}</div>`;

export function errorHtml(err, what) {
  const msg = err && err.message ? err.message : String(err || 'unknown error');
  return `<div class="empty tall error-note"><strong>${escapeHtml(what || 'This could not be loaded.')}</strong><span>${escapeHtml(msg)}</span></div>`;
}

export function statusPillHtml([cls, label, title]) {
  return `<span class="status-pill ${escapeHtml(cls)}" title="${escapeHtml(title || '')}">${escapeHtml(label)}</span>`;
}

export function timeCellHtml(iso) {
  return `<td class="muted" title="${escapeHtml(hasTime(iso) ? fmtDateTime(iso) : '')}">${hasTime(iso) ? timeAgo(iso) : '—'}</td>`;
}

export function pausedStatus(e) {
  return e.disabled_reason ? ['auto', 'auto-paused', e.disabled_reason] : ['paused', 'paused', ''];
}

export function tagHtml(text, cls) {
  return `<span class="tag${cls ? ' ' + escapeHtml(cls) : ''}">${escapeHtml(text)}</span>`;
}

export function chipsHtml(list, cls) {
  return (list || []).map(v => `<code class="tool-chip${cls ? ' ' + cls : ''}">${escapeHtml(v)}</code>`).join('');
}

const AVATAR_COLORS = ['#7297bd', '#8f87b8', '#83b08a', '#c0a368', '#76a8b8', '#c47f7f', '#c79a5e'];

function hashColor(str) {
  let h = 0;
  for (const ch of String(str || '')) h = (h * 31 + ch.codePointAt(0)) >>> 0;
  return AVATAR_COLORS[h % AVATAR_COLORS.length];
}

function initialsOf(name) {
  const parts = String(name || '').trim().split(/\s+/).filter(Boolean);
  if (!parts.length) return '?';
  return (parts[0][0] + (parts.length > 1 ? parts[parts.length - 1][0] : '')).toUpperCase();
}

export function avatarHtml(name, muted) {
  const css = !muted && name ? ` data-css="background:${hashColor(name)}"` : '';
  return `<span class="user-avatar${muted ? ' muted' : ''}"${css}>${escapeHtml(muted ? '?' : initialsOf(name))}</span>`;
}

/** Redraws an avatarHtml avatar for another name. */
export function redrawAvatar(el, name) {
  el.classList.remove('muted');
  el.dataset.css = `background:${hashColor(name)}`;
  el.textContent = initialsOf(name);
}

/** A person as the console names them: name, else email, else id. */
export function personLabel(p) {
  if (!p) return '';
  if (typeof p === 'string') return p;
  return p.name || p.email || p.id || '';
}

/** A labelled value; html, when given, is markup shown instead of the value. */
export function metaItemHtml(label, value, html) {
  return `<div class="meta-item"><div class="label">${escapeHtml(label)}</div><div class="value">${html || escapeHtml(value)}</div></div>`;
}

/** Rows of a label and its value, which is HTML. */
export function factListHtml(rows) {
  return `<dl class="facts">${rows.map(([label, html]) => `<dt>${escapeHtml(label)}</dt><dd>${html}</dd>`).join('')}</dl>`;
}

export function pillsHtml(items, current, action) {
  return items.map(([value, label]) =>
    `<button type="button" class="pill${String(value) === String(current) ? ' active' : ''}" data-action="${action}" data-value="${escapeHtml(value)}">${escapeHtml(label)}</button>`).join('');
}

export function dataTable(el, emptyText, headers, rows, cellsOf) {
  if (!el) return;
  if (!rows || !rows.length) { el.innerHTML = emptyHtml(emptyText); return; }
  el.innerHTML = `<table class="data-table"><thead><tr>${headers.map(h => {
    const [label, cls] = Array.isArray(h) ? h : [h, ''];
    return `<th${cls ? ` class="${cls}"` : ''}>${escapeHtml(label)}</th>`;
  }).join('')}</tr></thead><tbody>${rows.map(r => `<tr>${cellsOf(r)}</tr>`).join('')}</tbody></table>`;
}

function applyCssTo(el) {
  for (const decl of (el.dataset.css || '').split(';')) {
    const i = decl.indexOf(':');
    if (i > 0) el.style.setProperty(decl.slice(0, i).trim(), decl.slice(i + 1).trim());
  }
}

/**
 * Applies data-css="prop:value;…" through the CSSOM for every node added to the page. Markup carries no style
 * attribute because the Content-Security-Policy refuses inline styles.
 */
export function watchCss(root = document.documentElement) {
  const apply = node => {
    if (node.nodeType !== 1) return;
    if (node.dataset && node.dataset.css) applyCssTo(node);
    node.querySelectorAll('[data-css]').forEach(applyCssTo);
  };
  apply(root);
  new MutationObserver(muts => {
    for (const m of muts) {
      if (m.type === 'attributes') applyCssTo(m.target);
      else m.addedNodes.forEach(apply);
    }
  }).observe(root, { childList: true, subtree: true, attributes: true, attributeFilter: ['data-css'] });
}

export function debounce(fn, ms) {
  let timer = 0;
  return (...args) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), ms);
  };
}

/** Keeps open <details data-key> elements open across a re-render. */
export function keepOpen(root, render) {
  const open = new Set($$('details[data-key][open]', root).map(d => d.dataset.key));
  render();
  $$('details[data-key]', root).forEach(d => { if (open.has(d.dataset.key)) d.open = true; });
}

/** Daily rows keyed YYYY-MM-DD padded to a full window of UTC days; windowDays 0 keeps what is there, sorted. */
export function fillDays(daily, windowDays, blank) {
  const byKey = new Map((daily || []).map(d => [d.key, d]));
  if (!windowDays) return [...byKey.values()].sort((a, b) => (a.key < b.key ? -1 : 1));
  const out = [];
  const end = new Date();
  end.setUTCHours(0, 0, 0, 0);
  for (let i = windowDays - 1; i >= 0; i--) {
    const key = new Date(end.getTime() - i * 86400000).toISOString().slice(0, 10);
    out.push(byKey.get(key) || blank(key));
  }
  return out;
}
