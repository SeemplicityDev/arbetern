import { hasTime, timeAgo, fmtDateTime } from '../format.js';

const TICK_MS = 30000;
const shown = new Set<TimeElement>();
let timer = 0;

function tick() {
  shown.forEach(el => el.show());
}

/** How long ago a moment was, kept current while it is on screen; the full date and time are its title. */
class TimeElement extends HTMLElement {
  static observedAttributes = ['at'];

  connectedCallback() {
    shown.add(this);
    if (!timer) timer = setInterval(tick, TICK_MS);
    this.show();
  }

  disconnectedCallback() {
    shown.delete(this);
    if (!shown.size) {
      clearInterval(timer);
      timer = 0;
    }
  }

  attributeChangedCallback() {
    if (this.isConnected) this.show();
  }

  show() {
    const at = this.getAttribute('at') || '';
    const text = hasTime(at) ? timeAgo(at) : this.getAttribute('none') || '';
    if (this.textContent !== text) this.textContent = text;
    this.title = hasTime(at) ? fmtDateTime(at) : '';
  }
}

customElements.define('arb-time', TimeElement);
