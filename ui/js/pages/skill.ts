import * as api from '../api.js';
import type { ApiError } from '../api.js';
import type { GitOpsAnswer, SkillsSkill as Skill } from '../api.gen.js';
import type { PageContext } from '../router.js';
import { html, nothing, trusted } from '../view.js';
import { mayManage } from '../state.js';
import { fmtDateTime, hasTime } from '../format.js';
import { EVERYONE } from '../lib/policy.js';
import { loadGitops } from '../lib/automation.js';
import { renderMarkdownDoc } from '../lib/markdown.js';
import { act, toast } from '../lib/toast.js';
import { mark } from '../parts/marks.js';
import { pageHead, sectionHead, facts, fold } from '../parts/layout.js';
import { loading, couldNotLoad, message } from '../parts/states.js';
import { confirmer } from '../parts/confirm.js';
import type { Confirmer } from '../parts/confirm.js';
import { managedNote, sourceFile } from '../parts/gitops.js';
import { person, subjectView } from '../parts/people.js';
import { isBuiltin, isManaged, skillApi } from './skill/model.js';
import { loadReachCatalog, reachCatalog } from '../lib/integrations.js';
import type { ReachCatalog } from '../lib/integrations.js';
import { openSkillForm } from './skill/form.js';

const POLL_MS = 30000;
const DELETE_NOTE = 'Sessions stop being offered it immediately. You cannot undo it.';

interface State {
  item: Skill | null;
  error: ApiError | null;
  gitops: GitOpsAnswer | null;
  catalog: ReachCatalog;
  showSource: boolean;
}

interface Handlers {
  reload: () => void;
  toggleSource: () => void;
  edit: () => Promise<void>;
  toggle: () => Promise<void>;
  remove: () => void;
}

function audienceView(k: Skill) {
  const list = k.audience || [];
  if (!list.length) {
    return html`<p class="lead">Every session</p>
      <p class="small dim">People and guests, API keys, workflows and dashboards can all be offered it.${isBuiltin(k) ? '' : ' Every project’s work order carries it too.'}</p>`;
  }
  const sorted = [...list.filter(a => a === EVERYONE), ...list.filter(a => a !== EVERYONE)];
  return html`<dl class="facts names">${sorted.map(a => {
    const v = subjectView(a);
    return html`<dt>${v.lead}</dt><dd class="dim">${v.kind}</dd>`;
  })}</dl>
    <p class="small dim">${list.includes(EVERYONE) ? 'Guests are offered it only when they are listed here. ' : 'Nobody else is offered it. '}API keys, workflows and dashboards are not offered it; a project gets it only when it names it.</p>`;
}

function needsView(k: Skill, catalog: ReachCatalog) {
  const ids = k.integrations || [];
  if (!ids.length) return html`<p class="small dim">No integration. It is offered whatever a session can reach.</p>`;
  return html`<ul class="needs">${ids.map(id => {
    const known = catalog.get(id);
    return html`<li>${known ? html`<a href=${known.href}>${known.name}</a>${known.connector ? html`<span class="dim">Connector</span>` : nothing}` : html`<span class="code wrap">${id}</span><span class="dim">Not in the catalogue</span>`}</li>`;
  })}</ul>
    <p class="small dim">A session is offered the skill only when its access can read ${ids.length === 1 ? 'it' : 'all of them'}.</p>`;
}

function pageView(s: State, on: Handlers) {
  const back = { href: '/ui/skills', label: 'All skills' };
  if (s.error) {
    const gone = s.error.status === 404;
    return html`${pageHead({ title: 'Skill', back })}${couldNotLoad({
      title: gone ? 'There is no such skill' : 'The skill could not be read', error: gone ? null : s.error,
      note: gone ? 'It may have been deleted, or its address mistyped.' : 'Sessions are still offered their skills.', retry: gone ? undefined : on.reload,
    })}`;
  }
  const k = s.item;
  if (!k) return html`${pageHead({ title: 'Skill', back })}${loading('the skill', 3)}`;
  const manage = !isBuiltin(k) && !isManaged(k) && mayManage('skills');
  const actions = manage ? html`<button type="button" class="button" @click=${on.edit}>Edit</button>
    <button type="button" class="button" @click=${act(on.toggle, 'The skill was not changed.')}>${k.enabled ? 'Disable' : 'Enable'}</button>` : undefined;
  return html`${pageHead({ title: k.name || k.id, note: k.description, actions, back })}
    ${isBuiltin(k)
      ? message({ kind: 'lock', title: 'Built in', note: 'It ships with arbetern, so it cannot be changed, disabled or deleted here.' })
      : html`<div class="status-block">${mark(k.enabled ? 'done' : 'paused')}<div><h2 class="type-row">${k.enabled ? 'Enabled' : 'Disabled'}</h2>
        <p class="small">${k.enabled ? 'The planner adds it to a session of its audience when the request needs it.' : 'No session is offered it until it is enabled again.'}</p></div></div>`}
    ${isManaged(k) ? managedNote('skills', s.gitops, k) : nothing}
    <section class="instructions" aria-labelledby="instructions-title">
      ${sectionHead('Instructions', null, { id: 'instructions-title' })}
      <div class="prose">${trusted(renderMarkdownDoc(k.instructions || ''))}</div>
      ${fold({ open: s.showSource, text: 'Source text', onToggle: on.toggleSource })}
      ${s.showSource ? html`<pre class="output mono as-written source-text" tabindex="0">${k.instructions || ''}</pre>` : nothing}
    </section>`;
}

