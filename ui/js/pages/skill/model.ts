import { to } from '../../api.js';
import type { SkillsSkill as Skill } from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { safeId } from '../../format.js';
import type { ReachCatalog } from '../../lib/integrations.js';
import { EVERYONE } from '../../lib/policy.js';
import { subjectView } from '../../parts/people.js';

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

/** The names of the integrations a skill needs; one the catalogue does not hold keeps its id. */
export const needNames = (k: Skill, catalog: ReachCatalog) => (k.integrations || []).map(id => (catalog.get(id) || { name: id }).name);
