import * as api from '../api.js';
import { byId, escapeHtml, emptyHtml, errorHtml, fmtDateTime, timeAgo, plural, chipsHtml, factListHtml, safeId, keepOpen } from '../dom.js';
import { mayManage } from '../state.js';
import { openForm, formField, formValue, listValue, checkRow, changedFields, uiConfirm, uiError } from '../lib/dialog.js';
import { renderMarkdownDoc } from '../lib/markdown.js';
import { personHtml, subjectChipsHtml } from '../lib/people.js';
import { detailHeadHtml, gitopsApi, loadGitops, gitopsLineHtml, gitopsProblemsHtml, gitopsBannerHtml, sourceFileHtml, syncGitops } from '../lib/automation.js';

const OUTPUTS = { slack: 'Slack answers', chat: 'Console answers', workflow: 'Workflow runs', dashboard: 'Dashboard renders', project: 'Project sessions' };

const MANAGED_TAG = '<span class="tag gitops" title="Changed, disabled and deleted only in its file in git">managed via GitOps</span>';

const view = { ctx: null, skills: [], gitops: null, item: null };

const isBuiltin = s => s.kind === 'builtin';
const isManaged = s => s.source === 'gitops';
const skillApi = id => '/api/skills/' + encodeURIComponent(id);
const skillPath = id => '/ui/skill/' + id;

