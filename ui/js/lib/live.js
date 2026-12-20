import { desktop } from './desktop.js';

const EVENTS = ['session', 'events', 'confirmations', 'presence', 'bye', 'ready', 'notice'];
const REOPEN = new Set(['lifetime', 'restart']);
const MAX_FAILURES = 4;
const FIRST_FRAME_MS = 6000;
const RETRY_MS = 500;

function topicOf(path) {
  const m = /^\/api\/sessions\/([^/]+)\/stream$/.exec(path);
  if (m) return 'session:' + decodeURIComponent(m[1]);
  return path === '/api/me/stream' ? 'me' : '';
}

function parsed(data) {
  if (typeof data !== 'string') return data;
  try { return JSON.parse(data); } catch (e) { return undefined; }
}

/**
 * Opens a live stream and hands each frame to onFrame as {event, id, data}. onStatus hears 'live' when frames flow,
 * 'retrying' while the connection is being re-established and 'polling' once the stream is given up for good.
 */
export function openStream(path, { after = 0, client = '', onFrame = () => {}, onStatus = () => {} } = {}) {
  const topic = desktop ? topicOf(path) : '';
  let last = Number.isFinite(Number(after)) ? Number(after) : 0;
  let closed = false;
  let status = '';
  let failures = 0;
  let everLive = false;
  let source = null;
  let unsubscribe = null;
  let retry = 0;
  let watchdog = 0;

  const report = next => {
    if (next === status) return;
    status = next;
    onStatus(next);
  };

  function drop() {
    clearTimeout(retry);
    clearTimeout(watchdog);
    if (source) { source.close(); source = null; }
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
  function failed(refused) {
    if (closed) return;
    drop();
    failures++;
    if ((refused && !everLive) || failures >= MAX_FAILURES) { giveUp(); return; }
    report('retrying');
    retry = setTimeout(connect, RETRY_MS * 2 ** (failures - 1));
  }

  function deliver(frame) {
    if (closed || !frame || !frame.event) return;
    const data = parsed(frame.data);
    if (data === undefined) return;
    // The app reconnects by itself and resumes after the last event; it only says whether the stream is down. Only a
    // frame with data proves the stream works, so a status leaves the first-frame watchdog running.
    if (topic && frame.event === 'status') {
      const next = data && data.status;
      if (next === 'live' || next === 'retrying') report(next);
      return;
    }
    clearTimeout(watchdog);
    failures = 0;
    everLive = true;
    report('live');
    const id = frame.id === '' || frame.id == null ? NaN : Number(frame.id);
    if (Number.isFinite(id)) last = id;
    if (frame.event === 'events' && data && Array.isArray(data.events)) {
      for (const e of data.events) if (e && e.seq > last) last = e.seq;
    }
    if (frame.event === 'bye') {
      if (REOPEN.has(data && data.reason)) {
        drop().then(connect);
        return;
      }
      closed = true;
      drop();
    }
    onFrame({ event: frame.event, id: frame.id, data });
  }

  function connect() {
    if (closed) return;
    watchdog = setTimeout(() => failed(true), FIRST_FRAME_MS);
    if (topic) {
      try {
        unsubscribe = desktop.subscribe(topic, last, deliver);
      } catch (e) {
        failed(true);
      }
      return;
    }
    const query = new URLSearchParams({ after: String(last) });
    if (client) query.set('client', client);
    const es = new EventSource(`${path}?${query}`);
    source = es;
    for (const name of EVENTS) {
      es.addEventListener(name, e => { if (source === es) deliver({ event: name, id: e.lastEventId, data: e.data }); });
    }
    es.onerror = () => { if (source === es) failed(es.readyState === EventSource.CLOSED); };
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
