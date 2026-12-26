import { html, render } from '../js/view.js';
import { plot, splitBar, rankBars, spark } from '../js/parts/figures.js';
import { money } from '../js/format.js';
import { own } from '../js/data.js';

const DAY = 86400;
const FIRST = Date.UTC(2026, 10, 30) / 1000;
const days = (count: number) => Array.from({ length: count }, (_, i) => FIRST + i * DAY);

const OPENED = [6, 9, 7, 12, 10, 3, 2, 8, 11, 13, 9, 12, 4, 3];
const MERGED = [4, 7, 8, 9, 11, 2, 1, 6, 9, 10, 11, 9, 5, 2];
const CLOSED = [1, 0, 2, 1, 0, 0, 1, 2, 1, 0, 1, 2, 0, 1];
const COST = [3.1, 2.7, 4.4, 3.9, 5.2, 0.8, 0.6, 3.4, 4.1, 4.9, 3.8, 5.6, 1.1, 2.3];
const SLACK = [22, 31, 27, 35, 30, 6, 4, 28, 33, 38, 29, 36, 8, 5];
const CONSOLE = [12, 15, 14, 19, 17, 3, 2, 13, 18, 21, 16, 20, 4, 3];
const SCHEDULED = [9, 9, 10, 9, 11, 9, 9, 10, 9, 12, 9, 10, 9, 9];
const SERIES = ['Blue', 'Orange', 'Aqua', 'Yellow', 'Magenta', 'Green', 'Violet', 'Red'];
const TEAMS = [{ name: 'application', cost: 21.4 }, { name: 'data', cost: 12.9 }, { name: 'platform', cost: 8.2 }, { name: 'support', cost: 3.4 }];

interface Sample { title: string; note: string; figure: () => unknown }

const SAMPLES: Record<string, Sample> = {
  lines: {
    title: 'Lines', note: 'Several numbers over time',
    figure: () => plot({
      kind: 'line', label: 'Pull requests by day', xAs: 'day', xName: 'Day (UTC)', height: 220, x: days(14),
      series: [{ name: 'Opened', slot: 1, values: OPENED }, { name: 'Merged', slot: 3, values: MERGED }, { name: 'Closed without a merge', slot: 2, values: CLOSED }],
    }),
  },
  bars: {
    title: 'Bars', note: 'One number for each day',
    figure: () => plot({
      kind: 'bars', label: 'Cost by day', xAs: 'day', xName: 'Day (UTC)', height: 220, format: money, x: days(14),
      series: [{ name: 'Cost', tone: 'now', values: COST }],
    }),
  },
  stacked: {
    title: 'Stacked bars', note: 'Parts that add up, over time',
    figure: () => plot({
      kind: 'bars', stacked: true, label: 'Requests by entry path', xAs: 'day', xName: 'Day (UTC)', height: 220, x: days(14),
      series: [{ name: 'Slack', slot: 1, values: SLACK }, { name: 'Console', slot: 2, values: CONSOLE }, { name: 'Scheduled workflows', slot: 3, values: SCHEDULED }],
    }),
  },
  parts: {
    title: 'Parts of a whole', note: 'One bar, and each part with its share',
    figure: () => splitBar({
      label: 'Requests by entry path',
      parts: [{ name: 'Slack', value: 332, slot: 1 }, { name: 'Console', value: 177, slot: 2 }, { name: 'Scheduled workflows', value: 134, slot: 3 }],
    }),
  },
  ranked: {
    title: 'Ranked rows', note: 'Who or what has the most',
    figure: () => rankBars({ label: 'Cost by team', rows: TEAMS, name: t => t.name, value: t => t.cost, format: money }),
  },
  spark: {
    title: 'The shape of a figure', note: 'Next to the number it explains',
    figure: () => html`<div class="specimen"><span class="small">Opened<br><span class="dim">14 days</span></span>${spark(OPENED, { label: 'Pull requests opened over 14 days' })}</div>
    <div class="specimen"><span class="small">Merged<br><span class="dim">14 days</span></span>${spark(MERGED, { label: 'Pull requests merged over 14 days' })}</div>`,
  },
};

const seriesList = () => html`<ol class="series-list" aria-label="Series colours, in the order they are given">${SERIES.map((name, i) => html`<li><i class="swatch series-${i + 1}"></i>${i + 1}, ${name}</li>`)}</ol>`;

/** Every chart example with its title, then the series colours, as the guide shows them. */
export function drawChartSamples(host: HTMLElement) {
  host.replaceChildren();
  render(html`<div class="guide-grid">${Object.values(SAMPLES).map(({ title, note, figure }) => html`<section>
    <div class="section-head"><h3>${title}</h3><span class="dim small">${note}</span></div>
    ${figure()}
  </section>`)}</div>
  ${seriesList()}`, host);
}

/** One chart example by its name, or the series colours for "series", without a title. */
export function drawChartSample(host: HTMLElement, name: string) {
  const sample = own(SAMPLES, name);
  if (!sample && name !== 'series') throw new Error(`The guide has no chart example named "${name}".`);
  host.replaceChildren();
  render(sample ? sample.figure() : seriesList(), host);
}
