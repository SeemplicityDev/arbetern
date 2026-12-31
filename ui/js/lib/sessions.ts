import * as api from '../api.js';
import type { SessionsKind } from '../api.gen.js';
import { isRecord, keysOf, own } from '../data.js';
import { sessionPath, errorText } from '../format.js';

const PROMPTS_KEY = 'arbetern-console-prompts';
const PROMPTS_KEPT = 50;
const KINDS: Record<SessionsKind, string> = { thread: 'Slack thread', console: 'Console', workflow: 'Workflow run', dashboard: 'Dashboard render', project: 'Project task' };
const REASONS: Record<string, string> = {
  stopped: 'Stopped by a person', idle: 'Closed after being idle', lifetime: 'Reached its maximum lifetime', max_tokens: 'Reached its token limit', no_room: 'Had no room to work in', completed: 'Completed', error: 'Ended with an error',
  'interrupted:not_started': 'Its pod never started', 'interrupted:pod_lost': 'Its pod was lost', 'interrupted:terminated': 'Its pod was terminated',
};

/** The kinds of session, in the order a filter lists them. */
export const SESSION_KINDS = keysOf(KINDS);

/** What a kind of session is called. */
export const kindName = (kind: string | undefined) => own(KINDS, kind) || kind || 'Session';

/** Why a session ended, as the start of a sentence; within says it inside one. */
export function endReason(reason: string | undefined, within = false) {
  const text = own(REASONS, reason);
  if (!text) return reason || '';
  return within ? text.charAt(0).toLowerCase() + text.slice(1) : text;
}

function stored() {
  const kept: unknown = JSON.parse(sessionStorage.getItem(PROMPTS_KEY) || '{}');
  const all: Record<string, string> = {};
  if (isRecord(kept)) for (const [key, text] of Object.entries(kept)) if (typeof text === 'string') all[key] = text;
  return all;
}

/** Keeps what was asked in this browser, by the key the server gave the request. */
export function rememberPrompt(key: string, text: string) {
  try {
    const all = stored();
    all[key] = text;
    const keys = Object.keys(all);
    for (const k of keys.slice(0, Math.max(0, keys.length - PROMPTS_KEPT))) delete all[k];
    sessionStorage.setItem(PROMPTS_KEY, JSON.stringify(all));
  } catch { /* storage is optional */ }
}

/** The requests this browser remembers, as key and text. */
export function rememberedPrompts() {
  try { return stored() } catch { return {} }
}

/** Starts a session with what was typed and resolves to its address. */
export async function startSession(text: string, model = '') {
  const out = await api.post('/api/sessions', model ? { text, model } : { text });
  api.invalidate('sessions');
  if (out && out.prompt) rememberPrompt(out.prompt, text);
  const path = out && sessionPath(out.session);
  if (!path) throw new Error('The session was started, but the server did not say which one. It is on the Sessions page.');
  return path;
}

/** Why a session or a request did not start, with the lack of capacity named. */
export const startError = (err: unknown) => (err instanceof api.ApiError && err.status === 429 ? `No capacity right now. ${errorText(err)}` : errorText(err));
