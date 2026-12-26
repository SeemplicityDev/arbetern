// The stand-in comes first: the console's modules read the theme as they load.
import { announce } from './theme-shim.js';
import { drawChartSample } from '../../ui/design/chart-samples.js';
import { drawPartSample } from '../../ui/design/part-samples.js';

declare global {
  interface Window {
    Arbetern: { drawChartSample: typeof drawChartSample; drawPartSample: typeof drawPartSample };
  }
}

window.Arbetern = { drawChartSample, drawPartSample };

// The bundle runs before a preview's markup is read.
const start = () => {
  document.querySelectorAll<HTMLElement>('[data-chart]').forEach(host => drawChartSample(host, host.dataset.chart ?? ''));
  document.querySelectorAll<HTMLElement>('[data-part]').forEach(host => drawPartSample(host, host.dataset.part ?? ''));
  announce();
};
if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
else start();
