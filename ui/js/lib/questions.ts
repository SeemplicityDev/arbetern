import * as api from '../api.js';
import { to } from '../api.js';
import { millisOf } from '../format.js';

const POLL_MS = 30000;
const AFTER_END_MS = 1000;

/** A write that waits for the person's answer, with the session that asks it. */
export interface Question {
  id: string;
  session: string;
  /** The session's title; '' when the person may not open the session. */
  sessionTitle: string;
  tool: string;
  summary: string;
  askedAt: string;
  answerBy: string;
}

let asked: Question[] = [];
const listeners = new Set<() => void>();
let timer = 0;
let endTimer = 0;

const tell = () => listeners.forEach(listener => listener());

async function read() {
  const r = await api.settle(api.get('/api/me/confirmations'));
  if (r.error) return asked;
  return (r.data.confirmations || []).map(c => ({
    id: c.id, session: c.session, sessionTitle: c.session_kind ? c.session_title || 'Untitled session' : '',
    tool: c.tool || '', summary: c.summary || '', askedAt: c.asked_at, answerBy: c.answer_by,
  }));
}

// The server stops listing a question when its time ends, so the list is read again just after the next one does.
// One already past its time here is left to the regular read: this computer's clock may run ahead of the server's.
function watchEnd() {
  clearTimeout(endTimer);
  const now = Date.now();
  const next = Math.min(...asked.map(q => millisOf(q.answerBy)).filter(end => end > now));
  if (Number.isFinite(next)) endTimer = setTimeout(() => refresh().catch(() => {}), next - now + AFTER_END_MS);
}

/** Reads again which writes wait for the person's answer. */
export async function refresh() {
  const next = await read();
  const changed = next.length !== asked.length || next.some((q, i) => q.id !== asked[i]?.id);
  asked = next;
  watchEnd();
  if (changed) tell();
  return asked;
}

/** The writes that wait for the person's answer, the oldest first. */
export const list = () => asked;

/** Hears when the questions change; returns the function that stops it. */
export function onChange(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** Approves or denies a write, and says how the write was settled: an answer that came too late settles nothing. */
export async function answer(question: { session: string; id: string }, approve: boolean) {
  const settled = await api.post(to('/api/sessions/{id}/confirmations/{confirmation}', { id: question.session, confirmation: question.id }), { approve });
  asked = asked.filter(q => q.id !== question.id);
  watchEnd();
  tell();
  return settled.state;
}

/** What to tell the person after their answer, from how the write was settled. */
export function settledText(settled: string, approve: boolean) {
  if (settled === 'approved') return approve ? 'Approved. arbetern goes ahead with it.' : 'This write was already approved, so arbetern goes ahead with it.';
  if (settled === 'denied') return approve ? 'This write was already denied, so arbetern carries on without it.' : 'Denied. arbetern carries on without it.';
  return 'The time to answer had run out, so arbetern went on without this write.';
}

/** Keeps the questions current while the console is open. */
export function start() {
  const tick = async () => {
    if (document.visibilityState === 'visible') await refresh().catch(() => {});
    timer = setTimeout(tick, POLL_MS);
  };
  clearTimeout(timer);
  tick();
}
