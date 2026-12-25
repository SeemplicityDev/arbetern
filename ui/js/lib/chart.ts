import uPlot from '../vendor/uplot/uPlot.js';
import { colour } from '../theme.js';
import { fmtDay, fmtTime, fmtDateTime, fmtInt } from '../format.js';
import { own } from '../data.js';

export interface PlotSeries {
  name: string;
  /** One for each x. */
  values: (number | null)[];
  /** 1 to 8: the colour that stays with this series whatever else is drawn. Without it the series takes its place in the list. */
  slot?: number;
  /** A colour by meaning in place of a slot: the theme's ink, its muted step, or the failure colour. */
  tone?: 'now' | 'quiet' | 'failure';
}

export interface PlotSpec {
  kind: 'line' | 'bars';
  /** Names the chart for a screen reader and heads its table. */
  label: string;
  /** Moments in Unix seconds; with names, the places 0 to n-1. */
  x: number[];
  /** The name of each x, when they are categories and not moments. */
  names?: string[];
  series: PlotSeries[];
  /** Bars on top of each other; otherwise side by side. */
  stacked?: boolean;
  /** How a value reads on the axis, in the tooltip and in the table. */
  format?: (value: number) => string;
  /** The axis counts in round numbers of this many, such as 1000 for seconds when the values are milliseconds. */
  unit?: number;
  /** How a value reads on the axis, when that differs from format. */
  tick?: (value: number) => string;
  /** Heads the first column of the table. */
  xName?: string;
  /** A moment reads as a day or, by default, as a day and a time. */
  xAs?: 'day' | 'time';
  /** How an x reads in the tooltip and the table, when that is neither. */
  xLabel?: (index: number) => string;
  height?: number;
  /** A line across the plot, such as a budget. */
  limit?: { name: string, value: number };
  /** No axes, legend or tools: the shape alone, next to a figure that says the rest. */
  bare?: boolean;
}

export const SLOTS = 8;
const BAR_MOST = 24;
const BAR_SHARE = 0.72;
const GAP = 2;
const RADIUS = 4;
const TONES: Record<NonNullable<PlotSeries['tone']>, string> = { now: '--bar-now', quiet: '--bar', failure: '--failure' };
// Where the y axis may end, as the first digits of its top and the steps up to it. A short chart has room for fewer.
const TOPS: [digits: number, steps: number][] = [[1, 5], [1.5, 3], [2, 4], [2.5, 5], [3, 3], [4, 4], [5, 5], [6, 3], [8, 4], [10, 5]];
const TOPS_SHORT: [digits: number, steps: number][] = [[1, 2], [2, 2], [3, 3], [4, 2], [6, 3], [8, 2], [10, 2]];
const SHORT = 180;
// What the name of a limit needs above its line when the line is the top of the plot.
const LIMIT_ROOM = 22;

type Coloured = Pick<PlotSeries, 'slot' | 'tone'>;

const hasSlot = (s: Coloured, i: number) => !s.tone && (s.slot || i + 1) <= SLOTS;

/** The class that colours a swatch like its series. */
export const swatchClass = (s: Coloured, i: number) => (hasSlot(s, i) ? `series-${s.slot || i + 1}` : `tone-${s.tone || 'quiet'}`);

const tokenOf = (s: Coloured, i: number) => (hasSlot(s, i) ? `--series-${s.slot || i + 1}` : own(TONES, s.tone) || TONES.quiet);

/** How an x reads in the tooltip and the table. */
export function xText(spec: PlotSpec, i: number) {
  if (spec.xLabel) return spec.xLabel(i);
  if (spec.names) return spec.names[i] ?? '';
  const iso = new Date((spec.x[i] ?? 0) * 1000).toISOString();
  return spec.xAs === 'day' ? fmtDay(iso) : fmtDateTime(iso, true);
}

export const valueText = (spec: PlotSpec, v: number | null | undefined) => (v == null ? '' : (spec.format || fmtInt)(v));

