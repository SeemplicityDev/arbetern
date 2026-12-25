import { html, nothing } from '../view.js';
import { ROLE_LABELS } from '../state.js';
import { own } from '../data.js';
import { EVERYONE } from '../lib/policy.js';
import '../elements/person.js';
import '../elements/time.js';

/** A principal by name; fallback is a name the caller already has. */
export const person = (id: string | null | undefined, fallback = '') => (id || fallback ? html`<arb-person person=${id || ''} fallback=${fallback || ''}></arb-person>` : nothing);

/** A round avatar with the principal's initials. */
export const face = (id: string | null | undefined, fallback = '', { group = false } = {}) => html`<arb-person class="avatar" face=${group ? 'group' : ''} person=${id || ''} fallback=${fallback || ''}></arb-person>`;

/** Avatars side by side, with those past most counted. */
export function faces(people: { id: string; name?: string; group?: boolean }[], most = 4) {
  const rest = people.length - most;
  return html`<span class="faces">${people.slice(0, most).map(p => face(p.id, p.name, { group: p.group }))}${rest > 0 ? html`<span class="avatar more" aria-label="and ${rest} more">+${rest}</span>` : nothing}</span>`;
}

/** An email address that breaks before its @ where a line is too short for it. */
export function address(text: string) {
  const at = String(text).indexOf('@');
  return at > 0 ? html`${text.slice(0, at)}<wbr>${text.slice(at)}` : text;
}

/** How long ago a moment was; none is shown when the moment is unset. */
export const ago = (iso: string | null | undefined, none = '') => html`<arb-time at=${iso || ''} none=${none}></arb-time>`;

const named = (who: unknown, kind: string) => ({ who, lead: who, kind });

/** How an access-policy subject reads: who inside a sentence, lead at the start of one, kind as the word for what it is. */
export function subjectView(subject: string): { who: unknown; lead: unknown; kind: string } {
  const text = String(subject || '');
  if (text === EVERYONE) return { who: 'everyone', lead: 'Everyone', kind: 'Full members of the workspace' };
  const at = text.indexOf(':');
  const kind = at < 0 ? '' : text.slice(0, at);
  const value = text.slice(at + 1);
  if (kind === 'group') return named(person(value), 'Slack group');
  if (kind === 'user') return named(person(value), 'Person');
  if (kind === 'email') return named(value, 'Email address');
  if (kind === 'domain') return { who: `anyone at ${value}`, lead: `Anyone at ${value}`, kind: 'Email domain' };
  if (kind === 'role') {
    const label = own(ROLE_LABELS, value);
    if (!label) return { who: `people with the role ${value}`, lead: `People with the role ${value}`, kind: 'Role' };
    const name = label[0];
    return { who: `${name.toLowerCase()}s`, lead: `${name}s`, kind: 'Role' };
  }
  if (kind === 'svc') return named(value, 'Service');
  return named(text, '');
}
