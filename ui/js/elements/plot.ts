import uPlot from '../vendor/uplot/uPlot.js';
import { html, render, nothing } from '../view.js';
import { theme } from '../theme.js';
import { icon } from '../parts/icons.js';
import { find } from '../dom.js';
import { own } from '../data.js';
import { plotOptions, barLayout, signature, swatchClass, xText, valueText } from '../lib/chart.js';
import type { PlotSpec, PlotSeries } from '../lib/chart.js';

interface TipRow {
  s: PlotSeries;
  /** Its place among the chart's series. */
  k: number;
  /** Its value at the cursor. */
  v: number;
}

const TIP_ROWS = 10;
const TABLE_ROWS = 400;
const plots = new Set<Plot>();

theme.onChange(() => plots.forEach(p => p.redraw()));
document.fonts.ready.then(() => plots.forEach(p => p.redraw()));

const el = (tag: string, cls?: string, text?: string) => {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text != null) node.textContent = text;
  return node;
};

/** A chart with axes, lines over time or bars, with a legend, a readout at one x and a table of the same numbers. */
class Plot extends HTMLElement {
  #spec: PlotSpec | null = null;
  #sig = '';
  #plot: uPlot | null = null;
  #band: HTMLElement | null = null;
  #tip: HTMLElement | null = null;
  #asTable = false;
  #at = -1;
  #sizes = new ResizeObserver(() => this.#fit());

