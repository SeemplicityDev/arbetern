import { plural } from '../format.js';
import { own, isRecord } from '../data.js';
import { capSeries, swatchClass } from './chart.js';
import type { PlotSpec, PlotSeries } from './chart.js';

interface SeriesAnswer {
  scope: string;
  unit?: string;
  avg: number;
  min: number;
  max: number;
  last: number;
  count: number;
  points: [ms: number, value: number][] | null;
}

interface SiteAnswer {
  site: string;
  label: string;
  query: string;
  /** Unix milliseconds. */
  from_date: number;
  /** Unix milliseconds. */
  to_date: number;
  error?: string;
  series: SeriesAnswer[] | null;
  /** Series the answer left out. */
  truncated?: number;
}

/** A source's content that is a Datadog metrics answer. The API leaves content untyped, so this follows MetricsChartPayload in integrations/datadog by hand. */
export interface MetricsAnswer {
  kind: 'datadog_metrics';
  sites: SiteAnswer[] | null;
}

/** The figures of one series. */
export interface MetricsRow {
  name: string;
  /** The class that colours a swatch like the series' line. */
  swatch: string;
  avg: string;
  min: string;
  max: string;
  last: string;
  count: number;
}

/** The series of one site that share a unit, which is as much as one plot may hold. */
export interface MetricsGroup {
  /** How many series, over how long, and which are highest and lowest. */
  summary: string;
  /** Why the values are not shown in the unit the query asks for, or ''. */
  warning: string;
  /** Null when no series has two points to draw a line between. */
  plot: PlotSpec | null;
  /** Highest average first. */
  rows: MetricsRow[];
}

/** What one Datadog site answered. */
export interface MetricsSite {
  /** US or EU. */
  label: string;
  query: string;
  /** Datadog's metrics explorer on the same hours. */
  exploreUrl: string;
  error: string;
  /** Series the answer left out. */
  hidden: number;
  groups: MetricsGroup[];
}

const NANO = 1e9;
const BYTE_STEPS: [number, string][] = [[1024 ** 4, 'TiB'], [1024 ** 3, 'GiB'], [1024 ** 2, 'MiB'], [1024, 'KiB']];
const COUNT_STEPS: [number, string][] = [[1e12, 'T'], [1e9, 'G'], [1e6, 'M'], [1e3, 'K']];
// Datadog's short names of the units whose values this module knows how to scale.
const UNIT_KINDS = { '%': 'percent', percent: 'percent', B: 'bytes', byte: 'bytes', core: 'cores_native', ncores: 'cores', nanocore: 'cores' };
const KIND_WORDS = { percent: 'percent', cores: 'CPU cores', cores_native: 'CPU cores', bytes: 'bytes' };
const UNIT_WORDS = { s: 'seconds', ms: 'milliseconds', 'μs': 'microseconds', ns: 'nanoseconds', req: 'requests', err: 'errors', row: 'rows', op: 'operations', conn: 'connections' };
const NANOCORE_NOTE = 'The query ends with “* 100”, a percentage of the CPU requests, but its values are the size of nanocores. That usually means kubernetes.cpu.requests is missing for these workloads, so the CPU use is shown in cores.';

const finite = (v: unknown) => typeof v === 'number' && Number.isFinite(v);
const short = (v: number) => Number(v.toPrecision(4)).toLocaleString('en-US', { maximumFractionDigits: 4 });

/** Whether a source's content is a Datadog metrics answer. */
export const isMetrics = (content: unknown): content is MetricsAnswer => isRecord(content) && content.kind === 'datadog_metrics';

// A query names its unit better than Datadog does once it divides or multiplies; it only speaks for an answer with one unit.
function kindOf(query: string, unit: string, most: number, alone: boolean): { kind: string; warning?: string } {
  const q = String(query || '').toLowerCase().trim();
  const cpu = /kubernetes\.cpu\./.test(q);
  const share = /\*\s*100$/.test(q);
  if (alone) {
    if (cpu && share) return most <= 1000 ? { kind: 'percent' } : { kind: 'cores', warning: NANOCORE_NOTE };
    if (cpu) return { kind: /\.(requests|limits|capacity|allocatable)\b/.test(q) ? 'cores_native' : 'cores' };
    if (/kubernetes\.memory\./.test(q)) return { kind: 'bytes' };
    if (share && most <= 1000) return { kind: 'percent' };
  }
  return { kind: own(UNIT_KINDS, unit) || 'raw' };
}

function valueText(kind: string, v: number) {
  if (!finite(v)) return '—';
  const size = Math.abs(v);
  if (kind === 'percent') return `${v.toFixed(size >= 10 ? 1 : 2)}%`;
  if (kind === 'cores' || kind === 'cores_native') {
    const cores = kind === 'cores' ? v / NANO : v;
    if (!cores) return '0';
    return Math.abs(cores) >= 1 ? `${cores.toFixed(2)} cores` : `${(cores * 1000).toFixed(Math.abs(cores) >= 0.001 ? 0 : 3)}m`;
  }
  if (kind === 'bytes') {
    const step = BYTE_STEPS.find(([s]) => size >= s);
    return step ? `${(v / step[0]).toFixed(2)} ${step[1]}` : `${v.toFixed(0)} B`;
  }
  if (!size) return '0';
  const step = COUNT_STEPS.find(([s]) => size >= s);
  if (step) return (v / step[0]).toFixed(2) + step[1];
  return v.toFixed(size >= 10 ? 2 : size >= 1 ? 3 : 4);
}

