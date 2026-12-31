/** Everything the console keeps of API answers; api.ts is its only user, and pages never name a lifetime. */

const S = 1000;
const M = 60 * S;

/** How long a kept answer may still be painted at once while the server is asked again. */
export const SHOW_STALE_MS = 15 * M;
/** Answers larger than this are passed through and not kept. */
export const MAX_ENTRY_BYTES = 2 << 20;
// The server's replicas take over each other's writes every 30 seconds; until then only a marked read is sure to see them.
const SETTLE_MS = 45 * S;

/** A map bounded by entry count and total weight that evicts its least recently used entries first. */
export class LruCache<K, V> {
  maxEntries: number;
  maxWeight: number;
  weight: number;
  slots: Map<K, { value: V; weight: number }>;

  constructor({ maxEntries = Infinity, maxWeight = Infinity }: { maxEntries?: number; maxWeight?: number } = {}) {
    this.maxEntries = maxEntries;
    this.maxWeight = maxWeight;
    this.weight = 0;
    this.slots = new Map();
  }

  get size() { return this.slots.size }

  /** The value for key, which becomes the most recently used. */
  get(key: K) {
    const slot = this.slots.get(key);
    if (!slot) return undefined;
    this.slots.delete(key);
    this.slots.set(key, slot);
    return slot.value;
  }

  /** The value for key, leaving its recency alone. */
  peek(key: K) {
    const slot = this.slots.get(key);
    return slot ? slot.value : undefined;
  }

  set(key: K, value: V, weight = 0) {
    this.delete(key);
    this.slots.set(key, { value, weight });
    this.weight += weight;
    for (const old of this.slots.keys()) {
      if (this.slots.size <= this.maxEntries && this.weight <= this.maxWeight) break;
      if (old !== key) this.delete(old);
    }
  }

  delete(key: K) {
    const slot = this.slots.get(key);
    if (!slot) return false;
    this.weight -= slot.weight;
    this.slots.delete(key);
    return true;
  }

  clear() {
    this.slots.clear();
    this.weight = 0;
  }

  *[Symbol.iterator](): Generator<[K, V]> {
    for (const [key, slot] of this.slots) yield [key, slot.value];
  }
}

const todayUtc = () => new Date().toISOString().slice(0, 10);

const byDay = (today: number, past: number) => (url: URL) => {
  const day = url.searchParams.get('day') || '';
  return day && day < todayUtc() ? past : today;
};

// How long an answer is served from memory before the server is asked again; first match wins and a path not listed
// is never kept. Each lifetime stays below the interval of every page that polls the path, so a poll always asks.
const FRESH_FOR: [RegExp, number | ((url: URL) => number)][] = [
  [/^\/api\/(settings|instructions|openapi\.json|models)$/, 10 * M],
  [/^\/api\/changes$/, 5 * M],
  [/^\/api\/pulls\/summary$/, 4 * M],
  [/^\/api\/(integrations|me|me\/context|access\/catalog|directory\/names)$/, M],
  [/^\/api\/context(\/requests|\/(channels|people)\/[^/]+)?$/, M],
  [/^\/api\/(backend|backend\/objects|backend\/vectors)$/, 30 * S],
  [/^\/api\/(skills|mcp|pulls|tickets|desktop\/devices)$/, 20 * S],
  [/^\/api\/directory$/, 30 * S],
  [/^\/api\/(billing|metrics)\/summary$/, 15 * S],
  [/^\/api\/(workflows|dashboards|projects)$/, 10 * S],
  [/^\/api\/backend\/object$/, 10 * S],
  [/^\/api\/(workflows|dashboards|projects|skills)\/_gitops$/, 2 * S],
  [/^\/api\/(projects|skills)\/[^/]+$/, 5 * S],
  [/^\/api\/backend\/totals$/, S],
  [/^\/api\/(workflows|dashboards)\/[^/]+\/[^/]+$/, 2 * S],
  [/^\/api\/(subscriptions|gateway)(\/people)?$/, 2 * S],
  // A list of a UTC day that has ended no longer changes.
  [/^\/api\/sessions$/, byDay(5 * S, 10 * M)],
  [/^\/api\/access\/audit$/, byDay(15 * S, 10 * M)],
  [/^\/api\/(sessions\/[^/]+|access\/policy|access\/keys)$/, 0],
];

// What a write to one collection can change in another: a run opens a session, a connector is a policy integration,
// and the policy decides whose sessions a person sees.
const ALSO_STALE: Record<string, string[]> = {
  workflows: ['sessions'],
  dashboards: ['sessions'],
  projects: ['sessions'],
  mcp: ['access'],
  access: ['sessions', 'me'],
};

const PRESENCE = /^\/api\/sessions\/[^/]+\/presence$/;

/** One kept answer. Answers are shared by every caller and must be treated as read-only. */
export interface Entry {
  /** What the server answered; undefined until it has. */
  data: unknown;
  etag: string;
  /** When the server last confirmed data; 0 once stale. */
  at: number;
  invalid: boolean;
  /** Counts invalidations, so a request sent before one cannot store what it brings back. */
  gen: number;
  flight: Promise<unknown> | null;
}

export const answers = new LruCache<string, Entry>({ maxEntries: 200, maxWeight: 12 << 20 });

export const newEntry = (): Entry => ({ data: undefined, etag: '', at: 0, invalid: false, gen: 0, flight: null });

/** The key a URL is kept under: its path and query as sent. */
export function keyOf(url: string) {
  const u = new URL(url, location.origin);
  return u.pathname + u.search;
}

/** How long the answer for key is served without asking the server, or null when it is never kept. */
export function freshFor(key: string) {
  const url = new URL(key, location.origin);
  for (const [re, ms] of FRESH_FOR) {
    if (re.test(url.pathname)) return typeof ms === 'function' ? ms(url) : ms;
  }
  return null;
}

export function collectionOf(key: string) {
  return /^\/api\/([^/?]+)/.exec(key)?.[1] ?? '';
}

const writtenAt = new Map<string, number>();

/** Whether key belongs to a collection written moments ago, here or in another tab. */
export const justWritten = (key: string) => Date.now() - (writtenAt.get(collectionOf(key)) || 0) < SETTLE_MS;

let channel: BroadcastChannel | null = null;
try {
  channel = new BroadcastChannel('arbetern-api-cache');
  channel.onmessage = e => { if (e.data && Array.isArray(e.data.stale)) markStale(e.data.stale, false) };
} catch { /* without it, other tabs catch up when their copies expire */ }

/** Marks every kept answer of these collections stale, here and, when share is set, in the console's other tabs. */
export function markStale(collections: Iterable<string>, share = true) {
  const names = new Set(collections);
  for (const name of names) writtenAt.set(name, Date.now());
  for (const [key, e] of answers) {
    if (!names.has(collectionOf(key))) continue;
    e.at = 0;
    e.invalid = true;
    e.gen++;
    e.flight = null;
  }
  if (share && channel) {
    try { channel.postMessage({ stale: [...names] }) } catch { /* the tab is closing */ }
  }
}

/** Marks stale what a write to key can change; saying who is present changes nothing that is kept. */
export function staleAfterWrite(key: string) {
  if (PRESENCE.test(key)) return;
  const name = collectionOf(key);
  if (name) markStale([name, ...(ALSO_STALE[name] || [])]);
}

export function clear() {
  answers.clear();
}