/** Changes when a chart has to be drawn again. */
export function signature(spec: PlotSpec) {
  const sum = (values: (number | null)[]) => values.reduce<number>((n, v) => n + (v || 0), 0);
  return [spec.kind, spec.stacked ? 's' : '', spec.bare ? 'b' : '', spec.height || '', spec.unit || '', spec.x.length, spec.x[0], spec.x[spec.x.length - 1], spec.limit ? spec.limit.value : '',
    ...spec.series.map((s, i) => `${s.name}:${tokenOf(s, i)}:${sum(s.values)}`)].join('|');
}

const stepOf = (x: number[]) => (x.length > 1 ? Math.min(...x.slice(1).map((v, i) => v - (x[i] ?? 0))) : 1);

function mostOf(spec: PlotSpec) {
  const tops = spec.kind === 'bars' && spec.stacked
    ? spec.x.map((_, i) => spec.series.reduce((n, s) => n + Math.max(0, s.values[i] || 0), 0))
    : spec.series.flatMap(s => s.values.map(v => v || 0));
  return Math.max(0, ...tops, spec.limit ? spec.limit.value : 0);
}

// The top of the y axis and the values it names: round numbers of the spec's unit, and whole ones for small counts.
function yAxis(spec: PlotSpec, height: number) {
  const unit = spec.unit || 1;
  const most = mostOf(spec) / unit;
  const short = height < SHORT;
  const ticks = (top: number, steps: number) => ({ top: top * unit, ticks: Array.from({ length: steps + 1 }, (_, i) => (top * unit * i) / steps) });
  if (!(most > 0)) return ticks(1, 1);
  const counts = unit === 1 && spec.series.every(s => s.values.every(v => Number.isInteger(v || 0)));
  if (counts && most <= 5) return ticks(most, short && most > 3 ? 1 : most);
  const mag = 10 ** Math.floor(Math.log10(most));
  const [digits, steps] = (short ? TOPS_SHORT : TOPS).find(([d]) => most <= d * mag * (1 + 1e-9)) ?? [10, 2];
  return ticks(digits * mag, steps);
}

const tickText = (spec: PlotSpec, v: number) => (v === 0 ? '0' : (spec.tick || spec.format || fmtInt)(v));

/** The unit a chart of spans in milliseconds counts in, and how its axis reads. */
export function spanAxis(values: (number | null)[]) {
  const most = Math.max(0, ...values.map(v => v || 0));
  const [unit, name]: [number, string] = most >= 120000 ? [60000, 'min'] : most >= 2000 ? [1000, 's'] : [1, 'ms'];
  return { unit, tick: (v: number) => `${fmtInt(v / unit)} ${name}` };
}

// A drawn chart keeps an axis's font as [css, px] and the size it settled on; uPlot's types describe the options and say neither.
function drawnAxis(axis: uPlot.Axis | undefined) {
  const font: unknown = axis?.font;
  const [css]: unknown[] = Array.isArray(font) ? font : [];
  const size: unknown = axis && '_size' in axis ? axis._size : 0;
  return { font: typeof css === 'string' ? css : '', size: typeof size === 'number' ? size : 0, gap: axis?.gap ?? 0 };
}

// The width an axis needs for its longest label, measured; uPlot would otherwise reserve a fixed 50px.
function axisWidth(self: uPlot, values: string[], axisIdx: number, cycle: number) {
  const axis = drawnAxis(self.axes[axisIdx]);
  if (cycle > 1) return axis.size;
  const longest = (values || []).reduce((a, v) => (v.length > a.length ? v : a), '');
  self.ctx.font = axis.font;
  return Math.ceil(axis.gap + self.ctx.measureText(longest).width / uPlot.pxRatio) + 4;
}

