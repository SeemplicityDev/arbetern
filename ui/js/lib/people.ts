import * as api from '../api.js';
import { to } from '../api.js';
import { SERVICE_PREFIX } from './policy.js';

const SLACK_ID_RE = /^[UWS][A-Z0-9]{2,23}$/;
const SUBJECT_RE = /^(?:user|group):([UWS][A-Z0-9]{2,23})$/;
const BATCH = 100;
const BATCH_WAIT_MS = 20;
const MAX_NAMES = 2000;

type Principal = string | null | undefined;

const names = new Map<string, string>();
const queued = new Set<string>();
const asking = new Map<string, Promise<void>>();
const listeners = new Set<(ids: string[]) => void>();
let timer = 0;

export const isPersonId = (id: string) => SLACK_ID_RE.test(id);

/** The Slack user or group id a policy subject names, or '' for any other subject. */
export const subjectId = (subject: unknown) => (SUBJECT_RE.exec(String(subject || '')) || [])[1] || '';

function remember(id: string, name: string) {
  names.delete(id);
  names.set(id, name);
  const oldest = names.keys().next().value;
  if (names.size > MAX_NAMES && oldest !== undefined) names.delete(oldest);
}

function ask(ids: string[]) {
  const done: Promise<void> = api.get(to('/api/directory/names', { ids: ids.join(',') })).then(out => {
    const got = (out && out.names) || {};
    const named = ids.filter(id => got[id]);
    named.forEach(id => remember(id, got[id] ?? ''));
    if (named.length) listeners.forEach(listener => listener(named));
  }, () => {}).finally(() => ids.forEach(id => { if (asking.get(id) === done) asking.delete(id) }));
  ids.forEach(id => asking.set(id, done));
}

function flush() {
  clearTimeout(timer);
  timer = 0;
  const ids = [...queued].sort();
  queued.clear();
  for (let i = 0; i < ids.length; i += BATCH) ask(ids.slice(i, i + BATCH));
}

function want(id: string) {
  if (!isPersonId(id) || names.has(id) || asking.has(id)) return;
  queued.add(id);
  if (!timer) timer = setTimeout(flush, BATCH_WAIT_MS);
}

/** Hears the ids the directory has just named; returns the function that stops it. */
export function onNames(listener: (ids: string[]) => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** Asks the directory for the ids not named yet; resolves to whether it named any of them. */
export function loadNames(ids: Iterable<string>) {
  const unnamed = [...new Set(ids)].filter(id => isPersonId(id) && !names.has(id));
  unnamed.forEach(want);
  if (queued.size) flush();
  return Promise.all(unnamed.map(id => asking.get(id)).filter(Boolean)).then(() => unnamed.some(id => names.has(id)));
}

/** Whether the console can show this principal by a name and not by its id. */
export function hasName(id: Principal, fallback = '') {
  const key = String(id || '');
  return !isPersonId(key) || names.has(key) || (!!fallback && fallback !== id);
}

/** How the console names a principal; a person the directory has not named yet is "Someone", never their id. */
export function nameOf(id: Principal, fallback = '') {
  const key = String(id || '');
  if (isPersonId(key)) {
    want(key);
    return names.get(key) || (fallback && fallback !== key ? fallback : 'Someone');
  }
  return fallback || (key.startsWith(SERVICE_PREFIX) ? key.slice(SERVICE_PREFIX.length) : key);
}

/** A policy subject as people read it: a Slack user or group by name, anything else as written. */
export function subjectName(subject: unknown) {
  const id = subjectId(subject);
  return id ? nameOf(id) : String(subject || '');
}
