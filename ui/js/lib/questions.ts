import * as api from '../api.js';
import { to } from '../api.js';
import type { SessionsSummary } from '../api.gen.js';
import { state } from '../state.js';
import { hasTime } from '../format.js';

const SESSIONS_ASKED = 6;
const POLL_OPEN_MS = 30000;
const POLL_IDLE_MS = 120000;
// How long the gateway waits for an answer before it goes on without the write (defaultConfirmWait in
// gateway/gateway.go). The API does not send it.
const ANSWER_WITHIN_MS = 10 * 60000;

/** A write that waits for the person's answer, with the session that asks it. */
export interface Question {
  id: string;
  session: string;
  sessionTitle: string;
  tool: string;
  summary: string;
  askedAt: string;
}

let asked: Question[] = [];
const listeners = new Set<() => void>();
let timer = 0;
let openSessions = 0;

const newest = (a: SessionsSummary, b: SessionsSummary) => String(b.created_at).localeCompare(String(a.created_at));
const tell = () => listeners.forEach(listener => listener());

async function read() {
  const r = await api.settle(api.get('/api/sessions'));
  const me = state.me;
  if (r.error || !me) return asked;
  const mine = [...(r.data.sessions || []).filter(s => s.opener === me.id), ...(r.data.shared || [])]
    .filter(s => s.state === 'live' || s.state === 'starting').sort(newest).slice(0, SESSIONS_ASKED);
  openSessions = mine.length;
  const lists = await Promise.all(mine.map(async s => {
    const c = await api.settle(api.get(to('/api/sessions/{id}/confirmations', s)));
    return ((c.data && c.data.confirmations) || []).filter(x => x.speaker === me.id)
      .map(x => ({ id: x.id, session: s.id, sessionTitle: s.title || 'Untitled session', tool: x.tool || '', summary: x.summary || '', askedAt: x.asked_at }));
  }));
  return lists.flat().sort((a, b) => String(a.askedAt).localeCompare(String(b.askedAt)));
}

/** Reads again which writes wait for the person's answer. */
export async function refresh() {
  const next = await read();
  const changed = next.length !== asked.length || next.some((q, i) => q.id !== asked[i]?.id);
  asked = next;
  if (changed) tell();
  return asked;
}

/** Until when a write asked about at askedAt can be answered, in milliseconds, or 0 when that is not known. */
export const deadlineOf = (askedAt: string) => (hasTime(askedAt) ? new Date(askedAt).getTime() + ANSWER_WITHIN_MS : 0);

/** The writes that wait for the person's answer, the oldest first. */
export const list = () => asked;

/** Hears when the questions change; returns the function that stops it. */
export function onChange(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** Approves or denies a write. */
export async function answer(question: { session: string; id: string }, approve: boolean) {
  await api.post(to('/api/sessions/{id}/confirmations/{confirmation}', { id: question.session, confirmation: question.id }), { approve });
  asked = asked.filter(q => q.id !== question.id);
  tell();
}

/** Keeps the questions current while the console is open: often while the person has open sessions, seldom otherwise. */
export function start() {
  const tick = async () => {
    if (document.visibilityState === 'visible') await refresh().catch(() => {});
    timer = setTimeout(tick, openSessions ? POLL_OPEN_MS : POLL_IDLE_MS);
  };
  clearTimeout(timer);
  tick();
}