function roundedTop(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, r: number) {
  r = Math.max(0, Math.min(r, w / 2, h));
  ctx.beginPath();
  ctx.moveTo(x, y + h);
  ctx.lineTo(x, y + r);
  ctx.arcTo(x, y, x + r, y, r);
  ctx.lineTo(x + w - r, y);
  ctx.arcTo(x + w, y, x + w, y + r, r);
  ctx.lineTo(x + w, y + h);
  ctx.closePath();
  ctx.fill();
}

/** Where the bars of one x stand, in canvas pixels: the left edge of each series' bar and the width they share. */
export function barLayout(u: uPlot, spec: PlotSpec, i: number) {
  const px = uPlot.pxRatio;
  const n = spec.stacked ? 1 : spec.series.length;
  const first = spec.x[0] ?? 0;
  const band = Math.abs(u.valToPos(first + stepOf(spec.x), 'x', true) - u.valToPos(first, 'x', true));
  const gap = band < 8 * px ? Math.min(px, band / 4) : GAP * px;
  const width = Math.max(1, Math.min(BAR_MOST * px, Math.floor((band * BAR_SHARE - gap * (n - 1)) / n)));
  const left = u.valToPos(spec.x[i] ?? 0, 'x', true) - (width * n + gap * (n - 1)) / 2;
  return { width, gap, lefts: spec.series.map((_, k) => (spec.stacked ? left : left + k * (width + gap))), band };
}

function drawBars(u: uPlot, spec: PlotSpec) {
  const { ctx } = u;
  const px = uPlot.pxRatio;
  ctx.save();
  ctx.beginPath();
  ctx.rect(u.bbox.left, u.bbox.top, u.bbox.width, u.bbox.height);
  ctx.clip();
  spec.x.forEach((_, i) => {
    const at = barLayout(u, spec, i);
    let below = 0;
    spec.series.forEach((s, k) => {
      const v = s.values[i] || 0;
      if (!(v > 0)) return;
      const from = spec.stacked ? below : 0;
      const top = u.valToPos(from + v, 'y', true);
      let bottom = u.valToPos(from, 'y', true);
      // A stacked segment keeps a strip of the surface between itself and the one under it.
      if (spec.stacked && from > 0 && bottom - top > at.gap + px) bottom -= at.gap;
      const last = !spec.stacked || !spec.series.slice(k + 1).some(o => (o.values[i] || 0) > 0);
      ctx.fillStyle = colour(tokenOf(s, k));
      roundedTop(ctx, at.lefts[k] ?? 0, top, at.width, Math.max(px, bottom - top), last ? RADIUS * px : 0);
      if (spec.stacked) below += v;
    });
  });
  ctx.restore();
}

function drawLimit(u: uPlot, spec: PlotSpec) {
  if (!spec.limit) return;
  const { ctx } = u;
  const px = uPlot.pxRatio;
  const y = Math.round(u.valToPos(spec.limit.value, 'y', true));
  ctx.save();
  ctx.strokeStyle = colour('--dim');
  ctx.lineWidth = 1.5 * px;
  ctx.setLineDash([6 * px, 4 * px]);
  ctx.beginPath();
  ctx.moveTo(u.bbox.left, y);
  ctx.lineTo(u.bbox.left + u.bbox.width, y);
  ctx.stroke();
  ctx.setLineDash([]);
  ctx.fillStyle = colour('--dim');
  ctx.font = drawnAxis(u.axes[1]).font;
  ctx.textAlign = 'right';
  ctx.textBaseline = 'bottom';
  ctx.fillText(`${spec.limit.name} ${valueText(spec, spec.limit.value)}`, u.bbox.left + u.bbox.width, y - 3 * px);
  ctx.restore();
}

