import { own } from '../data.js';
import type { Moment } from '../format.js';

const DAYS = ['Sundays', 'Mondays', 'Tuesdays', 'Wednesdays', 'Thursdays', 'Fridays', 'Saturdays'];
const SHORT = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const NUMBER = /^\d{1,2}$/;

const SPAN_SECONDS: Record<string, number> = { h: 3600, m: 60, s: 1, ms: 0.001 };
const NAMED_TEXT: Record<string, string> = { '@hourly': 'Every hour', '@daily': 'Every day 00:00', '@midnight': 'Every day 00:00', '@weekly': 'Sundays 00:00' };

const clock = (hour: string, minute: string) => `${String(hour).padStart(2, '0')}:${String(minute).padStart(2, '0')}`;

/** The seconds a Go duration such as 15m, 1h30m0s or 500ms lasts; 0 for text that is not one. */
export function spanSeconds(duration: unknown) {
  return [...String(duration || '').matchAll(/(\d+(?:\.\d+)?)(ms|h|m|s)/g)].reduce((n, [, amount, unit = '']) => n + Number(amount) * (SPAN_SECONDS[unit] ?? 0), 0);
}

/** A number of seconds in the largest unit that divides it: 40 s, 15 min, 1 hour, 36 hours. */
export function secondsText(seconds: number) {
  if (seconds % 3600 === 0) return seconds === 3600 ? '1 hour' : `${seconds / 3600} hours`;
  if (seconds % 60 === 0) return `${seconds / 60} min`;
  return `${seconds} s`;
}

/** How often something that repeats after so many seconds does: "Every 15 min", "Every hour", "Every day". */
export function everyText(seconds: number) {
  if (seconds === 86400) return 'Every day';
  if (seconds === 3600) return 'Every hour';
  if (seconds === 60) return 'Every minute';
  return `Every ${secondsText(seconds)}`;
}

function daysText(field: string) {
  if (field === '*') return 'Every day';
  if (NUMBER.test(field)) return DAYS[Number(field) % 7] ?? '';
  const range = /^(\d)-(\d)$/.exec(field);
  if (range) return `${SHORT[Number(range[1]) % 7]} to ${SHORT[Number(range[2]) % 7]}`;
  if (/^\d(,\d)+$/.test(field)) return field.split(',').map(d => SHORT[Number(d) % 7]).join(', ');
  return '';
}

/** A cron expression the way people say it, in UTC; one this does not know comes back as written. */
export function cronText(cron: unknown) {
  const text = String(cron || '').trim();
  if (!text) return '';
  const named = own(NAMED_TEXT, text);
  if (named) return named;
  const interval = /^@every\s+(\d+)([smh])$/.exec(text);
  if (interval) return everyText(spanSeconds(`${interval[1]}${interval[2]}`));
  const fields = text.split(/\s+/);
  if (fields.length !== 5) return text;
  const [minute = '', hour = '', dayOfMonth = '', month = '', dayOfWeek = ''] = fields;
  if (dayOfMonth !== '*' || month !== '*') return text;
  const step = /^\*\/(\d+)$/;
  if (step.test(minute) && hour === '*' && dayOfWeek === '*') return everyText(Number(step.exec(minute)?.[1]) * 60);
  if (NUMBER.test(minute) && step.test(hour) && dayOfWeek === '*') return `${everyText(Number(step.exec(hour)?.[1]) * 3600)}, at :${minute.padStart(2, '0')}`;
  if (NUMBER.test(minute) && hour === '*' && dayOfWeek === '*') return `Every hour, at :${minute.padStart(2, '0')}`;
  const days = daysText(dayOfWeek);
  if (NUMBER.test(minute) && NUMBER.test(hour) && days) return `${days} ${clock(hour, minute)}`;
  return text;
}

const MINUTE = 60000;
const HORIZON_MINUTES = 8 * 24 * 60;
const UNIT_MS: Record<string, number> = { s: 1000, m: MINUTE, h: 60 * MINUTE };
const NAMED: Record<string, string> = { '@hourly': '0 * * * *', '@daily': '0 0 * * *', '@midnight': '0 0 * * *', '@weekly': '0 0 * * 0' };
const RANGES: [low: number, high: number][] = [[0, 59], [0, 23], [1, 31], [1, 12], [0, 6]];

function fieldTest(field: string, low: number, high: number) {
  const tests: ((v: number) => boolean)[] = [];
  for (const part of field.split(',')) {
    const m = /^(\*|(\d+)(?:-(\d+))?)(?:\/(\d+))?$/.exec(part);
    if (!m || m[4] === '0') return null;
    const from = m[1] === '*' ? low : Number(m[2]);
    const to = m[1] === '*' || (m[3] == null && m[4]) ? high : Number(m[3] ?? m[2]);
    const step = Number(m[4] || 1);
    tests.push(v => v >= from && v <= to && (v - from) % step === 0);
  }
  return (v: number) => tests.some(test => test(v));
}

/** The next moment a schedule fires, in UTC; null when that is unknown or more than eight days away. */
export function nextRun(cron: unknown, lastRun: Moment = null, after = new Date()) {
  const text = String(cron || '').trim();
  const interval = /^@every\s+(\d+)([smh])$/.exec(text);
  if (interval) {
    if (!lastRun) return null;
    return new Date(Math.max(after.getTime(), new Date(lastRun).getTime() + Number(interval[1]) * (UNIT_MS[interval[2] ?? ''] ?? 0)));
  }
  const fields = (own(NAMED, text) || text).split(/\s+/);
  if (fields.length !== 5) return null;
  const [minute, hour, dayOfMonth, month, dayOfWeek] = RANGES.map(([low, high], i) => fieldTest(i === 4 ? (fields[i] ?? '').replace(/7/g, '0') : fields[i] ?? '', low, high));
  if (!minute || !hour || !dayOfMonth || !month || !dayOfWeek) return null;
  // As cron does: with both day fields set, a day that matches either one counts.
  const either = fields[2] !== '*' && fields[4] !== '*';
  const t = new Date(Math.floor(after.getTime() / MINUTE) * MINUTE + MINUTE);
  for (let i = 0; i < HORIZON_MINUTES; i++, t.setTime(t.getTime() + MINUTE)) {
    const day = either ? dayOfMonth(t.getUTCDate()) || dayOfWeek(t.getUTCDay()) : dayOfMonth(t.getUTCDate()) && dayOfWeek(t.getUTCDay());
    if (day && minute(t.getUTCMinutes()) && hour(t.getUTCHours()) && month(t.getUTCMonth() + 1)) return new Date(t);
  }
  return null;
}
