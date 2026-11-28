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
const cache = new Map();

/** Registers a handler for "unauthorized" (401) or "forbidden" (403) answers from any call. */
export function onStatus(kind, fn) { listeners[kind].push(fn); }

function parse(text) {
  if (!text) return null;
  try { return JSON.parse(text); } catch (e) { return undefined; }
}

async function request(method, url, body) {
  const init = { method, credentials: 'same-origin', headers: { Accept: 'application/json' } };
  if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = typeof body === 'string' ? body : JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(url, init);
  } catch (e) {
    throw new ApiError(0, 'The server could not be reached.');
  }
  const text = res.status === 204 ? '' : await res.text();
  if (!res.ok) {
    const data = parse(text);
    const message = (data && typeof data.error === 'string' && data.error) || (data === undefined && text.trim().slice(0, 600)) || `The server answered ${res.status}.`;
    const err = new ApiError(res.status, message, data);
    if (res.status === 401) listeners.unauthorized.forEach(fn => fn(err));
    if (res.status === 403) listeners.forbidden.forEach(fn => fn(err));
    throw err;
  }
  const data = parse(text);
  if (data === undefined) throw new ApiError(res.status, 'The server answered with something that is not JSON.');
  return data;
}

export const get = url => request('GET', url);
export const post = (url, body) => request('POST', url, body);
export const put = (url, body) => request('PUT', url, body);
export const patch = (url, body) => request('PATCH', url, body);
export const del = url => request('DELETE', url);

/** GET that reuses an answer younger than maxAgeMs; concurrent callers share one request. */
export function cached(url, maxAgeMs = 5000) {
  const hit = cache.get(url);
  if (hit && Date.now() - hit.at < maxAgeMs) return hit.promise;
  const entry = { at: Date.now(), promise: get(url) };
  entry.promise.catch(() => { if (cache.get(url) === entry) cache.delete(url); });
  cache.set(url, entry);
  return entry.promise;
}

/** Forgets cached answers whose URL starts with prefix. */
export function invalidate(prefix) {
  for (const key of [...cache.keys()]) if (key.startsWith(prefix)) cache.delete(key);
}

/** Resolves to {data} or {error} so a page can load several things and show each on its own. */
export function settle(promise) {
  return promise.then(data => ({ data }), error => ({ error }));
}
