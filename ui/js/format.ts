/** A number as the API or a form gives it. */
export type Numeric = number | string | null | undefined;
/** A moment as the API gives it: an ISO string, or milliseconds. */
export type Moment = string | number | Date | null | undefined;

const num = (n: Numeric) => { const v = Number(n); return Number.isFinite(v) ? v : 0 };

/** http(s) URL as an absolute href, or '' for anything else. */
export function safeExternalUrl(value: unknown) {
  if (!String(value || '').trim()) return '';
  try {
    const url = new URL(String(value), window.location.origin);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : '';
  } catch {
    return '';
  }
}

const SAFE_ID_RE = /^[a-z0-9][a-z0-9-]{0,62}$/;
const SESSION_ID_RE = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;

/** The id when it matches the alphabet the server validates ids against, else null. */
export function safeId(id: unknown) { return typeof id === 'string' && SAFE_ID_RE.test(id) ? id : null }

/** The guides' addresses. Each is a document of its own beside the console, so a link to one loads that document. */
export const GUIDE_PATH = '/ui/design/';
export const ARCHITECTURE_PATH = '/ui/architecture/';

/** Whether a path of this server leads out of the console's own pages, to one of the guides. */
export const isGuide = (path: string) => path.startsWith(GUIDE_PATH) || path.startsWith(ARCHITECTURE_PATH);

export function sessionPath(id: unknown) {
  return typeof id === 'string' && SESSION_ID_RE.test(id) ? '/ui/session/' + id : '';
}

export const fmtInt = (n: Numeric) => num(n).toLocaleString('en-US');
export const money = (n: Numeric) => '$' + num(n).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
export const money4 = (n: Numeric) => (num(n) >= 1 ? money(n) : '$' + num(n).toFixed(4));
/** Money on the axis of a chart: cents, and finer only where the steps are. */
export const moneyTick = (n: Numeric) => '$' + num(n).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 4 });

export function tok(n: Numeric) {
  n = num(n);
  if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n);
}

export const pct = (v: Numeric) => num(v).toFixed(num(v) && num(v) < 10 ? 1 : 0) + '%';
/** A share from 0 to 1 as a percentage, or a dash when it is a share of nothing. */
export const sharePct = (share: Numeric, of: Numeric) => (of ? pct(num(share) * 100) : '—');
export const plural = (n: Numeric, word: string, many?: string) => `${fmtInt(n)} ${num(n) === 1 ? word : many || word + 's'}`;

export function fmtBytes(n: Numeric) {
  n = num(n);
  const units = ['B', 'KB', 'MB', 'GB'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++ }
  return `${i ? n.toFixed(1) : n} ${units[i]}`;
}

// Go encodes an unset time as year 1; that is absent too.
function dateOf(iso: Moment) {
  if (!iso) return null;
  const d = new Date(iso);
  const t = d.getTime();
  return Number.isFinite(t) && t > 0 ? d : null;
}

/** Whether the API gave a real moment. */
export const hasTime = (iso: Moment) => dateOf(iso) !== null;

/** A moment in milliseconds, to sort by; 0 when the API gave none. */
export const millisOf = (iso: Moment) => dateOf(iso)?.getTime() ?? 0;

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const two = (n: number) => String(n).padStart(2, '0');

// Every date and time of day is shown in UTC: schedules, day pickers and the server's day boundaries are in UTC too.

/** A day as "24 Dec", with the year when it is not this one. */
export function fmtDay(iso: Moment) {
  const d = dateOf(iso);
  if (!d) return '';
  const year = d.getUTCFullYear() === new Date().getUTCFullYear() ? '' : ` ${d.getUTCFullYear()}`;
  return `${d.getUTCDate()} ${MONTHS[d.getUTCMonth()]}${year}`;
}

/** The time of day in UTC, without seconds. */
export function fmtTime(iso: Moment) {
  const d = dateOf(iso);
  if (!d) return '';
  return `${two(d.getUTCHours())}:${two(d.getUTCMinutes())}`;
}

/** The time of day in UTC, with seconds. */
export function fmtClock(iso: Moment) {
  const d = dateOf(iso);
  if (!d) return '';
  return `${fmtTime(d)}:${two(d.getUTCSeconds())}`;
}

/** A moment as "24 Dec, 20:24 UTC"; short leaves the zone out, for a column that names it in its heading. */
export function fmtDateTime(iso: Moment, short = false) {
  if (!hasTime(iso)) return '—';
  return `${fmtDay(iso)}, ${fmtTime(iso)}${short ? '' : ' UTC'}`;
}

