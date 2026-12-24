import * as cache from './cache.js';

/** An API failure: status is the HTTP status (0 when the server was not reached), message is the server's own words. */
export class ApiError extends Error {
  constructor(status, message, data) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.data = data;
  }
}

const listeners = { unauthorized: [], forbidden: [] };
const sharedReads = new Map();

/** Registers a handler for "unauthorized" (401) or "forbidden" (403) answers from any call. */
export function onStatus(kind, fn) { listeners[kind].push(fn); }

function parse(text) {
  if (!text) return null;
  try { return JSON.parse(text); } catch (e) { return undefined; }
}

function requestInit(method, body, etag, headers) {
  const init = { method, credentials: 'same-origin', cache: 'no-store', headers: { Accept: 'application/json', ...headers } };
  if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = typeof body === 'string' ? body : JSON.stringify(body);
  }
  if (etag) init.headers['If-None-Match'] = etag;
  return init;
}

async function send(method, url, body, etag) {
  const marked = method === 'GET' && cache.justWritten(cache.keyOf(url));
  let res;
  try {
    res = await fetch(url, requestInit(method, body, etag, marked ? { 'X-Arbetern-After-Write': '1' } : undefined));
  } catch (e) {
    throw new ApiError(0, 'The server could not be reached.');
  }
  if (res.status === 304) return { notModified: true };
  const text = res.status === 204 ? '' : await res.text();
  if (!res.ok) {
    const data = parse(text);
    const message = (data && typeof data.error === 'string' && data.error) || (data === undefined && text.trim().slice(0, 600)) || `The server answered ${res.status}.`;
    const err = new ApiError(res.status, message, data);
    if (res.status === 401) {
      cache.clear();
      listeners.unauthorized.forEach(fn => fn(err));
    }
    if (res.status === 403) listeners.forbidden.forEach(fn => fn(err));
    throw err;
  }
  const data = parse(text);
  if (data === undefined) throw new ApiError(res.status, 'The server answered with something that is not JSON.');
  return { data, etag: res.headers.get('ETag') || '', bytes: text.length };
}

function revalidate(key, e) {
  const gen = e.gen;
  const flight = send('GET', key, undefined, e.data === undefined ? '' : e.etag).then(res => {
    const current = e.gen === gen;
    if (res.notModified) {
      if (current) { e.at = Date.now(); e.invalid = false; }
      return e.data;
    }
    if (current && cache.answers.peek(key) === e) {
      if (res.bytes > cache.MAX_ENTRY_BYTES) {
        cache.answers.delete(key);
      } else {
        Object.assign(e, { data: res.data, etag: res.etag, at: Date.now(), invalid: false });
        cache.answers.set(key, e, res.bytes);
      }
    }
    return res.data;
  }).finally(() => { if (e.flight === flight) e.flight = null; });
  e.flight = flight;
  return flight;
}

function sharedRead(key) {
  let p = sharedReads.get(key);
  if (!p) {
    p = send('GET', key).then(res => res.data).finally(() => sharedReads.delete(key));
    sharedReads.set(key, p);
  }
  return p;
}

/**
 * GET through the console cache: an answer younger than its path's lifetime comes from memory, an older one is asked
 * for again with If-None-Match, and callers asking at the same time share one request. revalidate always asks.
 */
export function get(url, { revalidate: force = false } = {}) {
  const key = cache.keyOf(url);
  const fresh = cache.freshFor(key);
  if (fresh === null) return sharedRead(key);
  let e = cache.answers.get(key);
  if (e && !force && e.data !== undefined && Date.now() - e.at < fresh) return Promise.resolve(e.data);
  if (e && e.flight) return e.flight;
  if (!e) {
    e = cache.newEntry();
    cache.answers.set(key, e);
  }
  return revalidate(key, e);
}

/** The kept answer for url as {data, fresh}, or null when there is none worth painting. Never asks the server. */
export function peek(url) {
  const key = cache.keyOf(url);
  const fresh = cache.freshFor(key);
  const e = fresh === null ? undefined : cache.answers.peek(key);
  if (!e || e.data === undefined || e.invalid || Date.now() - e.at > cache.SHOW_STALE_MS) return null;
  return { data: e.data, fresh: Date.now() - e.at < fresh };
}

/**
 * Stale-while-revalidate for one URL or a list of them: show gets the kept answers at once when every one is kept,
 * then the server's unless nothing changed. Kept answers that are all fresh are not asked for again unless revalidate
 * is set. Each answer is {data} or {error}; kept ones also carry stale.
 */
export async function swr(urls, show, { revalidate = false } = {}) {
  const many = Array.isArray(urls);
  const list = many ? urls : [urls];
  const deliver = results => show(many ? results : results[0]);
  const kept = list.map(peek);
  const shown = kept.every(Boolean);
  if (shown) {
    deliver(kept.map(k => ({ data: k.data, stale: !k.fresh })));
    if (!revalidate && kept.every(k => k.fresh)) return;
  }
  const results = await Promise.all(list.map(u => settle(get(u, { revalidate }))));
  if (shown && results.every((r, i) => r.data === kept[i].data)) return;
  deliver(results);
}

async function write(method, url, body) {
  try {
    return (await send(method, url, body)).data;
  } finally {
    cache.staleAfterWrite(cache.keyOf(url));
  }
}

export const post = (url, body) => write('POST', url, body);
export const put = (url, body) => write('PUT', url, body);
export const patch = (url, body) => write('PATCH', url, body);
export const del = url => write('DELETE', url);

/** One request past the cache, answered raw and timed, for the API page; a write still makes kept answers stale. */
export async function call(method, url, body, headers) {
  const started = performance.now();
  const took = () => Math.round(performance.now() - started);
  try {
    const res = await fetch(url, requestInit(method, body, '', headers));
    const text = await res.text();
    return { status: res.status, statusText: res.statusText, type: res.headers.get('Content-Type') || '', text, ms: took() };
  } catch (e) {
    return { status: 0, statusText: 'The server could not be reached.', type: '', text: '', ms: took() };
  } finally {
    if (method !== 'GET') cache.staleAfterWrite(cache.keyOf(url));
  }
}

/** Marks the kept answers of these collections (the segment after /api/) stale in every open console tab. */
export function invalidate(...collections) { cache.markStale(collections); }

/** Resolves to {data} or {error} so a page can load several things and show each on its own. */
export function settle(promise) {
  return promise.then(data => ({ data }), error => ({ error }));
}
