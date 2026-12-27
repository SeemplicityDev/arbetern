/** One part of an item that a search reads. */
export interface Field<T> {
  /** The text of the part; a list counts as so many texts. */
  text: (item: T) => unknown;
  /** How much a match here counts, from 0 to 1. A name counts 1, which is also the default. */
  weight?: number;
  /** Long text, such as a prompt: its words are found as they are written, never by a near miss. */
  prose?: boolean;
}

interface Read {
  weight: number;
  prose: boolean;
  text: string;
  words: string[];
}

const WORD = /[\p{L}\p{N}]+/gu;
const LETTER = /[\p{L}\p{N}]/u;
const ACCENTS = /\p{M}+/gu;

const WHOLE = 1;
const START = 0.8;
const START_CLOSE = 0.15;
const INSIDE = 0.6;
const JOINED = 0.55;
const INITIALS = 0.5;
const MISTYPED = 0.45;
const MISTYPED_START = 0.4;
const SLIP = 0.1;
const SHORTENED = 0.3;
const PHRASE = 0.3;

const SLIP_FROM = 4;
const SLIP_AT_START_FROM = 5;
const TWO_SLIPS_FROM = 8;
const SHORTENED_FROM = 3;
const SHORTENED_SHARE = 0.6;

const plain = (text: string) => text.normalize('NFKD').replace(ACCENTS, '').toLowerCase();
const wordsOf = (text: string) => text.match(WORD) ?? [];

function textOf(value: unknown): string {
  if (Array.isArray(value)) return value.map(textOf).join('\n');
  return value == null ? '' : String(value);
}

// The fewest slips that turn what was typed into the word, or into a start of it: a letter dropped, added, mistyped or
// swapped with its neighbour. More than most counts as most + 1.
function slips(typed: string, word: string, most: number, whole: boolean) {
  const n = typed.length;
  const m = Math.min(word.length, n + most);
  if (whole && Math.abs(word.length - n) > most) return most + 1;
  let before: number[] = [];
  let row = Array.from({ length: m + 1 }, (_, j) => j);
  for (let i = 1; i <= n; i++) {
    const next = [i];
    let least = i;
    for (let j = 1; j <= m; j++) {
      const same = typed[i - 1] === word[j - 1];
      let cost = Math.min((row[j] ?? 0) + 1, (next[j - 1] ?? 0) + 1, (row[j - 1] ?? 0) + (same ? 0 : 1));
      if (i > 1 && j > 1 && typed[i - 1] === word[j - 2] && typed[i - 2] === word[j - 1]) cost = Math.min(cost, (before[j - 2] ?? 0) + 1);
      next[j] = cost;
      least = Math.min(least, cost);
    }
    if (least > most) return most + 1;
    before = row;
    row = next;
  }
  return whole ? row[m] ?? most + 1 : Math.min(...row);
}

// "wkly" for weekly: the letters of the word in their order, from its first one, and most of them.
function shortens(typed: string, word: string) {
  if (typed.length < SHORTENED_FROM || typed.length < word.length * SHORTENED_SHARE) return false;
  let at = 0;
  for (const letter of word) if (letter === typed[at]) at++;
  return at === typed.length;
}

function nearMiss(typed: string, words: string[]) {
  const most = typed.length >= TWO_SLIPS_FROM ? 2 : 1;
  let best = 0;
  for (const word of words) {
    if (word[0] !== typed[0]) continue;
    if (typed.length >= SLIP_FROM) {
      const off = slips(typed, word, most, true);
      if (off <= most) best = Math.max(best, MISTYPED - SLIP * (off - 1));
      else if (typed.length >= SLIP_AT_START_FROM) {
        const start = slips(typed, word, most, false);
        if (start <= most) best = Math.max(best, MISTYPED_START - SLIP * (start - 1));
      }
    }
    if (!best && shortens(typed, word)) best = SHORTENED;
  }
  return best;
}

function closeness(typed: string, part: Read) {
  let best = 0;
  for (const word of part.words) {
    if (word === typed) return WHOLE;
    if (word.startsWith(typed)) best = Math.max(best, START + START_CLOSE * typed.length / word.length);
  }
  if (best) return best;
  if (part.text.includes(typed)) return INSIDE;
  if (part.prose) return 0;
  if (part.words.join('').includes(typed)) return JOINED;
  if (typed.length > 1 && part.words.map(word => word[0]).join('').includes(typed)) return INITIALS;
  return nearMiss(typed, part.words);
}

/** Whether a query has a word to search for; spaces and punctuation alone find everything. */
export const hasWords = (query: string) => LETTER.test(query);

/** What the line that counts a list's rows adds while a search orders them. */
export const BEST_FIRST = ', best match first';

/**
 * Makes the search of a list that is held in memory: the items a query finds, the best match first.
 * Every word of the query has to be found in an item, as a word, as the start of one, inside one, as initials,
 * shortened, or mistyped by a letter or two. An empty query finds every item, in the order they came in.
 */
export function finder<T>(fields: readonly Field<T>[]): (items: readonly T[], query: string) => T[] {
  return (items, query) => {
    const asked = plain(query).trim().replace(/\s+/g, ' ');
    const typed = wordsOf(asked);
    if (!typed.length) return items.slice();
    const phrase = typed.length > 1 || asked !== typed[0] ? asked : '';
    const found: { item: T; score: number }[] = [];
    for (const item of items) {
      const parts: Read[] = fields.map(field => {
        const text = plain(textOf(field.text(item)));
        return { weight: field.weight ?? 1, prose: !!field.prose, text, words: wordsOf(text) };
      });
      let score = 0;
      for (const word of typed) {
        const best = Math.max(...parts.map(part => part.weight * closeness(word, part)));
        if (!(best > 0)) { score = 0; break }
        score += best;
      }
      if (!score) continue;
      if (phrase) score += Math.max(0, ...parts.filter(part => part.text.includes(phrase)).map(part => part.weight * PHRASE));
      found.push({ item, score });
    }
    return found.sort((a, b) => b.score - a.score).map(hit => hit.item);
  };
}
