import { html, render } from '../js/view.js';
import { plot, splitBar, rankBars, spark } from '../js/parts/figures.js';
import { money } from '../js/format.js';
import { byId } from '../js/dom.js';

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

const sample = (title: string, note: string, figure: unknown) => html`<section>
  <div class="section-head"><h3>${title}</h3><span class="dim small">${note}</span></div>
  ${figure}
</section>`;

const samples = html`<div class="guide-grid">
  ${sample('Lines', 'Several numbers over time', plot({
    kind: 'line', label: 'Pull requests by day', xAs: 'day', xName: 'Day (UTC)', height: 220, x: days(14),
    series: [{ name: 'Opened', slot: 1, values: OPENED }, { name: 'Merged', slot: 3, values: MERGED }, { name: 'Closed without a merge', slot: 2, values: CLOSED }],
  }))}
  ${sample('Bars', 'One number for each day', plot({
    kind: 'bars', label: 'Cost by day', xAs: 'day', xName: 'Day (UTC)', height: 220, format: money, x: days(14),
    series: [{ name: 'Cost', tone: 'now', values: COST }],
  }))}
  ${sample('Stacked bars', 'Parts that add up, over time', plot({
    kind: 'bars', stacked: true, label: 'Requests by entry path', xAs: 'day', xName: 'Day (UTC)', height: 220, x: days(14),
    series: [{ name: 'Slack', slot: 1, values: SLACK }, { name: 'Console', slot: 2, values: CONSOLE }, { name: 'Scheduled workflows', slot: 3, values: SCHEDULED }],
  }))}
  ${sample('Parts of a whole', 'One bar, and each part with its share', splitBar({
    label: 'Requests by entry path',
    parts: [{ name: 'Slack', value: 332, slot: 1 }, { name: 'Console', value: 177, slot: 2 }, { name: 'Scheduled workflows', value: 134, slot: 3 }],
  }))}
  ${sample('Ranked rows', 'Who or what has the most', rankBars({ label: 'Cost by team', rows: TEAMS, name: t => t.name, value: t => t.cost, format: money }))}
  ${sample('The shape of a figure', 'Next to the number it explains', html`<div class="specimen"><span class="small">Opened<br><span class="dim">14 days</span></span>${spark(OPENED, { label: 'Pull requests opened over 14 days' })}</div>
    <div class="specimen"><span class="small">Merged<br><span class="dim">14 days</span></span>${spark(MERGED, { label: 'Pull requests merged over 14 days' })}</div>`)}
</div>
<ol class="series-list" aria-label="Series colours, in the order they are given">${SERIES.map((name, i) => html`<li><i class="swatch series-${i + 1}"></i>${i + 1}, ${name}</li>`)}</ol>`;

// The element holds a line for a guide opened from a file, where a browser loads no modules.
const host = byId('chart-samples', HTMLElement);
host.replaceChildren();
render(samples, host);
