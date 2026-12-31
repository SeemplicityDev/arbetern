import { html, svg, nothing } from '../view.js';
import { fmtInt, pct } from '../format.js';
import { swatchClass } from '../lib/chart.js';
import '../elements/plot.js';
import type { PlotSpec } from '../lib/chart.js';

/** A chart with axes; see PlotSpec for what it takes. */
export const plot = (spec: PlotSpec) => html`<arb-plot class="plot ${spec.bare ? 'bare' : ''}" .spec=${spec}></arb-plot>`;

/** One whole split into its parts: a thin bar, and under it each part with its amount and its share. */
export function splitBar({ label, parts, format = fmtInt }: { label: string; parts: { name: string; value: number; slot?: number; tone?: 'now' | 'quiet' | 'failure' }[]; format?: (value: number) => string }) {
  const shown = parts.filter(p => p.value > 0);
  const total = shown.reduce((n, p) => n + p.value, 0);
  if (!total) return nothing;
  const share = (p: { value: number }) => (p.value / total) * 100;
  const said = shown.map(p => `${p.name} ${format(p.value)}, ${pct(share(p))}`).join('; ');
  return html`<div class="split">
    <div class="split-bar" role="img" aria-label="${label}: ${said}">${shown.map((p, i) => html`<i class=${swatchClass(p, i)} .style=${`width: ${share(p).toFixed(2)}%`} title="${p.name}: ${format(p.value)}"></i>`)}</div>
    <dl class="split-key">${shown.map((p, i) => html`<dt><i class="swatch bars ${swatchClass(p, i)}"></i>${p.name}</dt><dd class="num">${format(p.value)}</dd><dd class="num dim">${pct(share(p))}</dd>`)}</dl>
  </div>`;
}

/** Rows ranked by one number: a name, a thin bar as long as its share of the largest, and the number. most is what a full bar stands for in place of the largest. */
export function rankBars<T>({ label, rows, name, value, note, most = Math.max(...rows.map(value), 0) || 1, format = fmtInt, tone = () => 'now' }: { label: string; rows: T[]; name: (row: T) => unknown; value: (row: T) => number; note?: (row: T) => unknown; most?: number; format?: (value: number) => string; tone?: (row: T) => 'now' | 'quiet' | 'failure' }) {
  return html`<ol class="rank" aria-label=${label}>${rows.map(r => html`<li>
    <div class="rank-name">${name(r)}${note ? html`<div class="small dim">${note(r)}</div>` : nothing}</div>
    <div class="rank-track" aria-hidden="true"><i class="tone-${tone(r)}" .style=${`width: ${Math.max(value(r) > 0 ? 1 : 0, Math.min((value(r) / most) * 100, 100)).toFixed(1)}%`}></i></div>
    <div class="num">${format(value(r))}</div>
  </li>`)}</ol>`;
}

/** The shape of a run of numbers, without axes, for a place next to the figure it explains. */
export function spark(values: (number | null)[], { label, width = 120, height = 28 }: { label: string; width?: number; height?: number }) {
  const points = values.map(v => v || 0);
  if (points.length < 2) return nothing;
  const most = Math.max(...points) || 1;
  const x = (i: number) => (i / (points.length - 1)) * (width - 6) + 3;
  const y = (v: number) => height - 3 - (v / most) * (height - 6);
  const d = points.map((v, i) => `${i ? 'L' : 'M'}${x(i).toFixed(1)} ${y(v).toFixed(1)}`).join('');
  const last = points.length - 1;
  return html`<svg class="spark" width=${width} height=${height} viewBox="0 0 ${width} ${height}" role="img" aria-label=${label}>${svg`<path d=${d}></path><circle cx=${x(last).toFixed(1)} cy=${y(points[last] ?? 0).toFixed(1)} r="3"></circle>`}</svg>`;
}