  set spec(next: PlotSpec | null) {
    const sig = next ? signature(next) : '';
    this.#spec = next;
    if (sig === this.#sig) return;
    this.#sig = sig;
    if (this.isConnected) this.redraw();
  }

  get spec() { return this.#spec }

  connectedCallback() {
    plots.add(this);
    this.#sizes.observe(this);
    this.redraw();
  }

  disconnectedCallback() {
    plots.delete(this);
    this.#sizes.disconnect();
    this.#drop();
  }

  #drop() {
    if (this.#plot) this.#plot.destroy();
    if (this.#tip) this.#tip.remove();
    this.#plot = null;
    this.#band = null;
    this.#tip = null;
  }

  #fit() {
    const width = Math.floor(this.clientWidth);
    if (width <= 0) return;
    // A chart that was drawn while hidden has no plot yet.
    if (!this.#plot) { if (this.#spec && !this.#asTable) this.redraw(); return }
    if (width !== this.#plot.width) this.#plot.setSize({ width, height: this.#plot.height });
  }

  redraw() {
    const spec = this.#spec;
    this.#drop();
    if (!spec) { render(nothing, this); return }
    const many = spec.series.filter(s => s.tone !== 'quiet');
    const quiet = spec.series.length - many.length;
    render(html`
      ${spec.bare ? nothing : html`<div class="plot-head">
        ${spec.series.length > 1 ? html`<ul class="plot-legend">${spec.series.map((s, i) => (s.tone === 'quiet' && quiet > 1 ? nothing : html`<li><i class="swatch ${spec.kind} ${swatchClass(s, i)}"></i>${s.name}</li>`))}
          ${quiet > 1 ? html`<li><i class="swatch ${spec.kind} tone-quiet"></i>${quiet} more</li>` : nothing}</ul>` : html`<span></span>`}
        <button type="button" class="plot-switch" aria-pressed=${this.#asTable ? 'true' : 'false'} @click=${() => { this.#asTable = !this.#asTable; this.redraw() }}>${icon(this.#asTable ? 'chart' : 'table', { size: 16 })}${this.#asTable ? 'Chart' : 'Table'}</button>
      </div>`}
      ${this.#asTable ? this.#table(spec) : html`<div class="plot-area" tabindex=${spec.bare ? nothing : '0'} role="img" aria-label=${this.#summary(spec)}
        @keydown=${(e: KeyboardEvent) => this.#key(e)} @blur=${() => this.#leave()} @pointerleave=${() => this.#leave()}></div>`}`, this);
    if (this.#asTable || !this.clientWidth) return;
    const area = find(this, '.plot-area', HTMLElement);
    const { options, data } = plotOptions(spec, { width: Math.floor(this.clientWidth), onCursor: u => this.#cursor(u) });
    this.#plot = new uPlot(options, data, area);
    // The band and the tooltip belong to one plot: destroy() takes the band along, so each plot gets its own.
    this.#band = el('div', 'plot-band');
    this.#tip = el('div', 'plot-tip');
    this.#band.hidden = true;
    this.#tip.hidden = true;
    this.#plot.under.append(this.#band);
    area.append(this.#tip);
  }

  #summary(spec: PlotSpec) {
    const last = spec.x.length - 1;
    const ends = spec.series.filter(s => s.tone !== 'quiet').slice(0, 4).map(s => `${s.name} ${valueText(spec, s.values[last] ?? 0)}`).join(', ');
    return `${spec.label}. ${spec.x.length} points, from ${xText(spec, 0)} to ${xText(spec, last)}. Last: ${ends}. The arrow keys read out each point.`;
  }

  #table(spec: PlotSpec) {
    const from = Math.max(0, spec.x.length - TABLE_ROWS);
    const rows = spec.x.map((_, i) => i).slice(from).reverse();
    return html`<div class="table-scroll plot-table"><table class="table" aria-label=${spec.label}>
      <thead><tr><th scope="col"><span class="column-name">${spec.xName || (spec.names ? 'Group' : 'When (UTC)')}</span></th>${spec.series.map(s => html`<th scope="col" class="num"><span class="column-name">${s.name}</span></th>`)}</tr></thead>
      <tbody>${rows.map(i => html`<tr><th scope="row">${xText(spec, i)}</th>${spec.series.map(s => html`<td class="num">${valueText(spec, s.values[i]) || '—'}</td>`)}</tr>`)}</tbody>
    </table></div>${from ? html`<p class="small dim">The latest ${TABLE_ROWS} of ${spec.x.length} points.</p>` : nothing}`;
  }

  #leave() {
    this.#at = -1;
    if (this.#plot) this.#plot.setCursor({ left: -10, top: -10 });
  }

  #key(event: KeyboardEvent) {
    const u = this.#plot;
    const spec = this.#spec;
    if (!u || !spec) return;
    const last = spec.x.length - 1;
    const now = this.#at < 0 ? last : this.#at;
    const to = own({ ArrowLeft: now - 1, ArrowRight: this.#at < 0 ? last : now + 1, Home: 0, End: last }, event.key);
    if (event.key === 'Escape') { this.#leave(); return }
    if (to == null) return;
    event.preventDefault();
    this.#at = Math.max(0, Math.min(last, to));
    u.setCursor({ left: u.valToPos(spec.x[this.#at] ?? 0, 'x'), top: u.bbox.height / uPlot.pxRatio / 2 });
  }

  #cursor(u: uPlot) {
    const spec = this.#spec;
    const tip = this.#tip;
    const band = this.#band;
    if (!spec || !tip || !band || spec.bare) return;
    const i = u.cursor.idx;
    if (i == null || (u.cursor.left ?? 0) < 0) { tip.hidden = true; band.hidden = true; return }
    this.#at = i;
    const px = uPlot.pxRatio;
    const x = u.valToPos(spec.x[i] ?? 0, 'x');
    if (spec.kind === 'bars') {
      const at = barLayout(u, spec, i);
      band.hidden = false;
      band.style.width = `${at.band / px}px`;
      band.style.left = `${x - at.band / px / 2}px`;
    }
    const rows = spec.series.map((s, k) => ({ s, k, v: s.values[i] })).filter((r): r is TipRow => r.v != null && (spec.kind !== 'bars' || r.v !== 0 || spec.series.length === 1));
    const shown = rows.length > TIP_ROWS ? rows.slice().sort((a, b) => b.v - a.v).slice(0, TIP_ROWS) : rows;
    tip.replaceChildren(el('div', 'plot-tip-x', xText(spec, i)));
    for (const r of shown) {
      const row = el('div', 'plot-tip-row');
      row.append(el('i', `key ${swatchClass(r.s, r.k)}`), el('strong', '', valueText(spec, r.v)), el('span', '', r.s.name));
      tip.append(row);
    }
    if (!rows.length) tip.append(el('div', 'plot-tip-row dim', 'Nothing'));
    if (rows.length > shown.length) tip.append(el('div', 'plot-tip-row dim', `and ${rows.length - shown.length} smaller`));
    if (spec.kind === 'bars' && spec.stacked && rows.length > 1) {
      const total = el('div', 'plot-tip-row total');
      total.append(el('i', 'key'), el('strong', '', valueText(spec, rows.reduce((n, r) => n + r.v, 0))), el('span', '', 'Total'));
      tip.append(total);
    }
    tip.hidden = false;
    const left = u.over.offsetLeft + x;
    const room = this.clientWidth - left;
    tip.style.top = `${u.over.offsetTop + 4}px`;
    tip.style.left = room > tip.offsetWidth + 20 ? `${left + 12}px` : `${Math.max(0, left - tip.offsetWidth - 12)}px`;
  }
}

customElements.define('arb-plot', Plot);
