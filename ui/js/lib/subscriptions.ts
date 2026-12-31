import type { SubscriptionsDay, SubscriptionsState } from '../api.gen.js';
import type { MarkKind } from '../parts/marks.js';
import { own } from '../data.js';
import { capital, fmtDateTime, fmtDay, fmtTime } from '../format.js';

/** How many days of usage a subscription keeps. */
export const DAYS = 30;

const WINDOWS: Record<string, string> = {
  five_hour: '5-hour limit',
  seven_day: 'Weekly limit',
  seven_day_opus: 'Weekly limit of Opus',
  seven_day_sonnet: 'Weekly limit of Sonnet',
  seven_day_overage_included: 'Weekly limit of Fable',
};

/** A limit of a plan by name. */
export const windowName = (id: string) => own(WINDOWS, id) || capital(id.replaceAll('_', ' '));

/** The mark and the word of each state. */
export const STATES: Readonly<Record<SubscriptionsState, readonly [MarkKind, string]>> = {
  starting: ['working', 'Being set up'],
  active: ['done', 'Connected'],
  limited: ['paused', 'Limit reached'],
  refused: ['failed', 'Token refused'],
  down: ['failed', 'Not running'],
  gone: ['failed', 'Removed'],
};

export const isToday = (iso: string) => fmtDay(iso) === fmtDay(new Date());

/** A moment as a time of today, or with its day. */
export const moment = (iso: string) => (isToday(iso) ? `${fmtTime(iso)} UTC` : fmtDateTime(iso));

/** Tokens read that were not in the provider's cache. */
export const readTokens = (d: SubscriptionsDay) => (d.input || 0) + (d.cache_write || 0);

export const allTokens = (d: SubscriptionsDay) => readTokens(d) + (d.cache_read || 0) + (d.output || 0);

/** The usage of the last days, today among them, in one. */
export function sumOf(days: SubscriptionsDay[] | null | undefined, count = DAYS): SubscriptionsDay {
  const from = new Date(Date.now() - (count - 1) * 86400000).toISOString().slice(0, 10);
  const sum = { day: from, requests: 0, input: 0, cache_read: 0, cache_write: 0, output: 0, fell_back: 0 };
  for (const d of days || []) {
    if (d.day < from) continue;
    sum.requests += d.requests || 0;
    sum.input += d.input || 0;
    sum.cache_read += d.cache_read || 0;
    sum.cache_write += d.cache_write || 0;
    sum.output += d.output || 0;
    sum.fell_back += d.fell_back || 0;
  }
  return sum;
}