/** What uPlot needs to draw a chart: its options and its data. */
export function plotOptions(spec: PlotSpec, { width, onCursor }: { width: number; onCursor: (u: uPlot) => void }): { options: uPlot.Options; data: uPlot.AlignedData } {
  const bars = spec.kind === 'bars';
  const names = spec.names;
  const time = !names;
  const step = stepOf(spec.x);
  const font = `12px ${colour('--font-ui')}`;
  const text = colour('--dim');
  const line = colour('--line');
  const height = spec.height || (spec.bare ? 44 : 220);
  const y = yAxis(spec, height);
  const axis = { stroke: text, font, ticks: { show: false }, grid: { stroke: line, width: 1 } };
  return {
    data: [spec.x, ...spec.series.map(s => s.values)],
    options: {
      width,
      height,
      pxAlign: true,
      padding: spec.bare ? [2, 0, 2, 0] : [spec.limit ? LIMIT_ROOM : 10, 8, 0, 0],
      tzDate: ts => uPlot.tzDate(new Date(ts * 1000), 'Etc/UTC'),
      legend: { show: false },
      select: { show: false, left: 0, top: 0, width: 0, height: 0 },
      cursor: {
        x: !bars && !spec.bare, y: false, drag: { x: false, y: false, setScale: false },
        points: { show: !bars, size: 8, width: 2, stroke: () => colour('--page'), fill: (_u, i) => colour(tokenOf(spec.series[i - 1] ?? {}, i - 1)) },
      },
      scales: {
        // Half a step of room at each end, or the first and last bars would be cut by the edge of the plot.
        x: { time, range: (_u, min, max) => (bars || min === max ? [min - step / 2, max + step / 2] : [min, max]) },
        y: { range: () => [0, y.top] },
      },
      axes: [
        { ...axis, show: !spec.bare, grid: { show: false }, gap: 6, size: 28, space: time ? 64 : 40,
          values: time
            ? (_u, splits, _i, _space, incr) => splits.map(s => (incr >= 86400 ? fmtDay(new Date(s * 1000).toISOString()) : fmtTime(new Date(s * 1000).toISOString())))
            : (_u, splits) => splits.map(s => (Number.isInteger(s) && names[s] != null ? names[s] : '')),
          ...(time ? {} : { splits: () => spec.x, filter: (u, splits, _i, space) => thin(u, splits, names, space) }) },
        { ...axis, show: !spec.bare, gap: 8, size: axisWidth, splits: () => y.ticks, values: (_u, splits) => splits.map(v => tickText(spec, v)) },
      ],
      series: [{}, ...spec.series.map((s, i) => ({
        label: s.name,
        stroke: () => colour(tokenOf(s, i)),
        width: bars ? 0 : s.tone === 'quiet' ? 1 : 2,
        ...(bars ? { paths: () => null } : {}),
        points: { show: false },
        spanGaps: false,
      }))],
      hooks: {
        draw: [u => { if (bars) drawBars(u, spec); drawLimit(u, spec) }],
        setCursor: [onCursor],
      },
    },
  };
}

// Category names that would run into each other are left out, evenly; the tooltip and the table name every one.
function thin(u: uPlot, splits: number[], names: string[], space: number) {
  const widest = Math.max(...names.map(n => String(n).length)) * 7 + 12;
  const band = u.bbox.width / uPlot.pxRatio / Math.max(1, splits.length);
  const every = Math.max(1, Math.ceil(Math.max(widest, space || 0) / band));
  return splits.map((s, i) => (i % every === 0 ? s : null));
}

/** Caps a chart at eight coloured series, the largest; the rest turn grey and are drawn first, under them. */
export function capSeries(series: PlotSeries[], sizeOf: (s: PlotSeries) => number = s => Math.max(0, ...s.values.map(v => v || 0))): PlotSeries[] {
  if (series.length <= SLOTS) return series.map((s, i) => ({ ...s, slot: s.slot || i + 1 }));
  const kept = new Set(series.map((s, i) => ({ s, i, size: sizeOf(s) })).sort((a, b) => b.size - a.size || a.i - b.i).slice(0, SLOTS).map(r => r.s));
  let slot = 0;
  return [...series.filter(s => !kept.has(s)).map((s): PlotSeries => ({ ...s, tone: 'quiet' })), ...series.filter(s => kept.has(s)).map(s => ({ ...s, slot: ++slot }))];
}
