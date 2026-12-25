import * as cache from './cache.js';
import type { Operations } from './api.gen.js';

type Method = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
type OperationKey = keyof Operations;

/** The paths the API serves for a method, as the server writes them: /api/sessions/{id}. */
export type PathOf<M extends Method> = OperationKey extends infer K ? (K extends `${M} ${infer P}` ? P : never) : never;
type AnyPath = PathOf<Method>;
type FixedPath<M extends Method> = Exclude<PathOf<M>, `${string}{${string}`>;

type Operation<M extends Method, P extends string> = `${M} ${P}` extends infer K extends OperationKey ? Operations[K] : never;

/** What the server answers an operation with. */
export type Answer<M extends Method, P extends string> = Operation<M, P> extends { answer: infer A } ? A : never;

// The server reads a body with encoding/json, which takes a missing field as its zero value: nothing in a body is required.
type Sent<T> = T extends readonly (infer Item)[] ? Sent<Item>[] : T extends object ? { [K in keyof T]?: Sent<T[K]> } : T;
type BodyArgs<M extends Method, P extends string> = Operation<M, P> extends { body: infer B } ? [body: Sent<B>] : [];

type PartName<N extends string> = N extends `${infer Name}...` ? Name : N;
type Parts<P extends string> = P extends `${string}{${infer N}}${infer Rest}` ? { [K in PartName<N>]: string } & Parts<Rest> : unknown;
type QueryIn<O> = O extends { query: infer Q } ? Q : never;
type QueryOf<P extends string> = QueryIn<{ [M in Method]: Operation<M, P> }[Method]>;
type ToArgs<P extends string> = P extends `${string}{${string}` ? [parts: Parts<P>, query?: QueryOf<P>] : [query?: QueryOf<P>];

declare const operationPath: unique symbol;

/** The address of an operation whose path names parts, with those filled in. It carries the path, so a call knows the answer's type. */
export type Url<P extends string = string> = string & { readonly [operationPath]: P };

/** An address a call takes: a path without named parts as it is written, or what to() made of one with them. */
export type Address<M extends Method, P extends string> = Url<P> | (P extends FixedPath<M> ? P : never);

type AnswerAt<U> = U extends Url<infer P> ? Answer<'GET', P> : U extends string ? Answer<'GET', U> : never;

/** One answer of several asked together: data, or the error that came instead. A kept answer older than its lifetime is stale. */
export type Settled<A> = { data: A; error?: undefined; stale?: boolean } | { error: ApiError; data?: undefined; stale?: undefined };

/** The address of the operation at path: its named parts filled in and escaped, then the query; an undefined query value is not sent. */
export function to<P extends AnyPath>(path: P, ...args: ToArgs<P>): Url<P> {
  const named = path.includes('{');
  const parts = (named ? args[0] : undefined) as Record<string, string> | undefined;
  const query = (named ? args[1] : args[0]) as Record<string, string | number | boolean | undefined> | undefined;
  let url = path.replace(/\{([^}]+?)(\.\.\.)?\}/g, (_, name: string) => encodeURIComponent(parts?.[name] ?? ''));
  const pairs = Object.entries(query ?? {}).filter(([, value]) => value !== undefined);
  if (pairs.length) url += '?' + new URLSearchParams(pairs.map(([name, value]) => [name, String(value)])).toString();
  return url as Url<P>;
}

/** An API failure: status is the HTTP status (0 when the server was not reached), message is the server's own words. */
export class ApiError extends Error {
  status: number;
  data: unknown;

  constructor(status: number, message: string, data?: unknown) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.data = data;
  }
}

type StatusKind = 'unauthorized' | 'forbidden';
type Sent304 = { notModified: true };
type SentOk = { notModified?: undefined; data: unknown; etag: string; bytes: number };

const listeners: Record<StatusKind, ((err: ApiError) => void)[]> = { unauthorized: [], forbidden: [] };
const sharedReads = new Map<string, Promise<unknown>>();

/** Registers a handler for "unauthorized" (401) or "forbidden" (403) answers from any call. */
export function onStatus(kind: StatusKind, fn: (err: ApiError) => void) { listeners[kind].push(fn); }

function parse(text: string): unknown {
  if (!text) return null;
  try { return JSON.parse(text); } catch { return undefined; }
}

const errorIn = (data: unknown) => (data && typeof data === 'object' && 'error' in data && typeof data.error === 'string' ? data.error : '');

function requestInit(method: string, body?: unknown, etag?: string, headers?: Record<string, string>) {
  const head: Record<string, string> = { Accept: 'application/json', ...headers };
  const init: RequestInit = { method, credentials: 'same-origin', cache: 'no-store', headers: head };
  if (body !== undefined) {
    head['Content-Type'] = 'application/json';
    init.body = typeof body === 'string' ? body : JSON.stringify(body);
  }
  if (etag) head['If-None-Match'] = etag;
  return init;
}

