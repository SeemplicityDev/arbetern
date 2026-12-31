import * as api from '../../api.js';
import type { SkillsSkill as Skill } from '../../api.gen.js';
import { html, nothing } from '../../view.js';
import { checkedOf } from '../../dom.js';
import { EVERYONE, subjectOf } from '../../lib/policy.js';
import { openSheet } from '../../lib/sheet.js';
import { textField, textArea, checkField, listOf, changedFields, textOf, tickOf } from '../../parts/fields.js';
import { subjectView } from '../../parts/people.js';
import { skillApi } from './model.js';
import type { ReachCatalog } from '../../lib/integrations.js';

type AudienceMode = 'all' | 'members' | 'listed';

interface Fields {
  name: string;
  description: string;
  instructions: string;
  enabled: boolean;
}

/** What the form sends for a skill. */
export interface SkillBody {
  name: string;
  description: string;
  instructions: string;
  audience: string[];
  integrations: string[];
  enabled: boolean;
}

interface NeedOption {
  id: string;
  name: string;
}

const MAX_INSTRUCTION_BYTES = 16 << 10;
const AUDIENCE_HINTS: Record<AudienceMode, string> = {
  all: 'People and guests, API keys, workflows and dashboards can all be offered it, and every project’s work order carries it.',
  members: 'Guests, API keys, workflows and dashboards are not offered it.',
  listed: 'Nobody else is offered it, and neither are API keys, workflows and dashboards.',
};

const plainText = (text: string) => String(text || '').replace(/\r\n?/g, '\n').trim();

function needOptions(catalog: ReachCatalog, current: readonly string[] | undefined): NeedOption[] {
  const known = [...catalog].map(([id, c]) => ({ id, name: c.connector ? `${c.name} (connector)` : c.name, connector: !!c.connector }))
    .sort((a, b) => Number(a.connector) - Number(b.connector) || a.name.localeCompare(b.name));
  const missing = (current || []).filter(id => !catalog.has(id)).map(id => ({ id, name: `${id} (not in the catalogue)` }));
  return [...known, ...missing];
}

