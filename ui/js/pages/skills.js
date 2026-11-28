import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, timeAgo, plural, chipsHtml } from '../dom.js';
import { hasRole } from '../state.js';
import { openForm, formField, formValue, listValue, checkRow, uiConfirm, uiError } from '../lib/dialog.js';
import { renderMarkdownDoc } from '../lib/markdown.js';

const OUTPUTS = { slack: 'Slack answers', chat: 'Console answers', workflow: 'Workflow runs', dashboard: 'Dashboard renders', project: 'Project sessions' };

const view = { skills: [], ctx: null };

const isLegacy = s => (s.legacy_agents || []).length > 0 && !(s.audience || []).length;

function firstLine(text, max) {
  const line = String(text || '').split('\n').map(l => l.trim().replace(/^[-•*#\s]+/, '')).find(Boolean) || '';
  return line.length > max ? line.slice(0, max - 1) + '…' : line;
}

function audienceHtml(s) {
  if (s.kind === 'builtin') return '<span class="tag">offered to everyone</span>';
  if (isLegacy(s)) return '<span class="tag warn">offered to nobody yet</span>';
  const a = s.audience || [];
  if (!a.length || a.includes('*')) return '<span class="tag">offered to everyone</span>';
  return chipsHtml(a);
}

function skillCard(s) {
  const custom = s.kind !== 'builtin';
  const manage = custom && hasRole('automation_admin');
  const legacy = custom && isLegacy(s);
  const desc = s.description || (custom ? firstLine(s.instructions, 120) : '');
  const when = s.updated_at || s.created_at;
  const sub = custom ? (s.created_by ? 'by ' + s.created_by : 'stored skill') : (s.source || 'built in');
  const id = escapeHtml(s.id);
  const ints = s.integrations || [];
  return `<article class="card${!custom || s.enabled ? '' : ' off'}">
      <div class="card-head">
        <div><div class="card-name" title="${escapeHtml(s.name)}">${escapeHtml(s.name)}</div><div class="card-sub">${escapeHtml(sub)}</div></div>
        <div class="card-scope">${audienceHtml(s)}</div>
      </div>
      ${desc ? `<div class="card-desc">${escapeHtml(desc)}</div>` : ''}
      ${legacy ? `<div class="card-note">This skill was written for named agents (${escapeHtml(s.legacy_agents.join(', '))}) and has no audience, so it is not offered to anyone yet. ${manage ? 'Set its audience to put it back in use.' : 'An automation admin can set its audience.'}</div>` : ''}
      ${ints.length ? `<div class="card-scope start"><span class="scope-label">Needs</span>${chipsHtml(ints)}</div>` : ''}
      <details><summary>Instructions</summary><pre>${escapeHtml(s.instructions)}</pre></details>
      <div class="card-foot">
        <span class="tag ${custom ? (s.enabled ? 'workflow' : '') : 'gitops'}">${custom ? (s.enabled ? 'enabled' : 'disabled') : 'built-in'}</span>
        ${custom && when ? `<span>updated ${escapeHtml(timeAgo(when))}</span>` : ''}
        ${manage ? `<div class="actions">
          ${legacy ? `<button class="btn-mini primary" type="button" data-action="skill-edit" data-id="${id}">Set audience</button>` : ''}
          <button class="btn-mini" type="button" data-action="skill-toggle" data-id="${id}">${s.enabled ? 'Disable' : 'Enable'}</button>
          ${legacy ? '' : `<button class="btn-mini" type="button" data-action="skill-edit" data-id="${id}">Edit</button>`}
          <button class="btn-mini danger" type="button" data-action="skill-delete" data-id="${id}">Delete</button>
        </div>` : ''}
      </div>
    </article>`;
}

function paintSkills() {
  const builtin = view.skills.filter(s => s.kind === 'builtin');
  const stored = view.skills.filter(s => s.kind !== 'builtin');
  const manage = hasRole('automation_admin');
  byId('skills-stored-meta').textContent = stored.length ? plural(stored.length, 'skill') : '';
  byId('skills-builtin-meta').textContent = builtin.length ? plural(builtin.length, 'skill') : '';
  byId('skills-stored').innerHTML = stored.length ? stored.map(skillCard).join('')
    : emptyHtml(manage ? 'No stored skill yet. Write one to teach the assistant how your organisation does something.' : 'No stored skill yet.', true);
  byId('skills-builtin').innerHTML = builtin.length ? builtin.map(skillCard).join('') : emptyHtml('No built-in skill.', true);
}

async function loadSkills(ctx) {
  const r = await api.settle(api.get('/api/skills'));
  if (!ctx.alive()) return;
  if (r.error) { byId('skills-stored').innerHTML = errorHtml(r.error, 'The skills could not be listed.'); return; }
  view.skills = r.data || [];
  paintSkills();
}

async function loadInstructions(ctx) {
  const el = byId('instructions');
  const r = await api.settle(api.cached('/api/instructions', 60000));
  if (!ctx.alive()) return;
  if (r.error) { el.innerHTML = errorHtml(r.error, 'The instructions could not be read.'); return; }
  const blocks = r.data.blocks || [];
  const output = r.data.output || {};
  const blockHtml = blocks.map(b => `<details class="instr" data-key="${escapeHtml(b.id)}"><summary><strong>${escapeHtml(b.title || b.id)}</strong><code>${escapeHtml(b.id)}</code></summary><div class="rich">${renderMarkdownDoc(b.body)}</div></details>`).join('');
  const outHtml = Object.keys(output).filter(k => output[k]).map(k => `<details class="instr" data-key="out-${escapeHtml(k)}"><summary><strong>${escapeHtml(OUTPUTS[k] || k)}</strong><code>${escapeHtml(k)}</code></summary><div class="rich">${renderMarkdownDoc(output[k])}</div></details>`).join('');
  byId('instructions-meta').textContent = plural(blocks.length, 'block');
  el.innerHTML = (blockHtml || emptyHtml('No instruction block.')) + (outHtml ? `<h3 class="sub-title">Added for where the answer goes</h3>${outHtml}` : '');
}

function skillForm(s) {
  const isNew = !s;
  const legacy = s && isLegacy(s);
  openForm({
    title: isNew ? 'New skill' : legacy ? 'Set the audience' : 'Edit skill',
    subtitle: isNew ? 'Offered to the sessions of the people you name' : s.name,
    saveLabel: isNew ? 'Create skill' : 'Save changes',
    html: (legacy ? `<div class="detail-banner">Written for the agents <strong>${escapeHtml(s.legacy_agents.join(', '))}</strong>, which no longer exist. Name who it is for; <code>*</code> offers it to everyone.</div>` : '')
      + formField('Name', `<input class="form-input" id="f-name" maxlength="80" value="${escapeHtml(s ? s.name : '')}" placeholder="Incident write-ups">`)
      + formField('Description', `<input class="form-input" id="f-desc" maxlength="240" value="${escapeHtml(s ? s.description || '' : '')}" placeholder="One line on when this applies">`, 'The planner reads this to decide whether a request needs the skill.')
      + formField('Instructions', `<textarea class="form-textarea" id="f-instructions" placeholder="Write the instructions exactly as the assistant should read them.">${escapeHtml(s ? s.instructions : '')}</textarea>`, 'Plain text or Markdown.')
      + formField('Audience', `<textarea class="form-textarea short" id="f-audience" spellcheck="false" autocapitalize="off" placeholder="*">${escapeHtml(s ? (s.audience || []).join('\n') : '')}</textarea>`,
        `One subject a line: <code>*</code>, <code>group:S0123456789</code>, <code>user:U0123456789</code>, <code>email:a@example.com</code> or <code>domain:example.com</code>. ${legacy ? 'Required for this skill.' : 'Empty offers it to everyone.'}`)
      + formField('Integrations', `<textarea class="form-textarea short" id="f-integrations" spellcheck="false" autocapitalize="off" placeholder="github">${escapeHtml(s ? (s.integrations || []).join('\n') : '')}</textarea>`,
        'Integration ids the skill needs, one a line (a connector is <code>mcp:&lt;id&gt;</code>). It is only offered to a session that can reach them.')
      + checkRow('f-enabled', !s || s.enabled, 'Enabled'),
    onSave: async () => {
      const body = {
        name: formValue('f-name'),
        description: formValue('f-desc'),
        instructions: byId('f-instructions').value.trim(),
        audience: listValue('f-audience'),
        integrations: listValue('f-integrations'),
        enabled: byId('f-enabled').checked,
      };
      if (legacy && !body.audience.length) throw new Error('Name an audience: * offers the skill to everyone.');
      if (isNew) await api.post('/api/skills', body);
      else await api.patch('/api/skills/' + encodeURIComponent(s.id), body);
      await loadSkills(view.ctx);
    },
  });
}

const find = id => view.skills.find(s => s.id === id);

export default {
  render(ctx) {
    view.ctx = ctx;
    const manage = hasRole('automation_admin');
    ctx.root.innerHTML = `<div class="page-head">
        <div>
          <h1 class="page-title">Skills and instructions</h1>
          <p class="page-desc">What every session is told, and the skills it can be offered on top. The planner picks the skills a request needs from those its asker is in the audience of.</p>
        </div>
        <div class="page-actions">${manage ? '<button class="btn-mini primary" type="button" data-action="skill-new">New skill</button>' : ''}</div>
      </div>
      ${manage ? '' : '<p class="page-note">Stored skills are managed by automation admins.</p>'}
      <h2 class="group-title">Stored skills <small id="skills-stored-meta"></small></h2>
      <div class="cards" id="skills-stored"><div class="empty tall">Loading skills…</div></div>
      <h2 class="group-title">Built-in skills <small id="skills-builtin-meta"></small></h2>
      <div class="cards" id="skills-builtin"></div>
      <h2 class="group-title">Global instructions <small id="instructions-meta"></small></h2>
      <p class="page-note">Every session runs under these. They ship with arbetern and cannot be edited here.</p>
      <section class="panel" id="instructions">${emptyHtml('Loading…')}</section>`;
    return Promise.all([loadSkills(ctx), loadInstructions(ctx)]);
  },

  actions: {
    'skill-new': () => skillForm(null),
    'skill-edit': el => { const s = find(el.dataset.id); if (s) skillForm(s); },
    async 'skill-toggle'(el) {
      const s = find(el.dataset.id);
      if (!s) return;
      try { await api.patch('/api/skills/' + encodeURIComponent(s.id), { enabled: !s.enabled }); } catch (err) { await uiError('The skill was not changed', err); }
      await loadSkills(view.ctx);
    },
    async 'skill-delete'(el) {
      const s = find(el.dataset.id);
      if (!s || !(await uiConfirm('Sessions stop being offered it immediately.', { title: `Delete “${s.name}”?`, tone: 'danger', okLabel: 'Delete' }))) return;
      try { await api.del('/api/skills/' + encodeURIComponent(s.id)); } catch (err) { await uiError('The skill was not deleted', err); }
      await loadSkills(view.ctx);
    },
  },
};
