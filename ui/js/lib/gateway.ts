import * as api from '../api.js';
import type { McpgatewayConnection as Connection, SignInHeader } from '../api.gen.js';
import { own } from '../data.js';
import { fmtInt, millisOf } from '../format.js';
import { copyText } from './desktop.js';
import type { ReachCatalog } from './integrations.js';

/** How many days of calls the gateway keeps. */
export const DAYS = 30;

const IN_USE_MS = 5 * 60_000;

type Tally = Pick<Connection, 'calls' | 'failed' | 'refused'>;

/** Whether a client asked for something in the last few minutes, which is all that is known of a connection. */
export const inUse = (c: Connection) => Date.now() - millisOf(c.last_seen) < IN_USE_MS;

// What arbetern reads out of its own records, by the ids those calls are counted under.
const OWN: Readonly<Record<string, string>> = { arbetern: 'arbetern itself', context: 'What arbetern remembers', skills: 'Skills' };

/** What was read, by name: an integration, a connector or a part of arbetern itself. */
export const sourceName = (catalog: ReachCatalog, id: string) => own(OWN, id) || catalog.get(id)?.name || id;

/** The calls that brought nothing back, in words; '' when all did. */
export const problems = (t: Tally) => [t.failed ? `${fmtInt(t.failed)} failed` : '', t.refused ? `${fmtInt(t.refused)} not allowed` : ''].filter(Boolean).join(', ');

/** The calls of several days, clients or integrations in one. */
export function sumOf(tallies: readonly Tally[] | null | undefined): Required<Tally> {
  const sum = { calls: 0, failed: 0, refused: 0 };
  for (const t of tallies || []) {
    sum.calls += t.calls;
    sum.failed += t.failed || 0;
    sum.refused += t.refused || 0;
  }
  return sum;
}

/** How a header is written on one line. */
export const headerLine = (h: SignInHeader) => `${h.name}: ${h.value}`;

/** Copies text made with the header this browser is signed in with, which only the server can read out. */
export async function copyWithSignIn(make: (header: SignInHeader) => string) {
  const text = api.post('/api/gateway/header').then(make);
  try {
    await copyText(text);
  } catch {
    // The clipboard does not say why the text never came; the request does.
    await text;
    throw new Error('Your browser did not let the page copy. Try again, or use another browser.');
  }
}