// The unit the y axis counts in and how its ticks read, so that they fall on round numbers of what is shown.
function axisOf(kind: string, most: number) {
  if (kind === 'percent') return { unit: 1, tick: (v: number) => `${short(v)}%` };
  if (kind === 'cores' || kind === 'cores_native') {
    const core = kind === 'cores' ? NANO : 1;
    if (most < core) return { unit: core / 1000, tick: (v: number) => `${short(v / (core / 1000))}m` };
    return { unit: core, tick: (v: number) => (v === core ? '1 core' : `${short(v / core)} cores`) };
  }
  const [size, name]: [number, string] = (kind === 'bytes' ? BYTE_STEPS : COUNT_STEPS).find(([s]) => most >= s) || [1, kind === 'bytes' ? 'B' : ''];
  return { unit: size, tick: (v: number) => (kind === 'bytes' ? `${short(v / size)} ${name}` : short(v / size) + name) };
}

function windowText(from: number, to: number) {
  if (!from || !to) return '';
  const minutes = Math.max(0, to - from) / 60000;
  if (minutes < 90) return `${Math.round(minutes)} min`;
  const hours = minutes / 60;
  return hours < 48 ? `${Number(hours.toFixed(1))} h` : `${Number((hours / 24).toFixed(1))} days`;
}

function exploreUrl(site: string, from: number, to: number) {
  const host = /^[a-z0-9-]+(\.[a-z0-9-]+)+$/i.test(site || '') ? site : 'datadoghq.com';
  const params = new URLSearchParams({ paused: 'true' });
  if (from) params.set('start', String(from));
  if (to) params.set('end', String(to));
  return `https://app.${host}/metric/explorer?${params}`;
}

const pointsOf = (s: SeriesAnswer) => (s.points || []).filter(p => Array.isArray(p) && finite(p[0]) && finite(p[1]));

function groupOf(site: SiteAnswer, list: SeriesAnswer[], unit: string, alone: boolean, label: string): MetricsGroup {
  const most = Math.max(0, ...list.flatMap(s => [s.avg, s.min, s.max, s.last]).filter(finite).map(Math.abs));
  const { kind, warning = '' } = kindOf(site.query, unit, most, alone);
  const text = (v: number) => valueText(kind, v);
  // Named order, so a series keeps its colour when the ranking by average changes between two reads.
  const named = list.map(s => ({ s, name: s.scope && s.scope !== '*' ? s.scope : 'All', points: pointsOf(s) }))
    .sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
  const moments = [...new Set(named.flatMap(n => n.points.map(p => p[0])))].sort((a, b) => a - b);
  const place = new Map(moments.map((t, i) => [t, i]));
  const lines = named.map(n => {
    const values: (number | null)[] = Array(moments.length).fill(null);
    for (const [t, v] of n.points) {
      const at = place.get(t);
      if (at != null) values[at] = v;
    }
    return { name: n.name, values };
  });
  const size = new Map(lines.map((line, i) => {
    const avg = named[i]?.s.avg ?? 0;
    return [line, finite(avg) ? avg : 0];
  }));
  const only = lines[0];
  const drawn: PlotSeries[] = only && lines.length === 1 ? [{ ...only, tone: 'now' }] : capSeries(lines, line => size.get(line) ?? 0);
  const swatch = new Map(drawn.map((line, i) => [line.values, swatchClass(line, i)]));
  const rows = named.map((n, i) => ({
    name: n.name, swatch: swatch.get(lines[i]?.values ?? []) ?? '', size: finite(n.s.avg) ? n.s.avg : -Infinity,
    avg: text(n.s.avg), min: text(n.s.min), max: text(n.s.max), last: text(n.s.last), count: Number(n.s.count) || 0,
  })).sort((a, b) => b.size - a.size);

  const words = own(KIND_WORDS, kind) || own(UNIT_WORDS, unit) || unit;
  const over = windowText(site.from_date, site.to_date);
  const summary = [`${plural(rows.length, 'series', 'series')}${over ? ` over the last ${over}` : ''}${words ? `, in ${words}` : ''}.`];
  const ranked = rows.filter(r => Number.isFinite(r.size));
  const highest = ranked[0];
  const lowest = ranked[ranked.length - 1];
  if (highest && lowest && ranked.length > 1) summary.push(`Highest average: ${highest.name}, ${highest.avg}.`, `Lowest: ${lowest.name}, ${lowest.avg}.`);
  if (moments.length < 2) summary.push(`${moments.length ? 'One point' : 'No point'} came back, too few to draw a line.`);

  return {
    summary: summary.join(' '),
    warning,
    rows,
    plot: moments.length > 1 ? {
      kind: 'line',
      label: [label, site.label, words ? `in ${words}` : ''].filter(Boolean).join(', '),
      x: moments.map(t => t / 1000),
      series: drawn,
      format: text,
      ...axisOf(kind, most),
    } : null,
  };
}

/** A Datadog metrics answer as what to draw: one entry a site, and in it one plot for each unit its series come in. */
export function metricsSites(payload: MetricsAnswer, label: string): MetricsSite[] {
  return (payload.sites || []).filter(Boolean).map(site => {
    const list = (site.series || []).filter(Boolean);
    const units = [...new Set(list.map(s => s.unit || ''))];
    return {
      label: site.label || '',
      query: site.query || '',
      exploreUrl: exploreUrl(site.site, site.from_date, site.to_date),
      error: site.error || '',
      hidden: Number(site.truncated) || 0,
      groups: units.map(unit => groupOf(site, list.filter(s => (s.unit || '') === unit), unit, units.length === 1, label)),
    };
  });
}
