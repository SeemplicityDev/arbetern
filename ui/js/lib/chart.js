import { escapeHtml, emptyHtml } from '../dom.js';

const W = 860, H = 280, LEFT = 58, RIGHT = 14, TOP = 12, BOTTOM = 30;
const LEGEND_MAX = 12;
const DENSE = 45;
const PERIODS = { 7: 'Weekly', 28: 'Four-weekly' };

function niceStep(span, ticks) {
  const raw = span / ticks;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const unit = raw / mag;
  return (unit <= 1 ? 1 : unit <= 2 ? 2 : unit <= 5 ? 5 : 10) * mag;
}

function timeLabel(ms, spanMs) {
  const d = new Date(ms);
  if (spanMs > 36 * 3600e3) return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

function tickText(v) {
  const a = Math.abs(v);
  if (a >= 1000) return v.toLocaleString('en-US', { maximumFractionDigits: 0 });
  if (a >= 10 || v === 0) return String(Math.round(v * 10) / 10);
  return String(Math.round(v * 1000) / 1000);
}

/**
 * A time-series line chart as inline SVG. series is [{label, color, points: [[ms, value], …]}]; colours are
 * presentation attributes and ink comes from the stylesheet, so it follows the theme and needs no inline style.
 */
export function lineChartSvg(series, { yLabel = '', format = String } = {}) {
  const all = series.flatMap(s => s.points);
  if (!all.length) return '<div class="empty">No points to draw.</div>';
  let x0 = Infinity, x1 = -Infinity, y1 = -Infinity;
  for (const [x, y] of all) {
    if (x < x0) x0 = x;
    if (x > x1) x1 = x;
    if (y > y1) y1 = y;
  }
  if (x1 === x0) x1 = x0 + 1;
  if (!(y1 > 0)) y1 = 1;
  const step = niceStep(y1, 4);
  const yMax = Math.ceil(y1 / step) * step;
  const px = x => LEFT + ((x - x0) / (x1 - x0)) * (W - LEFT - RIGHT);
  const py = y => H - BOTTOM - (Math.max(0, y) / yMax) * (H - TOP - BOTTOM);

  let grid = '';
  for (let v = 0; v <= yMax + step / 2; v += step) {
    const y = py(v).toFixed(1);
    grid += `<line class="ch-grid" x1="${LEFT}" x2="${W - RIGHT}" y1="${y}" y2="${y}"/><text class="ch-tick" x="${LEFT - 8}" y="${y}" text-anchor="end" dominant-baseline="middle">${escapeHtml(tickText(v))}</text>`;
  }
  for (let i = 0; i <= 5; i++) {
    const x = x0 + ((x1 - x0) * i) / 5;
    grid += `<text class="ch-tick" x="${px(x).toFixed(1)}" y="${H - 9}" text-anchor="${i === 0 ? 'start' : i === 5 ? 'end' : 'middle'}">${escapeHtml(timeLabel(x, x1 - x0))}</text>`;
  }
  const lines = series.map(s => {
    if (!s.points.length) return '';
    const d = s.points.map(([x, y], i) => `${i ? 'L' : 'M'}${px(x).toFixed(1)} ${py(y).toFixed(1)}`).join('');
    const last = s.points[s.points.length - 1][1];
    return `<path class="ch-line" d="${d}" stroke="${escapeHtml(s.color)}"><title>${escapeHtml(s.label)}: last ${escapeHtml(format(last))}</title></path>`;
  }).join('');
  const legend = series.length <= LEGEND_MAX
    ? `<div class="ch-legend">${series.map(s => `<span><i data-css="background:${escapeHtml(s.color)}"></i>${escapeHtml(s.label)}</span>`).join('')}</div>`
    : '';
  return `<svg class="chart" viewBox="0 0 ${W} ${H}" role="img" aria-label="Time series chart" preserveAspectRatio="xMidYMid meet">
      ${yLabel ? `<text class="ch-tick" x="4" y="${TOP + 2}" dominant-baseline="hanging">${escapeHtml(yLabel)}</text>` : ''}
      ${grid}${lines}
    </svg>${legend}`;
}

/** How long the points of a trend are, as the first word of its title. */
export function periodOf(points) {
  const last = points && points[points.length - 1];
  const days = last && last.to ? Math.round((Date.parse(last.to) - Date.parse(last.key)) / 86400000) + 1 : 1;
  return PERIODS[days] || 'Daily';
}

function dayText(p) {
  if (!p.to) return p.key;
  return `${p.key} – ${p.to.slice(0, 4) === p.key.slice(0, 4) ? p.to.slice(5) : p.to}`;
}

/** The stacks of a trend with a single series. */
export const oneBar = (of, cls = 'fill') => [[{ cls, of }]];

/** The bars of a trend: one per point {key, to} and stack, a stack being its series {cls, of} from the bottom up. */
export function barsHtml(points, stacks, label, cls = '') {
  const max = Math.max(...points.flatMap(p => stacks.map(stack => stack.reduce((n, s) => n + s.of(p), 0)))) || 1;
  const segments = (p, stack) => stack.filter(s => s.of(p) > 0).reverse()
    .map(s => `<i class="${s.cls}" data-css="height:${(s.of(p) / max * 100).toFixed(1)}%"></i>`).join('') || '<i class="none"></i>';
  const classes = ['bars', stacks.length > 1 ? 'grouped' : '', points.length > DENSE ? 'dense' : '', cls].filter(Boolean).join(' ');
  return `<div class="${classes}">${points.map(p => `<div class="bar">${stacks.map(stack => `<div>${segments(p, stack)}</div>`).join('')}<span>${escapeHtml(`${dayText(p)}: ${label(p)}`)}</span></div>`).join('')}</div>`;
}

/** The bars of a trend over its first and last day. */
export function trendHtml(points, stacks, label, cls) {
  if (!points || !points.length) return emptyHtml('Nothing recorded yet');
  const last = points[points.length - 1];
  return `${barsHtml(points, stacks, label, cls)}<div class="axis"><span>${escapeHtml(points[0].key)}</span><span>${escapeHtml(last.to || last.key)}</span></div>`;
}

/** The key to the series of a chart, each {cls, label}. */
export function legendHtml(series) {
  return `<span class="legend">${series.map(s => `<span><i class="${s.cls}"></i>${escapeHtml(s.label)}</span>`).join('')}</span>`;
}
