import * as api from '../api.js';
import { byId, escapeHtml, avatarHtml, sessionPath, plural, debounce } from '../dom.js';
import { openForm } from './dialog.js';
import { copyText, inDesktop } from './desktop.js';

const MAX_SHARE = 20;
const ROLES = [['collaborator', 'Collaborator'], ['viewer', 'Viewer']];

let form = null;

export const isGroup = subject => String(subject || '').startsWith('group:');

/** An avatar with the name as its title; group draws the Slack-group mark instead of initials. */
export function faceHtml(name, { small = false, group = false, title = name } = {}) {
  const html = group ? '<span class="user-avatar muted">#</span>' : avatarHtml(name, !name);
  return html.replace('class="user-avatar', `title="${escapeHtml(title || '')}" class="user-avatar${small ? ' sm' : ''}`);
}

/** Avatars of the people of a session, overlapping, with the ones past max counted. */
export function stackHtml(people, { max = 5, small = true } = {}) {
  const shown = people.slice(0, max);
  const rest = people.slice(max);
  return `<span class="avatar-stack">${shown.map(p => faceHtml(p.name, { small, group: p.group, title: p.title || p.name })).join('')}${
    rest.length ? `<span class="user-avatar muted${small ? ' sm' : ''}" title="${escapeHtml(rest.map(p => p.name).join(', '))}">+${rest.length}</span>` : ''}</span>`;
}

/** What an access grant lacks, in the server's own form: "datadog (read), github (write)". */
export function missingText(m) {
  return [...((m && m.read) || []).map(i => `${i} (read)`), ...((m && m.write) || []).map(i => `${i} (write)`)].join(', ');
}

function accessNote(e) {
  if (isGroup(e.subject)) {
    return ['', `Slack group${e.members ? ` · ${plural(e.members, 'person', 'people')}` : ''}. Each member's own access decides what they can do.`];
  }
  const used = missingText(e.missing);
  const lacks = used ? `the session has used ${used}, which their access does not include.` : 'their access does not cover what the session has used.';
  switch (e.can) {
    case 'none': return ['stop', `Cannot open it: ${lacks}`];
    case 'viewer': return [e.role === 'collaborator' ? 'warn' : '', `Can watch only: ${lacks}`];
    case 'collaborator': return ['', 'Their access covers everything the session has used.'];
  }
  return ['', e.email ? `${e.email} · checked against the session when you save.` : 'Checked against the session when you save.'];
}

function entryHtml(e) {
  const subject = escapeHtml(e.subject);
  const group = isGroup(e.subject);
  const name = e.label || e.subject;
  const [tone, note] = accessNote(e);
  return `<div class="share-row${e.can === 'none' ? ' no' : ''}">
      ${faceHtml(name, { group })}
      <span class="person-name"><b>${escapeHtml(name)}</b><small class="share-why${tone ? ' ' + tone : ''}">${escapeHtml(note)}</small></span>
      <select class="form-input share-role" data-change="share-role" data-subject="${subject}" aria-label="Role of ${escapeHtml(name)}">
        ${ROLES.map(([value, label]) => `<option value="${value}"${e.role === value ? ' selected' : ''}>${label}</option>`).join('')}
      </select>
      <button type="button" class="btn-mini danger" data-action="share-remove" data-subject="${subject}" aria-label="Remove ${escapeHtml(name)}">Remove</button>
    </div>`;
}

function paintEntries() {
  const el = byId('share-entries');
  if (!el || !form) return;
  el.innerHTML = form.entries.length
    ? form.entries.map(entryHtml).join('')
    : '<div class="empty">Nobody yet. Only you and state viewers see this session.</div>';
  byId('share-count').textContent = `${form.entries.length} of ${MAX_SHARE}`;
}

function resultHtml(r, group) {
  const added = form.entries.some(e => e.subject === r.subject);
  const name = group ? (r.handle ? '@' + r.handle : r.name) : r.name || r.email || r.subject;
  const sub = group ? `${r.handle && r.name ? r.name + ' · ' : ''}Slack group · ${plural(r.members, 'person', 'people')}` : r.email || '';
  return `<button type="button" class="share-result" data-action="share-add" data-subject="${escapeHtml(r.subject)}"${added ? ' disabled' : ''}>
      ${faceHtml(name, { group })}
      <span class="person-name"><b>${escapeHtml(name)}</b><small>${escapeHtml(sub)}</small></span>
      <span class="share-add">${added ? 'Added' : group ? 'Add as viewer' : 'Add'}</span>
    </button>`;
}

function paintResults(text) {
  const el = byId('share-results');
  if (!el || !form) return;
  const { people, groups } = form.found;
  el.hidden = !text && !people.length && !groups.length;
  el.innerHTML = text ? `<div class="share-status">${escapeHtml(text)}</div>`
    : people.map(p => resultHtml(p, false)).join('') + groups.map(g => resultHtml(g, true)).join('');
}