function paneView(s: State, on: Handlers, confirm: Confirmer) {
  const k = s.item;
  if (!k) return nothing;
  const manage = !isBuiltin(k) && !isManaged(k) && mayManage('skills');
  return html`<section aria-labelledby="offered-title">
      ${sectionHead('Offered to', null, { id: 'offered-title' })}
      ${audienceView(k)}
    </section>
    <section aria-labelledby="needs-title">
      ${sectionHead('Needs', null, { id: 'needs-title' })}
      ${needsView(k, s.catalog)}
    </section>
    <section aria-labelledby="about-title">
      ${sectionHead('About', null, { id: 'about-title' })}
      ${facts([
        ['Kind', isBuiltin(k) ? 'Built in' : isManaged(k) ? 'Stored, kept in git' : 'Stored, made in the console'],
        ['Kept in', isManaged(k) && k.source_ref ? sourceFile(k.source_ref) : null],
        ['Ships as', isBuiltin(k) && k.source ? html`<span class="code wrap">${k.source}</span>` : null],
        ['Made by', k.created_by ? person(k.created_by) : null],
        ['Created', hasTime(k.created_at) ? fmtDateTime(k.created_at) : null],
        ['Updated', hasTime(k.updated_at) && k.updated_at !== k.created_at ? fmtDateTime(k.updated_at) : null],
        ['Skill ID', html`<span class="code wrap">${k.id}</span>`],
      ])}
    </section>
    ${manage ? (confirm.isOpen('delete') ? confirm.view('delete') : html`<div class="actions end"><button type="button" class="button danger" @click=${on.remove}>Delete skill</button></div>`) : nothing}`;
}

export default {
  mount(ctx: PageContext) {
    const s: State = { item: null, error: null, gitops: null, catalog: new Map(), showSource: false };
    const id = ctx.params.id || '';
    const confirm = confirmer(() => draw());

    const draw = () => ctx.render(html`<main class="page">${pageView(s, on)}</main>
      ${s.item ? html`<aside class="pane" aria-label="About this skill">${paneView(s, on, confirm)}</aside>` : nothing}`);

    async function load(quiet = false) {
      const [item, gitops] = await Promise.all([api.settle(api.get(skillApi(id))), loadGitops('skills')]);
      if (!ctx.alive()) return;
      if (item.error) {
        if (quiet && s.item) return;
        s.error = item.error;
        s.item = null;
      } else {
        // A repaint drops the text a reader has selected, so a poll that brings nothing new paints nothing.
        if (quiet && item.data === s.item && gitops === s.gitops) return;
        s.item = item.data;
        s.error = null;
        ctx.title(item.data.name || item.data.id);
      }
      s.gitops = gitops;
      draw();
    }

    // A write answers with the skill as it is now; when the answer is not one, the skill is read again.
    function adopt(saved: Skill | null) {
      if (!ctx.alive()) return;
      if (saved && saved.id === id) {
        s.item = saved;
        ctx.title(saved.name || saved.id);
        draw();
      } else {
        load(true);
      }
    }

    const on: Handlers = {
      reload: () => load(),
      toggleSource: () => { s.showSource = !s.showSource; draw() },
      async edit() {
        const k = s.item;
        const catalog = await loadReachCatalog();
        if (!ctx.alive() || !k) return;
        openSkillForm(k, { catalog, onSaved: (saved, sent) => { toast(`${sent.name} was saved`); adopt(saved) } });
      },
      async toggle() {
        const k = s.item;
        if (!k) return;
        const saved = await api.patch(skillApi(k.id), { enabled: !k.enabled });
        toast(`${k.name || k.id} was ${k.enabled ? 'disabled' : 'enabled'}`);
        adopt(saved);
      },
      remove() {
        const k = s.item;
        if (!k) return;
        confirm.ask('delete', {
          title: `Delete ${k.name || k.id}?`, note: DELETE_NOTE, yes: 'Delete skill', failed: 'The skill was not deleted.',
          run: async () => {
            await api.del(skillApi(k.id));
            toast(`${k.name || k.id} was deleted`);
            ctx.go('/ui/skills');
          },
        });
      },
    };

    api.swr(['/api/integrations', '/api/mcp'], ([cards, connectors]) => {
      if (!ctx.alive()) return;
      s.catalog = reachCatalog(cards.data, connectors.data);
      draw();
    });
    ctx.every(POLL_MS, () => load(true));
    draw();
    return load();
  },
};
