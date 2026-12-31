import type { Answer, PathOf } from '../js/api.js';
import type { Frame } from '../js/lib/live.js';

/** What a made-up answer is asked with: the named parts of its path, and the query. */
export interface Ask {
  parts: Record<string, string>;
  query: URLSearchParams;
}

/** A made-up answer: any part of what the server sends. A field the API no longer has is an error here; one it gained is not. */
export type Made<T> = T extends readonly (infer Item)[] ? Made<Item>[] : T extends object ? { [K in keyof T]?: Made<T[K]> } : T;

/** Made-up answers to the API's reads, by the path as the server writes it: /api/sessions/{id}. One that answers undefined has no such thing. */
export type Reads = { [P in PathOf<'GET'>]?: (ask: Ask) => Made<Answer<'GET', P>> | undefined };

/** The frames a made-up live stream sends when it is opened, by the path of the stream. */
export type Streams = Record<string, (ask: Ask) => { event: Frame['event']; data: unknown; id?: string }[]>;

interface Area {
  reads: Reads;
  streams?: Streams;
}

const account = () => import('./samples/account.js');
const activity = () => import('./samples/activity.js');
const automation = () => import('./samples/automation.js');
const setup = () => import('./samples/setup.js');
const usage = () => import('./samples/usage.js');

// The start of a path names the file that answers it, so a page loads only the answers it asks for. The first match wins.
const AREAS: [start: string, load: () => Promise<Area>][] = [
  ['/api/me', account],
  ['/api/settings', account],
  ['/api/models', account],
  ['/api/desktop', account],
  ['/api/subscriptions', () => import('./samples/subscriptions.js')],
  ['/api/gateway', () => import('./samples/gateway.js')],
  ['/api/directory', account],
  ['/api/sessions', () => import('./samples/sessions.js')],
  ['/api/pulls/summary', usage],
  ['/api/pulls', activity],
  ['/api/tickets', activity],
  ['/api/changes', activity],
  ['/api/workflows', automation],
  ['/api/projects', automation],
  ['/api/dashboards', automation],
  ['/api/skills', setup],
  ['/api/instructions', setup],
  ['/api/integrations', setup],
  ['/api/mcp', setup],
  ['/api/context', () => import('./samples/context.js')],
  ['/api/billing', usage],
  ['/api/metrics', usage],
  ['/api/access', () => import('./samples/access.js')],
  ['/api/backend', () => import('./samples/state.js')],
  ['/api/openapi.json', () => import('./samples/api-doc.js')],
];

const STORES_NOTHING = 'This is the design guide. Its examples store nothing.';
const NOT_HERE = 'The examples have nothing at this address.';

const patternOf = (path: string) => new RegExp('^' + path.replace(/\{(\w+)\.\.\.\}/g, '(?<$1>.+)').replace(/\{(\w+)\}/g, '(?<$1>[^/]+)') + '$');

// A path written out comes before one with named parts, so /api/workflows/_gitops is not taken for a workflow.
function find<T>(table: Record<string, T> | undefined, path: string): { value: T; parts: Record<string, string> } | null {
  const paths = Object.keys(table ?? {}).sort((a, b) => a.split('{').length - b.split('{').length);
  for (const key of paths) {
    const found = patternOf(key).exec(path);
    const value = table?.[key];
    if (found && value !== undefined) {
      return { value, parts: Object.fromEntries(Object.entries(found.groups ?? {}).map(([name, part]) => [name, decodeURIComponent(part)])) };
    }
  }
  return null;
}

async function areaOf(path: string) {
  const area = AREAS.find(([start]) => path === start || path.startsWith(start + '/'));
  return area ? area[1]() : null;
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function answer(method: string, url: URL) {
  if (method !== 'GET') return json(405, { error: STORES_NOTHING });
  const area = await areaOf(url.pathname);
  const read = find<(ask: Ask) => unknown>(area?.reads, url.pathname);
  const data = read?.value({ parts: read.parts, query: url.searchParams });
  return data === undefined ? json(404, { error: NOT_HERE }) : json(200, data);
}

class SampleStream extends EventTarget {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 2;

  readyState = SampleStream.OPEN;
  onerror: ((event: Event) => void) | null = null;

  constructor(address: string) {
    super();
    this.#play(new URL(address, location.origin));
  }

  async #play(url: URL) {
    const area = await areaOf(url.pathname).catch(() => null);
    const stream = find(area?.streams, url.pathname);
    if (this.readyState === SampleStream.CLOSED) return;
    if (!stream) {
      this.readyState = SampleStream.CLOSED;
      if (this.onerror) this.onerror(new Event('error'));
      return;
    }
    for (const frame of stream.value({ parts: stream.parts, query: url.searchParams })) {
      this.dispatchEvent(new MessageEvent(frame.event, { data: JSON.stringify(frame.data), lastEventId: frame.id ?? '' }));
    }
  }

  close() {
    this.readyState = SampleStream.CLOSED;
  }
}

/** From here on, this page's requests to the API are answered with made-up answers, and none of them reaches a server. */
export function startSampleApi() {
  const passOn = window.fetch.bind(window);
  const sample = (input: RequestInfo | URL, init?: RequestInit) => {
    const request = input instanceof Request ? input : null;
    const url = new URL(request ? request.url : String(input), location.href);
    if (url.origin !== location.origin || !url.pathname.startsWith('/api/')) return passOn(input, init);
    return answer((init?.method ?? request?.method ?? 'GET').toUpperCase(), url);
  };
  Object.assign(window, { fetch: sample, EventSource: SampleStream });
}