async function send(method: Method, url: string, body?: unknown, etag?: string): Promise<Sent304 | SentOk> {
  const marked = method === 'GET' && cache.justWritten(cache.keyOf(url));
  let res: Response;
  try {
    res = await fetch(url, requestInit(method, body, etag, marked ? { 'X-Arbetern-After-Write': '1' } : undefined));
  } catch {
    throw new ApiError(0, 'The server could not be reached.');
  }
  if (res.status === 304) return { notModified: true };
  const text = res.status === 204 ? '' : await res.text();
  if (!res.ok) {
    const data = parse(text);
    const message = errorIn(data) || (data === undefined && text.trim().slice(0, 600)) || `The server answered ${res.status}.`;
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

function revalidate(key: string, e: cache.Entry) {
  const gen = e.gen;
  const flight: Promise<unknown> = send('GET', key, undefined, e.data === undefined ? '' : e.etag).then(res => {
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

function sharedRead(key: string) {
  let p = sharedReads.get(key);
  if (!p) {
    p = send('GET', key).then(res => (res.notModified ? undefined : res.data)).finally(() => sharedReads.delete(key));
    sharedReads.set(key, p);
  }
  return p;
}

function read(url: string, force: boolean): Promise<unknown> {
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

function kept(url: string) {
  const key = cache.keyOf(url);
  const fresh = cache.freshFor(key);
  const e = fresh === null ? undefined : cache.answers.peek(key);
  if (fresh === null || !e || e.data === undefined || e.invalid || Date.now() - e.at > cache.SHOW_STALE_MS) return null;
  return { data: e.data, fresh: Date.now() - e.at < fresh };
}

/** JSON this server sent, taken for the type A the server declares for it; nothing checks it at run time. */
export const fromServer = <A>(data: unknown) => data as A;

/** GET through the console cache: a fresh answer comes from memory, an older one is asked for again with If-None-Match; revalidate always asks. */
export function get<P extends PathOf<'GET'>>(url: Address<'GET', P>, { revalidate: force = false } = {}): Promise<Answer<'GET', P>> {
  return read(url, force).then(fromServer<Answer<'GET', P>>);
}

/** The kept answer for url as {data, fresh}, or null when there is none worth painting. Never asks the server. */
export function peek<P extends PathOf<'GET'>>(url: Address<'GET', P>): { data: Answer<'GET', P>; fresh: boolean } | null {
  const k = kept(url);
  return k && { data: fromServer<Answer<'GET', P>>(k.data), fresh: k.fresh };
}

/** Stale-while-revalidate for one URL or a list: show gets the kept answers at once when every one is kept, then the server's unless nothing changed. */
export function swr<const U extends readonly Address<'GET', PathOf<'GET'>>[]>(urls: U, show: (results: { -readonly [I in keyof U]: Settled<AnswerAt<U[I]>> }) => void, options?: { revalidate?: boolean }): Promise<void>;
export function swr<P extends PathOf<'GET'>>(url: Address<'GET', P>, show: (result: Settled<Answer<'GET', P>>) => void, options?: { revalidate?: boolean }): Promise<void>;
export async function swr(urls: string | readonly string[], show: (results: never) => void, { revalidate = false } = {}) {
  const many = typeof urls !== 'string';
  const list = many ? urls : [urls];
  const deliver = (results: Settled<unknown>[]) => show((many ? results : results[0]) as never);
  const shown = list.map(kept);
  if (shown.every(k => k !== null)) {
    deliver(shown.map(k => ({ data: k.data, stale: !k.fresh })));
    if (!revalidate && shown.every(k => k.fresh)) return;
  }
  const results = await Promise.all(list.map(u => settle(read(u, revalidate))));
  if (shown.every((k, i) => k !== null && results[i]?.data === k.data)) return;
  deliver(results);
}

async function write(method: Method, url: string, body?: unknown) {
  try {
    const res = await send(method, url, body);
    return res.notModified ? undefined : res.data;
  } finally {
    cache.staleAfterWrite(cache.keyOf(url));
  }
}

export const post = <P extends PathOf<'POST'>>(url: Address<'POST', P>, ...body: BodyArgs<'POST', P>) => write('POST', url, body[0]).then(fromServer<Answer<'POST', P>>);
export const put = <P extends PathOf<'PUT'>>(url: Address<'PUT', P>, ...body: BodyArgs<'PUT', P>) => write('PUT', url, body[0]).then(fromServer<Answer<'PUT', P>>);
export const patch = <P extends PathOf<'PATCH'>>(url: Address<'PATCH', P>, ...body: BodyArgs<'PATCH', P>) => write('PATCH', url, body[0]).then(fromServer<Answer<'PATCH', P>>);
export const del = <P extends PathOf<'DELETE'>>(url: Address<'DELETE', P>) => write('DELETE', url).then(fromServer<Answer<'DELETE', P>>);

/** One request past the cache, answered raw and timed, for the API page; a write still makes kept answers stale. */
export async function call(method: string, url: string, body?: unknown, headers?: Record<string, string>) {
  const started = performance.now();
  const took = () => Math.round(performance.now() - started);
  try {
    const res = await fetch(url, requestInit(method, body, '', headers));
    const text = await res.text();
    return { status: res.status, statusText: res.statusText, type: res.headers.get('Content-Type') || '', text, ms: took() };
  } catch {
    return { status: 0, statusText: 'The server could not be reached.', type: '', text: '', ms: took() };
  } finally {
    if (method !== 'GET') cache.staleAfterWrite(cache.keyOf(url));
  }
}

/** Marks the kept answers of these collections (the segment after /api/) stale in every open console tab. */
export function invalidate(...collections: string[]) { cache.markStale(collections); }

const asApiError = (error: unknown) => (error instanceof ApiError ? error : new ApiError(0, error instanceof Error ? error.message : String(error)));

/** Resolves to {data} or {error} so a page can load several things and show each on its own. */
export function settle<A>(promise: Promise<A>): Promise<Settled<A>> {
  return promise.then(data => ({ data }), (error: unknown) => ({ error: asApiError(error) }));
}