async function search() {
  const st = form;
  if (!st) return;
  const q = byId('share-search').value.trim();
  const seq = ++st.seq;
  st.found = { people: [], groups: [] };
  if (q.length < 2) { paintResults(''); return; }
  paintResults('Searching…');
  let out;
  try {
    out = await api.get('/api/directory?q=' + encodeURIComponent(q));
  } catch (err) {
    if (form === st && seq === st.seq) paintResults(err.message);
    return;
  }
  if (form !== st || seq !== st.seq) return;
  st.found = { people: out.people || [], groups: out.groups || [] };
  paintResults(st.found.people.length || st.found.groups.length ? '' : 'Nobody and no Slack group matches. Try a full email address or a group name.');
}

const searchSoon = debounce(search, 250);

function add(subject) {
  const hit = [...form.found.people, ...form.found.groups].find(r => r.subject === subject);
  if (!hit || form.entries.some(e => e.subject === subject)) return;
  if (form.entries.length >= MAX_SHARE) { paintResults(`A session is shared with at most ${MAX_SHARE} people and groups.`); return; }
  const group = isGroup(subject);
  form.entries.push({
    subject,
    role: group ? 'viewer' : 'collaborator',
    label: group ? (hit.handle ? '@' + hit.handle : hit.name) : hit.name || hit.email || subject,
    email: hit.email || '',
    members: hit.members || 0,
  });
  form.found = { people: [], groups: [] };
  byId('share-search').value = '';
  paintResults('');
  paintEntries();
  byId('share-search').focus();
}

/** The address a session is opened at from outside the console. */
export function sessionLink(id) {
  return (inDesktop() ? 'https://' + location.host : location.origin) + sessionPath(id);
}

/** Opens the share form of a session; onSaved gets the stored list once the opener has saved it. */
export async function openShare(id, onSaved) {
  const url = `/api/sessions/${encodeURIComponent(id)}/share`;
  const out = await api.get(url);
  const st = { id, entries: (out.share || []).map(e => ({ ...e })), found: { people: [], groups: [] }, seq: 0 };
  form = st;
  openForm({
    title: 'Share this session',
    subtitle: 'People you add see it live. Collaborators can also send requests, which run with their own access.',
    saveLabel: 'Save',
    html: `<div class="form-field">
        <div class="form-label">Add people or Slack groups</div>
        <input class="form-input" id="share-search" type="search" placeholder="An email address, or the name of a Slack group" data-input="share-search" data-enter="share-search-now" aria-controls="share-results">
        <div class="share-results" id="share-results" hidden></div>
      </div>
      <div class="form-field">
        <div class="form-label">Shared with <small id="share-count"></small></div>
        <div class="share-list" id="share-entries"></div>
        <div class="form-hint">A collaborator's request runs for them: their access is checked on every call, and a write waits for their own approval. Nothing reaches further than you may.</div>
      </div>
      <div class="form-field">
        <div class="form-label">Link</div>
        <div class="share-link"><code id="share-link">${escapeHtml(sessionLink(id))}</code><button type="button" class="btn-mini" data-action="share-copy">Copy link</button></div>
        <div class="form-hint">The link opens the session only for you and the people above.</div>
      </div>`,
    async onSave() {
      const saved = await api.put(url, { share: st.entries.map(e => ({ subject: e.subject, role: e.role })) });
      return () => { if (onSaved) onSaved(saved.share || []); };
    },
    onClose() { if (form === st) form = null; },
  });
  paintEntries();
}

/** The share form's controls; the page that opens the form spreads these into its actions. */
export const shareActions = {
  'share-search': () => searchSoon(),
  'share-search-now': () => search(),
  'share-add': el => { if (form) add(el.dataset.subject); },
  'share-role': el => {
    const e = form && form.entries.find(x => x.subject === el.dataset.subject);
    if (!e) return;
    e.role = el.value === 'viewer' ? 'viewer' : 'collaborator';
    paintEntries();
    const again = [...byId('share-entries').querySelectorAll('select')].find(x => x.dataset.subject === e.subject);
    if (again) again.focus();
  },
  'share-remove': el => {
    if (!form) return;
    form.entries = form.entries.filter(e => e.subject !== el.dataset.subject);
    paintEntries();
    paintResults('');
  },
  async 'share-copy'(el) {
    if (!form) return;
    try {
      await copyText(sessionLink(form.id));
      el.textContent = 'Copied';
    } catch (err) {
      getSelection().selectAllChildren(byId('share-link'));
      el.textContent = 'Selected, copy it';
    }
    setTimeout(() => { el.textContent = 'Copy link'; }, 1600);
  },
};
