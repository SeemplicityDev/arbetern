import type { BillingSummary, BillingEvent } from '../api.gen.js';
import { fmtDay, pct } from '../format.js';
import type { Numeric } from '../format.js';
import { own } from '../data.js';
import { state, WINDOWS } from '../state.js';
import { select } from '../parts/fields.js';
import { status } from '../parts/marks.js';
import { spanAxis } from './chart.js';
import type { PlotSpec } from './chart.js';

/** A point of a trend: its first day and, when it covers several, its last. */
export interface TrendPoint {
  key: string;
  to?: string;
}

// Each entry path keeps its series colour wherever it is drawn.
const SOURCES = {
  slack: { name: 'Slack', slot: 1 },
  chat: { name: 'Console', slot: 2 },
  workflow: { name: 'Scheduled workflows', slot: 3 },
  dashboard: { name: 'Dashboard renders', slot: 4 },
  profile: { name: 'Profile summaries', slot: 5 },
  project: { name: 'Project sessions', slot: 6 },
};
const PERIODS: Record<number, string> = { 7: 'Weekly', 28: 'Four-weekly' };
const OUTCOMES = {
  completed: 'Answered', succeeded: 'Answered', empty: 'Ran out of content', max_rounds: 'Reached the round limit', max_steps: 'Reached the step limit', max_tokens: 'Reached the token limit', no_room: 'Had no room to work in',
  truncated: 'Its tool calls were cut short', no_choices: 'The model returned nothing', blocked_ack: 'Its acknowledgement was blocked',
  interrupted: 'Interrupted', failed: 'Failed', error: 'Failed',
};
const SUBJECTS = { workflow: 'Workflow', dashboard: 'Dashboard', project: 'Project' };

/** What an entry path is called. */
export const sourceName = (key: string | undefined) => own(SOURCES, key)?.name || key || 'Unknown';

/** Rows by entry path as the parts of a split bar, in a fixed order, so that a path keeps its place and its colour. */
export function sourceParts<R extends { key: string }>(rows: readonly R[] | null | undefined, countOf: (row: R) => number): { name: string; value: number; slot?: number; tone?: 'quiet' }[] {
  const known = Object.keys(SOURCES);
  const order = (key: string) => (known.includes(key) ? known.indexOf(key) : known.length);
  return (rows || []).filter(r => countOf(r) > 0).sort((a, b) => order(a.key) - order(b.key) || countOf(b) - countOf(a))
    .map(r => {
      const source = own(SOURCES, r.key);
      return source ? { name: source.name, value: countOf(r), slot: source.slot } : { name: r.key || 'Unknown', value: countOf(r), tone: 'quiet' };
    });
}

/** A span of milliseconds in the unit that suits it. */
export function ms(v: Numeric) {
  v = Math.round(Number(v) || 0);
  if (v < 1000) return `${v} ms`;
  if (v < 60000) return `${(v / 1000).toFixed(v < 10000 ? 1 : 0)} s`;
  const m = v / 60000;
  return `${m < 10 ? m.toFixed(1) : Math.round(m)} min`;
}

/** The names the server sent along with its figures by person. */
export function userNames(sum: BillingSummary) {
  return new Map((sum.by_user || []).filter(r => r.name).map(r => [r.key, r.name]));
}

/** The workflow, dashboard or project a usage event belongs to, or null for a person's request. */
export function eventSubject(e: BillingEvent) {
  if (!e.workflow_name && !e.workflow_id) return null;
  return { name: e.workflow_name || e.workflow_id, kind: own(SUBJECTS, e.source) || SUBJECTS.workflow };
}

/** How long the points of a trend are, as the first word of its title. */
export function periodOf(points: readonly TrendPoint[] | null | undefined) {
  const last = points && points[points.length - 1];
  const days = last && last.to ? Math.round((Date.parse(last.to) - Date.parse(last.key)) / 86400000) + 1 : 1;
  return PERIODS[days] || 'Daily';
}

const dayOf = (key: string) => fmtDay(`${key}T00:00:00Z`);

/** How a point of a trend reads: its day, or its first and last day. */
export const pointLabel = (p: TrendPoint) => (p.to ? `${dayOf(p.key)} to ${dayOf(p.to)}` : dayOf(p.key));

/** The chart of one number over the points of a trend; spans says the number is a span of milliseconds. */
export function trendSpec<P extends TrendPoint>({ label, name, points, value, format, tick, height, spans = false }: {
    label: string; name: string; points: readonly P[]; value: (point: P) => number; format?: (value: number) => string; tick?: (value: number) => string;
    height?: number; spans?: boolean;
  }): PlotSpec {
  const values = points.map(value);
  return {
    kind: 'bars', label, height, xAs: 'day', xName: periodOf(points) === 'Daily' ? 'Day (UTC)' : 'Days (UTC)',
    format: format || (spans ? ms : undefined), ...(tick ? { tick } : {}), ...(spans ? spanAxis(values) : {}),
    x: points.map(p => Date.parse(`${p.key}T00:00:00Z`) / 1000),
    xLabel: i => {
      const p = points[i];
      return p ? pointLabel(p) : '';
    },
    series: [{ name, values, tone: 'now' }],
  };
}

/** The choice of how far back the figures of a page go; every page shares the pick. */
export function windowSelect(onChange: (days: number) => void) {
  return select({
    label: 'Time window', value: String(state.days),
    options: WINDOWS.map(([days, name]) => [String(days), days ? `Last ${name}` : name]),
    onChange: value => { state.days = Number(value) || 0; onChange(state.days) },
  });
}

/** How a turn ended, in words. */
export const outcomeName = (key: string | undefined) => own(OUTCOMES, key) || key || 'Unknown';

/** A share in percent, marked as a failure once it is over its limit. */
export const sharpPct = (value: number | null | undefined, limit: number) => ((value || 0) > limit ? status('failed', pct(value)) : pct(value));

/** The chart of a spread {count, bounds, buckets}: one bar for each bucket, named by its upper bound. */
export function spreadSpec({ label, name, xName, spread, bound, height }: { label: string; name: string; xName: string; spread: { bounds?: number[] | null; buckets?: number[] | null }; bound: (value: number) => string; height?: number }): PlotSpec {
  const bounds = spread.bounds || [];
  const buckets = spread.buckets || [];
  const last = bounds.length - 1;
  return {
    kind: 'bars', label, xName, height,
    x: buckets.map((_, i) => i),
    names: buckets.map((_, i) => (i <= last ? bound(bounds[i] ?? 0) : 'longer')),
    xLabel: i => (i === 0 ? `Up to ${bound(bounds[0] ?? 0)}` : i <= last ? `${bound(bounds[i - 1] ?? 0)} to ${bound(bounds[i] ?? 0)}` : `Longer than ${bound(bounds[last] ?? 0)}`),
    series: [{ name, values: buckets, tone: 'now' }],
  };
}