export function timeAgo(iso: Moment) {
  const t = iso ? new Date(iso).getTime() : 0;
  if (!t || t < 0) return '';
  const s = Math.max(0, (Date.now() - t) / 1000);
  if (s < 60) return 'just now';
  if (s < 3600) return Math.floor(s / 60) + ' min ago';
  if (s < 86400) return Math.floor(s / 3600) + ' h ago';
  if (s < 2592000) return plural(Math.floor(s / 86400), 'day') + ' ago';
  return fmtDay(iso);
}

export function fmtDuration(ms: Numeric) {
  ms = num(ms);
  if (ms < 1000) return ms + ' ms';
  if (ms < 60000) return (ms / 1000).toFixed(1) + ' s';
  return `${Math.floor(ms / 60000)} min ${Math.round((ms % 60000) / 1000)} s`;
}

/** A length of time in whole words of one unit: 40 s, 11 min, 3 h, 2 days. */
export function fmtSpan(ms: Numeric) {
  const s = Math.max(0, num(ms)) / 1000;
  if (s < 60) return Math.round(s) + ' s';
  if (s < 3600) return Math.round(s / 60) + ' min';
  if (s < 172800) return Math.round(s / 3600) + ' h';
  return Math.round(s / 86400) + ' days';
}

export function fmtHours(h: Numeric) {
  h = num(h);
  if (!h) return '—';
  if (h < 1) return Math.max(1, Math.round(h * 60)) + ' min';
  if (h < 48) return (h < 10 ? h.toFixed(1) : Math.round(h)) + ' h';
  return (h / 24).toFixed(1) + ' days';
}

/** Today, or a day offset from it, as YYYY-MM-DD in UTC (the server's day boundary). */
export function utcDay(offset = 0) {
  return new Date(Date.now() + offset * 86400000).toISOString().slice(0, 10);
}

export function initialsOf(name: unknown) {
  const [first, ...rest] = String(name || '').trim().split(/\s+/).filter(Boolean);
  if (!first) return '?';
  return (first.charAt(0) + (rest.at(-1) ?? '').charAt(0)).toUpperCase();
}

/** A person as the console names them: name, else email, else id. */
export function personLabel(p: string | { name?: string; email?: string; id?: string } | null | undefined) {
  if (!p) return '';
  if (typeof p === 'string') return p;
  return p.name || p.email || p.id || '';
}

export function debounce<A extends unknown[]>(fn: (...args: A) => void, ms: number) {
  let timer = 0;
  return (...args: A) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), ms);
  };
}

/** Daily rows keyed YYYY-MM-DD padded to a full window of UTC days; windowDays 0 keeps what is there, sorted. */
export function fillDays<D extends { key: string }>(daily: readonly D[] | null | undefined, windowDays: number, blank: (key: string) => D) {
  const byKey = new Map((daily || []).map(d => [d.key, d]));
  if (!windowDays) return [...byKey.values()].sort((a, b) => (a.key < b.key ? -1 : 1));
  const out = [];
  const end = new Date();
  end.setUTCHours(0, 0, 0, 0);
  for (let i = windowDays - 1; i >= 0; i--) {
    const key = new Date(end.getTime() - i * 86400000).toISOString().slice(0, 10);
    out.push(byKey.get(key) || blank(key));
  }
  return out;
}

/** What an error says, for a note under a heading. */
export function errorText(err: unknown) {
  const message: unknown = typeof err === 'object' && err !== null && 'message' in err ? err.message : '';
  return message ? String(message) : String(err || 'unknown error');
}

export function capital(text: unknown) {
  const t = String(text || '').trim();
  return t && t.charAt(0).toUpperCase() + t.slice(1);
}

/** The first line of a text that is not blank. */
export const firstLine = (text: string | undefined) => String(text || '').split('\n').map(l => l.trim()).find(Boolean) || '';

/** A text cut to so many characters, with an ellipsis where it was cut. */
export const clip = (text: string, most: number) => (text.length > most ? `${text.slice(0, most - 1).trimEnd()}…` : text);

/** Text as a sentence: it starts with a capital and ends with a full stop, unless it has an ending of its own. */
export function sentence(text: unknown) {
  const t = capital(text);
  return t && t + (/[.!?…:]$/.test(t) ? '' : '.');
}

/** What an error says, as a sentence to put next to others. */
export const errorSentence = (err: unknown) => sentence(errorText(err));

/** Text as one word of a shell command. */
export const shellQuote = (text: string) => `'${text.replace(/'/g, `'\\''`)}'`;
