import { byId } from '../js/dom.js';
import { drawChartSamples } from './chart-samples.js';

// The element holds a line for a guide opened from a file, where a browser loads no modules.
drawChartSamples(byId('chart-samples', HTMLElement));
