import * as api from '../api.js';
import type { PreferencesChange } from '../api.gen.js';
import { theme } from '../theme.js';
import type { PickField } from '../theme.js';

const FIELDS: readonly PickField[] = ['theme', 'mode'];

let busy = false;
let again = false;

const pickOf = (fields: readonly PickField[]): PreferencesChange => ({
  ...(fields.includes('theme') ? { theme: theme.theme } : {}),
  ...(fields.includes('mode') ? { mode: theme.mode } : {}),
});

// One request at a time: two picks in a row must reach the server in the order they were made.
async function send() {
  if (busy) {
    again = true;
    return;
  }
  busy = true;
  try {
    do {
      again = false;
      const fields = theme.unsent;
      if (!fields.length) return;
      await api.patch('/api/me/preferences', pickOf(fields));
      if (!again) theme.sent();
    } while (again);
  } catch {
    // The pick stays marked as unsent, so the next load of the console sends it.
  } finally {
    busy = false;
  }
}

/** Keeps the person's theme and mode the same in every browser: sends the picks made here, and takes the ones the server keeps. */
export async function start() {
  theme.onPick(send);
  const mine = theme.unsent;
  await send();
  const kept = await api.settle(api.get('/api/me/preferences'));
  if (kept.error) return;
  const settled = FIELDS.filter(field => !mine.includes(field) && !theme.unsent.includes(field));
  theme.adopt({
    theme: settled.includes('theme') ? kept.data.theme : undefined,
    mode: settled.includes('mode') ? kept.data.mode : undefined,
  });
  // A pick made before the server kept picks is only in this browser.
  const lone = settled.filter(field => !kept.data[field] && theme[field] !== theme.defaults[field]);
  if (lone.length) await api.settle(api.patch('/api/me/preferences', pickOf(lone)));
}
