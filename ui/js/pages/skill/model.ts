import * as api from '../../api.js';
import { to } from '../../api.js';
import type { IntegrationView, McpConnector, SkillsSkill as Skill } from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { policyIdOf, policyCards } from '../../state.js';
import { safeId } from '../../format.js';
import { EVERYONE } from '../../lib/policy.js';
import { subjectView } from '../../parts/people.js';

/** One thing a skill can need: an integration of the catalogue, or a connector. */
export interface Need {
  name: string;
  href: string;
  connector?: boolean;
}

/** What a skill can need, by access-policy integration id. */
export type NeedCatalog = Map<string, Need>;

export const isBuiltin = (k: Skill) => k.kind === 'builtin';
export const isManaged = (k: Skill) => k.source === 'gitops';
export const skillApi = (id: string) => to('/api/skills/{id}', { id });
/** Console path of a skill; '' when its id is not a valid segment. */
export const skillPath = (id: string | undefined) => (safeId(id) ? '/ui/skill/' + id : '');

function inWords(views: { who: unknown; lead: unknown }[], more = 0) {
  const parts = more > 0 ? [...views, { who: `${more} more`, lead: `${more} more` }] : views;
  return parts.map((v, i) => html`${i === 0 ? nothing : i === parts.length - 1 ? ' and ' : ', '}${i === 0 ? v.lead : v.who}`);
}

/** The audience of a skill in a few words: an empty audience is every session, "*" the full members. */
export function audienceWords(audience: readonly string[] | null | undefined, most = 3) {
  const list = audience || [];
  if (!list.length) return { words: 'Every session', note: 'People, API keys and unattended runs' };
  const views = [...list.filter(a => a === EVERYONE), ...list.filter(a => a !== EVERYONE)].map(subjectView);
  return { words: inWords(views.slice(0, most), views.length - most), note: list.length === 1 && list[0] === EVERYONE ? 'Full members of the workspace' : '' };
}

/** What a skill can need, by access-policy integration id: the catalogue's integrations, and connectors as mcp:<id>. */
export function needCatalog(cards: readonly IntegrationView[] | null | undefined, connectors: readonly McpConnector[] | null | undefined) {
  const out: NeedCatalog = new Map();
  for (const [id, card] of policyCards(cards || [])) {
    const first = (cards || []).find(c => policyIdOf(c.id) === id);
    out.set(id, { name: card.name, href: `/ui/integrations?open=${encodeURIComponent(first ? first.id : id)}` });
  }
  for (const c of connectors || []) out.set(`mcp:${c.id}`, { name: c.name || 'Unnamed connector', href: `/ui/mcp?open=${encodeURIComponent(c.id)}`, connector: true });
  return out;
}

/** The names of the integrations a skill needs; one the catalogue does not hold keeps its id. */
export const needNames = (k: Skill, catalog: NeedCatalog) => (k.integrations || []).map(id => (catalog.get(id) || { name: id }).name);

/** Reads what the form's "Needs" choices are made of; a list that cannot be read leaves its part out. */
export async function loadNeedCatalog() {
  const [cards, connectors] = await Promise.all([api.settle(api.get('/api/integrations')), api.settle(api.get('/api/mcp'))]);
  return needCatalog(cards.data, connectors.data);
}
