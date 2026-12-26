import { byId } from '../js/dom.js';
import { drawPartSample, drawPartSamples } from './part-samples.js';

// Each element holds a line for a guide opened from a file, where a browser loads no modules.
drawPartSamples(byId('part-samples', HTMLElement));
drawPartSample(byId('theme-picker-sample', HTMLElement), 'picker');