function firstLine(text, max) {
  const line = String(text || '').split('\n').map(l => l.trim().replace(/^[-•*#\s]+/, '')).find(Boolean) || '';
  return line.length > max ? line.slice(0, max - 1) + '…' : line;
}

function audienceHtml(s) {
  const audience = s.audience || [];
  return !audience.length || audience.includes('*') ? '<span class="tag">everyone</span>' : subjectChipsHtml(audience);
}

function stateTagsHtml(s) {
  if (isBuiltin(s)) return '<span class="tag">built-in</span>';
  return (s.enabled ? '<span class="tag workflow">enabled</span>' : '<span class="tag">disabled</span>') + (isManaged(s) ? MANAGED_TAG : '');
}

function manageHtml(s) {
  if (isBuiltin(s) || isManaged(s) || !mayManage('skills')) return '';
  const id = escapeHtml(s.id);
  return `<button class="btn-mini" type="button" data-action="skill-toggle" data-id="${id}">${s.enabled ? 'Disable' : 'Enable'}</button>`
    + `<button class="btn-mini" type="button" data-action="skill-edit" data-id="${id}">Edit</button>`
    + `<button class="btn-mini danger" type="button" data-action="skill-delete" data-id="${id}">Delete</button>`;
}

function originHtml(s) {
  if (isBuiltin(s)) return escapeHtml(s.source);
  if (isManaged(s) && s.source_ref) return sourceFileHtml(s.source_ref, s.source_ref.replace(/^[^:]*:/, ''));
  return s.created_by ? 'by ' + personHtml(s.created_by) : 'stored skill';
}

/* List */

function skillCard(s) {
  if (!safeId(s.id)) return '';
  const desc = s.description || firstLine(s.instructions, 120);
  const when = s.updated_at || s.created_at;
  const ints = s.integrations || [];
  return `<article class="card link${s.enabled ? '' : ' off'}">
      <div class="card-head">
        <div><div class="card-name" title="${escapeHtml(s.name)}"><a href="${skillPath(s.id)}">${escapeHtml(s.name)}</a></div><div class="card-sub">${originHtml(s)}</div></div>
      </div>
      <div class="card-desc">${escapeHtml(desc)}</div>
      <div class="card-scope start"><span class="scope-label">Offered to</span>${audienceHtml(s)}</div>
      ${ints.length ? `<div class="card-scope start"><span class="scope-label">Needs</span>${chipsHtml(ints)}</div>` : ''}
      <div class="card-foot">
        ${stateTagsHtml(s)}
        ${when ? `<span>updated ${escapeHtml(timeAgo(when))}</span>` : ''}
        <div class="actions"><a class="btn-mini" href="${skillPath(s.id)}">Open</a>${manageHtml(s)}</div>
      </div>
    </article>`;
}

function paintSkills() {
  const builtin = view.skills.filter(isBuiltin);
  const stored = view.skills.filter(s => !isBuiltin(s));
  const manage = mayManage('skills');
  byId('skills-gitops').innerHTML = gitopsLineHtml('skills', view.gitops);
  byId('skills-problems').innerHTML = gitopsProblemsHtml(view.gitops);
  byId('skills-stored-meta').textContent = stored.length ? plural(stored.length, 'skill') : '';
  byId('skills-builtin-meta').textContent = builtin.length ? plural(builtin.length, 'skill') : '';
  byId('skills-stored').innerHTML = stored.length ? stored.map(skillCard).join('')
    : emptyHtml(manage ? 'No stored skill yet. Write one to teach the assistant how your organisation does something.' : 'No stored skill yet.', true);
  byId('skills-builtin').innerHTML = builtin.length ? builtin.map(skillCard).join('') : emptyHtml('No built-in skill.', true);
}

function loadSkills(ctx) {
  return api.swr(['/api/skills', gitopsApi('skills')], ([r, gitops]) => {
    if (!ctx.alive()) return;
    if (r.error) { byId('skills-stored').innerHTML = errorHtml(r.error, 'The skills could not be listed.'); return; }
    view.skills = r.data || [];
    view.gitops = gitops.data || null;
    paintSkills();
  });
}

function loadInstructions(ctx) {
  return api.swr('/api/instructions', r => paintInstructions(ctx, r));
}

function paintInstructions(ctx, r) {
  if (!ctx.alive()) return;
  const el = byId('instructions');
  if (r.error) { el.innerHTML = errorHtml(r.error, 'The instructions could not be read.'); return; }
  const blocks = r.data.blocks || [];
  const output = r.data.output || {};
  const blockHtml = blocks.map(b => `<details class="instr" data-key="${escapeHtml(b.id)}"><summary><strong>${escapeHtml(b.title || b.id)}</strong><code>${escapeHtml(b.id)}</code></summary><div class="report proj-doc">${renderMarkdownDoc(b.body)}</div></details>`).join('');
  const outHtml = Object.keys(output).filter(k => output[k]).map(k => `<details class="instr" data-key="out-${escapeHtml(k)}"><summary><strong>${escapeHtml(OUTPUTS[k] || k)}</strong><code>${escapeHtml(k)}</code></summary><div class="report proj-doc">${renderMarkdownDoc(output[k])}</div></details>`).join('');
  byId('instructions-meta').textContent = plural(blocks.length, 'block');
  el.innerHTML = (blockHtml || emptyHtml('No instruction block.')) + (outHtml ? `<h3 class="sub-title">Added for where the answer goes</h3>${outHtml}` : '');
}

function renderList(ctx) {
  const manage = mayManage('skills');
  ctx.root.innerHTML = `<div class="page-head">
      <div>
        <h1 class="page-title">Skills and instructions</h1>
        <p class="page-desc">What every session is told, and the skills it can be offered on top. The planner picks the skills a request needs from those its asker is in the audience of.</p>
      </div>
      <div class="page-actions">${manage ? '<button class="btn-mini primary" type="button" data-action="skill-new">New skill</button>' : ''}</div>
    </div>
    ${manage ? '' : '<p class="page-note">Stored skills are managed by skill admins.</p>'}
    <div class="gitops-line" id="skills-gitops"></div>
    <div id="skills-problems"></div>
    <h2 class="group-title">Stored skills <small id="skills-stored-meta"></small></h2>
    <div class="cards" id="skills-stored"><div class="empty tall">Loading skills…</div></div>
    <h2 class="group-title">Built-in skills <small id="skills-builtin-meta"></small></h2>
    <div class="cards" id="skills-builtin"></div>
    <h2 class="group-title">Global instructions <small id="instructions-meta"></small></h2>
    <p class="page-note">Every session runs under these. They ship with arbetern and cannot be edited here.</p>
    <section class="panel" id="instructions">${emptyHtml('Loading…')}</section>`;
  ctx.every(30000, () => loadSkills(ctx));
  return Promise.all([loadSkills(ctx), loadInstructions(ctx)]);
}

/* Detail */

function paintDetail() {
  const s = view.item;
  const { root, title } = view.ctx;
  const when = s.updated_at || s.created_at;
  const ints = s.integrations || [];
  title(s.name);
  const head = detailHeadHtml({
    parent: 'skills', parentTitle: 'Skills and instructions', name: s.name, description: s.description,
    tags: stateTagsHtml(s) + `<span class="tag" title="skill id">${escapeHtml(s.id)}</span>`, actions: manageHtml(s),
  });
  const facts = [
    ['Offered to', `<div class="tool-chips">${audienceHtml(s)}</div>`],
    ['Needs', ints.length ? `<div class="tool-chips">${chipsHtml(ints)}</div>` : 'no integration'],
    s.created_by ? ['Created by', personHtml(s.created_by)] : null,
    when ? ['Updated', escapeHtml(fmtDateTime(when))] : null,
    isBuiltin(s) ? ['Ships as', `<code>${escapeHtml(s.source)}</code>`] : null,
  ].filter(Boolean);
  keepOpen(root, () => {
    root.innerHTML = head + (isManaged(s) ? gitopsBannerHtml('skills', view.gitops, s) : '') + `<div class="session-grid">
        <div class="session-main">
          <article class="report">${renderMarkdownDoc(s.instructions)}</article>
          <details class="panel prompt-panel" data-key="source"><summary>Source text</summary><pre class="prompt">${escapeHtml(s.instructions)}</pre></details>
        </div>
        <aside class="session-side"><section class="panel"><h2>Skill</h2>${factListHtml(facts)}</section></aside>
      </div>`;
  });
}

async function loadDetail(ctx, polled) {
  const [r, gitops] = await Promise.all([api.settle(api.get(skillApi(ctx.params.id))), loadGitops('skills')]);
  if (!ctx.alive()) return;
  // A repaint drops the text a reader has selected, so a poll that brings nothing new paints nothing.
  if (polled && (r.error || (r.data === view.item && gitops === view.gitops))) return;
  if (r.error) {
    ctx.root.innerHTML = `<div class="page-head"><div><div class="crumbs"><a href="/ui/skills">Skills and instructions</a></div><h1 class="page-title">Skill</h1></div></div>`
      + errorHtml(r.error, r.error.status === 404 ? 'There is no such skill.' : 'The skill could not be read.');
    return;
  }
  view.item = r.data;
  view.gitops = gitops;
  paintDetail();
}

/* Changes */

function show(saved) {
  if (view.item) {
    view.item = saved;
    paintDetail();
    return;
  }
  view.skills = view.skills.map(s => (s.id === saved.id ? saved : s));
  paintSkills();
}

function skillForm(s) {
  const isNew = !s;
  const ctx = view.ctx;
  const read = () => ({
    name: formValue('f-name'),
    description: formValue('f-desc'),
    instructions: byId('f-instructions').value.trim(),
    audience: listValue('f-audience'),
    integrations: listValue('f-integrations'),
    enabled: byId('f-enabled').checked,
  });
  openForm({
    title: isNew ? 'New skill' : 'Edit skill',
    subtitle: isNew ? 'Offered to the sessions of the people you name' : s.name,
    saveLabel: isNew ? 'Create skill' : 'Save changes',
    html: formField('Name', `<input class="form-input" id="f-name" maxlength="80" value="${escapeHtml(s ? s.name : '')}" placeholder="Incident write-ups">`)
      + formField('Description', `<input class="form-input" id="f-desc" maxlength="240" value="${escapeHtml(s ? s.description || '' : '')}" placeholder="One line on when this applies">`, 'The planner reads this to decide whether a request needs the skill.')
      + formField('Instructions', `<textarea class="form-textarea" id="f-instructions" placeholder="Write the instructions exactly as the assistant should read them.">${escapeHtml(s ? s.instructions : '')}</textarea>`, 'Plain text or Markdown.')
      + formField('Audience', `<textarea class="form-textarea short" id="f-audience" spellcheck="false" autocapitalize="off" placeholder="*">${escapeHtml(s ? (s.audience || []).join('\n') : '')}</textarea>`,
        'One subject a line: <code>*</code>, <code>group:S0123456789</code>, <code>user:U0123456789</code>, <code>email:a@example.com</code> or <code>domain:example.com</code>. Empty offers it to everyone.')
      + formField('Integrations', `<textarea class="form-textarea short" id="f-integrations" spellcheck="false" autocapitalize="off" placeholder="github">${escapeHtml(s ? (s.integrations || []).join('\n') : '')}</textarea>`,
        'Integration ids the skill needs, one a line (a connector is <code>mcp:&lt;id&gt;</code>). It is only offered to a session that can reach them.')
      + checkRow('f-enabled', !s || s.enabled, 'Enabled'),
    onSave: async () => {
      const body = isNew ? read() : changedFields(before, read());
      if (!body) return;
      const saved = isNew ? await api.post('/api/skills', body) : await api.patch(skillApi(s.id), body);
      if (!ctx.alive()) return;
      if (isNew) ctx.go(skillPath(saved.id));
      else show(saved);
    },
  });
  const before = read();
}

const find = id => (view.item ? [view.item] : view.skills).find(s => s.id === id);

export default {
  render(ctx) {
    view.ctx = ctx;
    view.item = null;
    if (!ctx.params.id) return renderList(ctx);
    ctx.every(30000, () => loadDetail(ctx, true));
    return loadDetail(ctx);
  },

  actions: {
    'gitops-sync': (el, e, ctx) => syncGitops('skills', el, ctx.alive, () => (view.item ? loadDetail(ctx) : loadSkills(ctx))),
    'skill-new': () => skillForm(null),
    'skill-edit': el => { const s = find(el.dataset.id); if (s) skillForm(s); },
    async 'skill-toggle'(el, e, ctx) {
      const s = find(el.dataset.id);
      if (!s) return;
      el.disabled = true;
      let saved = s;
      try { saved = await api.patch(skillApi(s.id), { enabled: !s.enabled }); } catch (err) { await uiError('The skill was not changed', err); }
      if (ctx.alive()) show(saved);
    },
    async 'skill-delete'(el, e, ctx) {
      const s = find(el.dataset.id);
      if (!s || !(await uiConfirm('Sessions stop being offered it immediately.', { title: `Delete “${s.name}”?`, tone: 'danger', okLabel: 'Delete' }))) return;
      try { await api.del(skillApi(s.id)); } catch (err) { await uiError('The skill was not deleted', err); return; }
      if (!ctx.alive()) return;
      if (view.item) { ctx.go('/ui/skills'); return; }
      view.skills = view.skills.filter(x => x.id !== s.id);
      paintSkills();
    },
  },
};
