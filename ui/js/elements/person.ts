import { nameOf, onNames, isPersonId } from '../lib/people.js';
import { initialsOf } from '../format.js';

/** A person, group or service by name, which may arrive after the element is drawn. Attributes: person, fallback, face. */
class PersonElement extends HTMLElement {
  static observedAttributes = ['person', 'fallback', 'face'];

  #stop: (() => void) | null = null;

  connectedCallback() {
    this.#stop = onNames(ids => { if (ids.includes(this.getAttribute('person') || '')) this.#show() });
    this.#show();
  }

  disconnectedCallback() {
    if (this.#stop) this.#stop();
    this.#stop = null;
  }

  attributeChangedCallback() {
    if (this.isConnected) this.#show();
  }

  #show() {
    const id = this.getAttribute('person') || '';
    const fallback = this.getAttribute('fallback') || '';
    const name = id ? nameOf(id, fallback) : fallback;
    if (this.hasAttribute('face')) {
      const known = !isPersonId(id) || name !== 'Someone';
      const text = this.getAttribute('face') === 'group' ? '#' : known ? initialsOf(name) : '?';
      if (this.textContent !== text) this.textContent = text;
      this.title = name;
      this.setAttribute('role', 'img');
      this.setAttribute('aria-label', name);
    } else if (this.textContent !== name) {
      const at = name.indexOf('@');
      if (at > 0) this.replaceChildren(name.slice(0, at), document.createElement('wbr'), name.slice(at));
      else this.textContent = name;
    }
  }
}

customElements.define('arb-person', PersonElement);
