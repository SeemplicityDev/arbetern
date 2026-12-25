import { unsafeHTML } from './vendor/lit-html/directives/unsafe-html.js';

export { html, svg, render, nothing } from './vendor/lit-html/lit-html.js';
export { repeat } from './vendor/lit-html/directives/repeat.js';
export { live } from './vendor/lit-html/directives/live.js';
export { ref, createRef } from './vendor/lit-html/directives/ref.js';
export { ifDefined } from './vendor/lit-html/directives/if-defined.js';
export { keyed } from './vendor/lit-html/directives/keyed.js';
export { classMap } from './vendor/lit-html/directives/class-map.js';

/** Markup the console built itself and already escaped, such as rendered Markdown. Text from the API never goes here. */
export const trusted = (markup: string) => unsafeHTML(markup);
