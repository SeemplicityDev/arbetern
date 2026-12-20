import * as api from '../api.js';
import { escapeHtml, avatarHtml, redrawAvatar } from '../dom.js';
import { SERVICE_PREFIX } from './policy.js';

const SLACK_ID_RE = /^[UWS][A-Z0-9]{2,23}$/;
const SUBJECT_RE = /^(?:user|group):([UWS][A-Z0-9]{2,23})$/;
const BATCH = 100;
const BATCH_WAIT_MS = 20;
const MAX_NAMES = 2000;

const names = new Map();
const queued = new Set();
const asking = new Map();
let timer = 0;

const isSlackId = id => SLACK_ID_RE.test(id);

/** The Slack user or group id a policy subject names, or '' for any other subject. */
export const subjectId = subject => (SUBJECT_RE.exec(String(subject || '')) || [])[1] || '';

function remember(id, name) {
  names.delete(id);
  names.set(id, name);
  if (names.size > MAX_NAMES) names.delete(names.keys().next().value);
}

function show(el, name) {
  if (el.classList.contains('user-avatar')) {
    redrawAvatar(el, name);
    el.title = [name, el.dataset.note].filter(Boolean).join(' · ');
  } else if (el.textContent !== name) {
    el.textContent = name;
  }
}

function fill(ids) {
  const named = new Set(ids.filter(id => names.has(id)));
  if (!named.size) return;
  for (const el of document.querySelectorAll('[data-person]')) {
    if (named.has(el.dataset.person)) show(el, names.get(el.dataset.person));
  }
}

function ask(ids) {
  const done = api.get('/api/directory/names?ids=' + ids.join(',')).then(out => {
    const got = (out && out.names) || {};
    ids.forEach(id => { if (got[id]) remember(id, got[id]); });
    fill(ids);
  }, () => {}).finally(() => ids.forEach(id => { if (asking.get(id) === done) asking.delete(id); }));
  ids.forEach(id => asking.set(id, done));
}

function flush() {
  clearTimeout(timer);
  timer = 0;
  const ids = [...queued].sort();
  queued.clear();
  for (let i = 0; i < ids.length; i += BATCH) ask(ids.slice(i, i + BATCH));
}

function want(id) {
  if (!isSlackId(id) || names.has(id) || asking.has(id)) return;
  queued.add(id);
  if (!timer) timer = setTimeout(flush, BATCH_WAIT_MS);
}

/** Asks the directory for the ids not named yet; resolves to whether it named any of them. */
export function loadNames(ids) {
  const unnamed = [...new Set(ids)].filter(id => isSlackId(id) && !names.has(id));
  unnamed.forEach(want);
  if (queued.size) flush();
  return Promise.all(unnamed.map(id => asking.get(id)).filter(Boolean)).then(() => unnamed.some(id => names.has(id)));
}

/** How the console names a principal: a Slack user or group by its directory name, else fallback, else a service by its name, else the id. */
export function nameOf(id, fallback = '') {
  const key = String(id || '');
  if (isSlackId(key)) {
    want(key);
    return names.get(key) || fallback || key;
  }
  return fallback || (key.startsWith(SERVICE_PREFIX) ? key.slice(SERVICE_PREFIX.length) : key);
}

/** A principal's name as markup that follows the directory's answer, with the id on hover. */
export function personHtml(id, fallback = '') {
  const key = String(id || '');
  if (!key) return escapeHtml(fallback);
  const name = nameOf(key, fallback);
  const slot = isSlackId(key) ? ` data-person="${escapeHtml(key)}"` : '';
  const title = slot || name !== key ? ` title="${escapeHtml(key)}"` : '';
  return `<span${slot}${title}>${escapeHtml(name)}</span>`;
}

/** An avatar with the name, and the note after it, as its title; group draws the Slack-group mark instead of initials. */
export function faceHtml(name, { id = '', note = '', group = false, small = false } = {}) {
  const label = id ? nameOf(id, name) : name || '';
  const person = !group && isSlackId(id);
  const named = !!label && !(person && label === id);
  const avatar = group ? '<span class="user-avatar muted">#</span>' : avatarHtml(named ? label : '', !named);
  const slot = person ? ` data-person="${escapeHtml(id)}"${note ? ` data-note="${escapeHtml(note)}"` : ''}` : '';
  return avatar.replace('class="user-avatar', `title="${escapeHtml([label, note].filter(Boolean).join(' · '))}"${slot} class="user-avatar${small ? ' sm' : ''}`);
}

/** Avatars of people, overlapping, with the ones past max counted. Each is {id, name, note, group}. */
export function stackHtml(people, { max = 5, small = true } = {}) {
  const shown = people.slice(0, max);
  const rest = people.slice(max);
  return `<span class="avatar-stack">${shown.map(p => faceHtml(p.name, { id: p.id, note: p.note, group: p.group, small })).join('')}${
    rest.length ? `<span class="user-avatar muted${small ? ' sm' : ''}" title="${escapeHtml(rest.map(p => nameOf(p.id, p.name)).join(', '))}">+${rest.length}</span>` : ''}</span>`;
}

/** A policy subject as people read it: a Slack user or group by name, anything else as written. */
export function subjectName(subject) {
  const id = subjectId(subject);
  return id ? nameOf(id) : String(subject || '');
}

/** Policy subjects as chips, Slack users and groups by name. */
export function subjectChipsHtml(subjects) {
  return (subjects || []).map(s => {
    const id = subjectId(s);
    return id ? `<span class="tool-chip person">${personHtml(id)}</span>` : `<code class="tool-chip">${escapeHtml(s)}</code>`;
  }).join('');
}
