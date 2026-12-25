import * as api from '../api.js';
import type { Address } from '../api.js';
import type { InboxFrames, SessionFrames } from '../api.gen.js';
import { isRecord } from '../data.js';
import { desktop } from './desktop.js';
import type { BridgeFrame } from './desktop.js';

type Framed<F> = { [E in keyof F]: { event: E; id: BridgeFrame['id']; data: F[E] } }[keyof F];

/** One frame of a live stream: the name of its event, and what the server sends under that name. */
export type Frame = Framed<SessionFrames> | Framed<InboxFrames>;

export type StreamStatus = 'live' | 'retrying' | 'polling';

type StreamPath = '/api/sessions/{id}/stream' | '/api/me/stream';

const EVENTS: Frame['event'][] = ['session', 'events', 'confirmations', 'presence', 'bye', 'ready', 'notice'];
const REOPEN = new Set(['lifetime', 'restart']);
const MAX_FAILURES = 4;
const FIRST_FRAME_MS = 6000;
const RETRY_MS = 500;

function topicOf(path: string) {
  const m = /^\/api\/sessions\/([^/]+)\/stream$/.exec(path);
  if (m) return 'session:' + decodeURIComponent(m[1] ?? '');
  return path === '/api/me/stream' ? 'me' : '';
}

function parsed(data: unknown): unknown {
  if (typeof data !== 'string') return data;
  try { return JSON.parse(data) } catch { return undefined }
}

/** Opens a live stream and hands each frame to onFrame; onStatus hears live, retrying, or polling once the stream is given up for good. */
export function openStream(path: Address<'GET', StreamPath>, { after = 0, client = '', onFrame = () => {}, onStatus = () => {} }: { after?: number; client?: string; onFrame?: (frame: Frame) => void; onStatus?: (status: StreamStatus) => void } = {}) {
  const topic = desktop ? topicOf(path) : '';
  let last = Number.isFinite(Number(after)) ? Number(after) : 0;
  let closed = false;
  let status: StreamStatus | '' = '';
  let failures = 0;
  let everLive = false;
  let source: EventSource | null = null;
  let unsubscribe: (() => unknown) | null = null;
  let retry = 0;
  let watchdog = 0;

  const report = (next: StreamStatus) => {
    if (next === status) return;
    status = next;
    onStatus(next);
  };

  function drop() {
    clearTimeout(retry);
    clearTimeout(watchdog);
    if (source) { source.close(); source = null }
    const off = unsubscribe;
    unsubscribe = null;
    return off ? Promise.resolve().then(off).catch(() => {}) : Promise.resolve();
  }

  function giveUp() {
    if (closed) return;
    closed = true;
    drop();
    report('polling');
  }

  // refused: the server answered something that is not a stream, which another attempt will not change.
  function failed(refused: boolean) {
    if (closed) return;
    drop();
    failures++;
    if ((refused && !everLive) || failures >= MAX_FAILURES) { giveUp(); return }
    report('retrying');
    retry = setTimeout(connect, RETRY_MS * 2 ** (failures - 1));
  }

  function deliver(frame: BridgeFrame) {
    if (closed || !frame || !frame.event) return;
    const data = parsed(frame.data);
    if (data === undefined) return;
    // The app reconnects by itself and resumes after the last event; it only says whether the stream is down. Only a
    // frame with data proves the stream works, so a status leaves the first-frame watchdog running.
    if (topic && frame.event === 'status') {
      const next = isRecord(data) && data.status;
      if (next === 'live' || next === 'retrying') report(next);
      return;
    }
    clearTimeout(watchdog);
    failures = 0;
    everLive = true;
    report('live');
    const id = frame.id === '' || frame.id == null ? NaN : Number(frame.id);
    if (Number.isFinite(id)) last = id;
    const sent = api.fromServer<Frame>({ event: frame.event, id: frame.id, data });
    if (sent.event === 'events' && sent.data && Array.isArray(sent.data.events)) {
      for (const e of sent.data.events) if (e && e.seq > last) last = e.seq;
    }
    if (sent.event === 'bye') {
      if (REOPEN.has(sent.data && sent.data.reason)) {
        drop().then(connect);
        return;
      }
      closed = true;
      drop();
    }
    onFrame(sent);
  }

  function connect() {
    if (closed) return;
    watchdog = setTimeout(() => failed(true), FIRST_FRAME_MS);
    if (topic && desktop) {
      try {
        unsubscribe = desktop.subscribe(topic, last, deliver);
      } catch {
        failed(true);
      }
      return;
    }
    const query = new URLSearchParams({ after: String(last) });
    if (client) query.set('client', client);
    const es = new EventSource(`${path}?${query}`);
    source = es;
    for (const name of EVENTS) {
      es.addEventListener(name, e => { if (source === es) deliver({ event: name, id: e.lastEventId, data: e.data }) });
    }
    es.onerror = () => { if (source === es) failed(es.readyState === EventSource.CLOSED) };
  }

  if (!topic && typeof EventSource !== 'function') queueMicrotask(giveUp);
  else connect();

  return {
    close() {
      closed = true;
      drop();
    },
  };
}