/** Opens the form of a new skill (null) or of the one given; onSaved gets the server's answer, or null when it sent none. */
export function openSkillForm(skill: Skill | null, { catalog, onSaved }: { catalog: ReachCatalog; onSaved: (saved: Skill | null, sent: SkillBody) => void }) {
  const isNew = !skill;
  const e: Partial<Skill> = skill || { enabled: true };
  const audience = e.audience || [];
  const listed = audience.filter(a => a !== EVERYONE);
  const draft: { mode: AudienceMode; kept: Set<string>; add: string; needs: Set<string> } = {
    mode: !audience.length ? 'all' : audience.includes(EVERYONE) ? 'members' : 'listed',
    kept: new Set(listed),
    add: '',
    needs: new Set(e.integrations || []),
  };
  const offered = needOptions(catalog, e.integrations);
  const half = Math.ceil(offered.length / 2);

  const audienceOf = (): string[] => {
    if (draft.mode === 'all') return [];
    const out = [...listed.filter(a => draft.kept.has(a)), ...listOf(draft.add).map(subjectOf)];
    if (draft.mode === 'members') out.push(EVERYONE);
    return [...new Set(out)].sort();
  };
  const read = (values: Fields): SkillBody => ({
    name: values.name, description: values.description, instructions: plainText(values.instructions),
    audience: audienceOf(), integrations: offered.filter(o => draft.needs.has(o.id)).map(o => o.id).sort(), enabled: values.enabled,
  });
  const before = skill ? read({ name: skill.name || '', description: skill.description || '', instructions: skill.instructions, enabled: !!skill.enabled }) : null;

  const choice = (value: AudienceMode, label: string) => html`<label class="check"><input type="radio" name="offered" value=${value} .checked=${draft.mode === value}
    @change=${() => { draft.mode = value; sheet.redraw() }}><span>${label}</span></label>`;
  const need = (o: NeedOption) => html`<label class="check"><input type="checkbox" .checked=${draft.needs.has(o.id)}
    @change=${(ev: Event) => { if (checkedOf(ev)) draft.needs.add(o.id); else draft.needs.delete(o.id) }}><span>${o.name}</span></label>`;

  const sheet = openSheet({
    title: isNew ? 'New skill' : 'Edit skill',
    note: isNew ? 'Instructions the planner adds to a session when its request needs them.' : e.name || e.id,
    saveLabel: isNew ? 'Create skill' : 'Save changes',
    wide: true,
    view: () => html`
      ${textField({ name: 'name', label: 'Name', value: e.name || '', maxlength: 80, required: true, placeholder: 'Incident write-ups' })}
      ${textField({ name: 'description', label: 'Description', value: e.description || '', maxlength: 240, placeholder: 'One line on when this applies', hint: 'The planner reads this to decide whether a request needs the skill.' })}
      ${textArea({ name: 'instructions', label: 'Instructions', value: e.instructions || '', rows: 14, required: true, placeholder: 'Write the instructions exactly as the assistant should read them.', hint: 'Plain text or Markdown.' })}
      <fieldset class="form-row choices">
        <legend class="field-label">Offered to</legend>
        ${choice('all', 'Every session, also those of API keys, workflows and dashboards')}
        ${choice('members', 'Everyone: every full member of the workspace')}
        ${choice('listed', 'Only the people and groups listed')}
        <p class="field-hint small dim">${AUDIENCE_HINTS[draft.mode]}</p>
      </fieldset>
      ${draft.mode === 'all' ? nothing : html`
        ${listed.length ? html`<fieldset class="form-row checks">
          <legend class="field-label">${draft.mode === 'members' ? 'Also offered to' : 'Listed now'}</legend>
          ${listed.map(a => {
            const v = subjectView(a);
            return html`<label class="check"><input type="checkbox" .checked=${draft.kept.has(a)}
              @change=${(ev: Event) => { if (checkedOf(ev)) draft.kept.add(a); else draft.kept.delete(a) }}><span>${v.lead}${v.kind ? html` <span class="dim">${v.kind}</span>` : nothing}</span></label>`;
          })}
          <p class="field-hint small dim">Untick one to stop offering the skill to it.</p>
        </fieldset>` : nothing}
        ${textArea({
          name: 'add', label: draft.mode === 'members' ? 'Add guests or people outside the workspace' : 'Add people or groups', value: draft.add, rows: 3, code: true,
          onInput: value => { draft.add = value },
          hint: 'One a line: an email address, an email domain, or a Slack group or user id, or a Slack link to one.',
        })}`}
      <fieldset class="form-row checks">
        <legend class="field-label">Needs</legend>
        ${offered.length ? html`<div class="form-pair"><div>${offered.slice(0, half).map(need)}</div><div>${offered.slice(half).map(need)}</div></div>` : html`<p class="small dim">No integrations could be listed.</p>`}
        <p class="field-hint small dim">The skill is only offered to a session whose access can read every one that is ticked, and a session that loads it has their tools at hand. Leave out what the skill can do without: the session looks those tools up.</p>
      </fieldset>
      ${checkField({ name: 'enabled', label: 'Enabled', checked: e.enabled !== false, hint: 'Off keeps the skill, and offers it to no session.' })}`,
    async save(values) {
      const body = read({ name: textOf(values, 'name'), description: textOf(values, 'description'), instructions: textOf(values, 'instructions'), enabled: tickOf(values, 'enabled') });
      if (!body.name) throw new Error('Give the skill a name.');
      if (!body.instructions) throw new Error('Write the instructions.');
      const size = new TextEncoder().encode(body.instructions).length;
      if (size > MAX_INSTRUCTION_BYTES) throw new Error(`The instructions take ${size.toLocaleString('en-US')} bytes. They can be ${MAX_INSTRUCTION_BYTES.toLocaleString('en-US')} at most.`);
      if (draft.mode === 'listed' && !body.audience.length) throw new Error('List at least one person or group, or offer the skill to every session.');
      const changes = before ? changedFields(before, body) : body;
      if (!changes) return undefined;
      const saved = skill ? await api.patch(skillApi(skill.id), changes) : await api.post('/api/skills', body);
      return () => onSaved(saved || null, body);
    },
  });
}
