const MINUTE = 60_000;

/** The time so many minutes from now, as the API writes times; a negative number is the past. */
export const at = (minutes: number) => new Date(Date.now() + minutes * MINUTE).toISOString();

/** The day so many days from today in UTC, as the API writes days. */
export const day = (days: number) => at(days * 1440).slice(0, 10);

/** The time so many seconds from now, for what happens seconds apart, as the steps of a session do. */
export const second = (seconds: number) => new Date(Date.now() + seconds * 1000).toISOString();

/** The month so many months from this one, as the API writes months: 2026-12. */
export function month(months: number) {
  const first = new Date();
  first.setUTCDate(1);
  first.setUTCMonth(first.getUTCMonth() + months);
  return first.toISOString().slice(0, 7);
}
