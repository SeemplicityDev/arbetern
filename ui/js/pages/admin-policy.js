import * as api from '../api.js';
import { byId, $$, escapeHtml, emptyHtml, errorHtml, fmtInt, timeAgo, hasTime, plural } from '../dom.js';
import { state, ROLE_LABELS, policyCards } from '../state.js';
import { logoHtml } from '../lib/logos.js';
import { openForm, formField, formValue, checkRow, uiConfirm } from '../lib/dialog.js';
import { runAsText, PROJECT_RUN_AS } from '../lib/automation.js';
import { nameOf, personHtml, loadNames, subjectId } from '../lib/people.js';
import {
  EVERYONE, fact, partsOf, subjectIn, serviceIn, factsOf, subjectsOf, servicesOf, integrationsOf, dropSubject, dropService,
  channelsOf, setChannels, diff, rebase, docOf, subjectOf, serviceError,
} from '../lib/policy.js';

const ROLES = Object.keys(ROLE_LABELS).filter(role => role !== 'access_admin');
const LEVELS = { read: 'read', write: 'read and write' };
const LEVEL_LEGEND = 'R read · W write, which includes read';
const DERIVED_MODES = ['off', 'shadow', 'enforce'];
const KIND_ORDER = [EVERYONE, 'domain', 'group', 'email', 'user'];
const KIND_NAMES = { group: 'Slack group', user: 'Slack user', email: 'email', domain: 'email domain' };
const CHANGE_ORDER = ['service', 'use', 'role', 'start', 'grant', 'reach', 'owner', 'channel', 'confirm', 'derived'];

const ed = { ctx: null, base: null, before: null, facts: null, columns: [], info: null, showAll: false, fresh: '' };

function usageOf(workflows, dashboards, projects) {
  const usage = new Map();
  const add = (service, what) => {
    if (!service) return;
    const u = usage.get(service) || { workflow: 0, dashboard: 0, project: 0 };
    u[what]++;
    usage.set(service, u);
  };
  for (const w of workflows || []) add(runAsText(w), 'workflow');
  for (const d of dashboards || []) add(runAsText(d), 'dashboard');
  for (const p of projects || []) add(p.run_as || PROJECT_RUN_AS, 'project');
  return usage;
}

function infoOf(catalog, cards, connectors, usage) {
  const tools = new Map();
  for (const t of (catalog && catalog.tools) || []) {
    if (!tools.has(t.integration)) tools.set(t.integration, []);
    tools.get(t.integration).push(t);
  }
  const merged = policyCards(cards);
  const known = new Map([...merged].map(([id, c]) => [id, { name: c.name, note: c.configured ? '' : 'not set up' }]));
  for (const c of connectors || []) known.set('mcp:' + c.id, { name: c.name, note: c.enabled ? '' : 'disabled' });
  for (const [id, name] of Object.entries((catalog && catalog.labels) || {})) if (!known.has(id)) known.set(id, { name, note: '' });
  const described = new Map();
  for (const c of merged.values()) for (const t of c.tools) if (t.description) described.set(t.name, t.description);
  const groups = catalog && Array.isArray(catalog.groups) ? catalog.groups : null;
  return { tools, known, described, groups, groupById: new Map((groups || []).map(g => [g.id, g])), usage };
}

function subjectLabel(s) {
  if (s === EVERYONE) return ['Everyone', 'every full member'];
  const kind = s.slice(0, s.indexOf(':'));
  const value = s.slice(kind.length + 1);
  const group = kind === 'group' ? ed.info.groupById.get(value) : null;
  if (group) return [group.name, group.handle ? '@' + group.handle : KIND_NAMES.group];
  if (kind === 'user') return [nameOf(value), KIND_NAMES.user];
  return [value, KIND_NAMES[kind] || kind];
}

const usersIn = subjects => subjects.filter(s => s.startsWith('user:')).map(subjectId);

const who = s => subjectLabel(s)[0];
const kindOf = s => (s === EVERYONE ? EVERYONE : s.slice(0, s.indexOf(':')));
const intName = id => (ed.info.known.get(id) || {}).name || id;

function audiences() {
  return [...new Set([...ed.columns, ...subjectsOf(ed.facts)])]
    .sort((a, b) => KIND_ORDER.indexOf(kindOf(a)) - KIND_ORDER.indexOf(kindOf(b)) || who(a).localeCompare(who(b)));
}

function integrationRows() {
  const named = new Set([...integrationsOf(ed.before), ...integrationsOf(ed.facts)]);
  const ids = new Set([...ed.info.tools.keys(), ...ed.info.known.keys(), ...named]);
  return [...ids].map(id => {
    const known = ed.info.known.get(id);
    const tools = ed.info.tools.get(id) || [];
    const note = tools.length ? '' : known ? known.note || 'no tools' : 'unknown';
    return { id, name: intName(id), note, tools, named: named.has(id) };
  }).sort((a, b) => !!a.note - !!b.note || a.name.localeCompare(b.name));
}

function usageText(service) {
  const u = ed.info.usage.get(service);
  return u ? Object.entries(u).filter(([, n]) => n).map(([what, n]) => plural(n, what)).join(' · ') : '';
}

function metaHtml(doc) {
  const when = hasTime(doc.updated_at) ? `saved ${escapeHtml(timeAgo(doc.updated_at))}${doc.updated_by ? ' by ' + personHtml(doc.updated_by) : ''}` : 'never saved from the console';
  return `Version ${fmtInt(doc.version)} · ${when}`;
}

function note(kind, html) {
  const el = byId('policy-note');
  if (!el) return;
  el.className = 'policy-note' + (kind ? ' ' + kind : '');
  el.innerHTML = html || '';
}

function setFact(k, value) {
  if (value === undefined || value === false || value === '') ed.facts.delete(k);
  else ed.facts.set(k, value);
}

/* Matrix */

function matrixHtml(id, columns, groups) {
  return `<div class="matrix-wrap" id="${id}"><table class="matrix">
      <thead><tr><td class="m-corner"></td>${columns.map(c => c.head).join('')}</tr></thead>
      ${groups.map(g => `<tbody>
        <tr class="m-group"><th colspan="${columns.length + 1}" scope="rowgroup"><span>${escapeHtml(g.title)}${g.legend ? `<small>${escapeHtml(g.legend)}</small>` : ''}</span></th></tr>
        ${g.rows.map(r => `<tr><th scope="row">${r.head}</th>${columns.map(c => `<td>${r.cell(c.key)}</td>`).join('')}</tr>`).join('')}
      </tbody>`).join('')}
    </table></div>`;
}

function columnHead(key, name, sub, action, nameHtml = escapeHtml(name)) {
  return `<th scope="col" class="m-col${ed.fresh === key ? ' fresh' : ''}" title="${escapeHtml(key)}">
      <span class="m-name">${nameHtml}</span><span class="m-sub">${escapeHtml(sub)}</span>
      <button type="button" class="m-x" data-action="${action}" data-key="${escapeHtml(key)}" aria-label="${escapeHtml('Remove ' + name)}" title="Remove">&times;</button>
    </th>`;
}

const rowHead = (titleHtml, sub) => `<span class="m-row">${titleHtml}${sub ? `<small>${escapeHtml(sub)}</small>` : ''}</span>`;

function intCellHtml(id, title) {
  const name = intName(id);
  return `<span class="int-cell"${title ? ` title="${escapeHtml(title)}"` : ''}>${logoHtml(id)}<span>${escapeHtml(name)}</span>${name === id ? '' : `<code>${escapeHtml(id)}</code>`}</span>`;
}

function integrationHead(r) {
  const names = write => r.tools.filter(t => !!t.write === write).map(t => t.name).join(', ');
  const title = [names(false) && 'Reads: ' + names(false), names(true) && 'Writes: ' + names(true)].filter(Boolean).join('\n');
  return intCellHtml(r.id, title) + (r.note ? `<span class="tag${r.note === 'unknown' ? ' warn' : ''}">${escapeHtml(r.note)}</span>` : '');
}

function boxHtml(k, label) {
  return `<input type="checkbox" data-change="policy-fact" data-fact="${escapeHtml(k)}" aria-label="${escapeHtml(label)}"${ed.facts.has(k) ? ' checked' : ''}>`;
}

function levelHtml(k, holder, target) {
  const level = ed.facts.get(k);
  const box = (which, title, label, on, off) => `<label title="${title}"><input type="checkbox" data-change="policy-level" data-level="${which}" data-fact="${escapeHtml(k)}" aria-label="${escapeHtml(label)}"${on ? ' checked' : ''}${off ? ' disabled' : ''}>${which === 'read' ? 'R' : 'W'}</label>`;
  return `<span class="rw">${box('read', 'Read', `${holder} may read ${target}`, !!level, level === 'write')}${box('write', 'Write, which includes read', `${holder} may write to ${target}`, level === 'write', false)}</span>`;
}

function peopleHtml(subjects, services, rows) {
  if (!subjects.length) return emptyHtml('No audience yet, so nobody may use the assistant. Add one, such as your email domain, then tick what it may do.', true);
  const columns = subjects.map(s => {
    const [name, sub] = subjectLabel(s);
    const user = s.startsWith('user:') ? subjectId(s) : '';
    return { key: s, head: columnHead(s, name, sub, 'policy-subject-remove', user ? personHtml(user, name) : undefined) };
  });
  const groups = [
    { title: 'Assistant', rows: [{ head: rowHead('Use the assistant', 'Without it nothing below applies'), cell: s => boxHtml(fact.use(s), `${who(s)} may use the assistant`) }] },
    { title: 'Console roles', rows: ROLES.map(role => ({ head: rowHead(escapeHtml(ROLE_LABELS[role][0]), ROLE_LABELS[role][1]), cell: s => boxHtml(fact.role(role, s), `${who(s)}: ${ROLE_LABELS[role][0]}`) })) },
  ];
  if (services.length) {
    groups.push({ title: 'Start runs', legend: 'Run now and Render, without changing anything', rows: services.map(name => ({
      head: rowHead(`<code>${escapeHtml(name)}</code>`, usageText(name) || 'nothing runs as it'),
      cell: s => boxHtml(fact.start(name, s), `${who(s)} may start ${name} runs`),
    })) });
  }
  groups.push({ title: 'Integrations', legend: LEVEL_LEGEND, rows: rows.map(r => ({ head: integrationHead(r), cell: s => levelHtml(fact.grant(r.id, s), who(s), r.name) })) });
  return matrixHtml('policy-people', columns, groups);
}

function servicesHtml(services, rows) {
  const undeclared = [...ed.info.usage.keys()].filter(name => !services.includes(name)).sort();
  const warn = undeclared.length ? `<div class="detail-banner warn"><strong>Runs name ${undeclared.length === 1 ? 'a service' : 'services'} the policy does not declare; they fail until it is added.</strong>
      <ul class="warn-list">${undeclared.map(name => `<li><code>${escapeHtml(name)}</code> ${escapeHtml(usageText(name))} <button type="button" class="btn-mini" data-action="policy-service-add" data-key="${escapeHtml(name)}">Add</button></li>`).join('')}</ul></div>` : '';
  if (!services.length) return warn + emptyHtml('No service yet. Workflows, dashboards and projects each run as one.', true);
  const columns = services.map(name => ({ key: name, head: columnHead(name, name, usageText(name) || 'nothing runs as it', 'policy-service-remove') }));
  const owner = name => {
    const k = fact.owner(name);
    return `<input class="m-input" data-input="policy-owner" data-fact="${escapeHtml(k)}" value="${escapeHtml(ed.facts.get(k) || '')}" maxlength="200" aria-label="${escapeHtml('Owner of ' + name)}">`;
  };
  const channels = name => `<input class="m-input" data-input="policy-channels" data-key="${escapeHtml(name)}" value="${escapeHtml(channelsOf(ed.facts, name).join(', '))}" maxlength="400" placeholder="any" autocapitalize="characters" spellcheck="false" aria-label="${escapeHtml('Slack channels ' + name + ' may post in')}">`;
  const groups = [
    { title: 'Service', rows: [
      { head: rowHead('Owner', 'Free text for whoever reads the policy'), cell: owner },
      { head: rowHead('Slack channels', 'Channel ids it may post in, comma-separated; empty means any'), cell: channels },
    ] },
    { title: 'Integrations', legend: LEVEL_LEGEND, rows: rows.map(r => ({ head: integrationHead(r), cell: name => levelHtml(fact.reach(name, r.id), name, r.name) })) },
  ];
  return warn + matrixHtml('policy-services', columns, groups);
}

/* Confirmations and derived checks */

function toolBox(name, tag) {
  const k = fact.confirm(name);
  return `<label class="check-row" title="${escapeHtml(ed.info.described.get(name) || '')}"><input type="checkbox" data-change="policy-fact" data-fact="${escapeHtml(k)}"${ed.facts.has(k) ? ' checked' : ''}><code>${escapeHtml(name)}</code>${tag ? `<span class="tag">${escapeHtml(tag)}</span>` : ''}</label>`;
}

function strayTag(name) {
  for (const tools of ed.info.tools.values()) {
    const t = tools.find(x => x.name === name);
    if (t) return t.write ? 'asks anyway' : 'a read, never asks';
  }
  return 'not offered here';
}

const namedIn = (kind, facts) => [...facts.keys()].map(partsOf).filter(p => p[0] === kind).map(p => p[1]);

function confirmHtml() {
  const choosable = new Set();
  const groups = [...ed.info.tools].map(([id, tools]) => {
    const writes = tools.filter(t => t.write).sort((a, b) => a.name.localeCompare(b.name));
    const pick = writes.filter(t => !t.confirm);
    const always = writes.filter(t => t.confirm);
    pick.forEach(t => choosable.add(t.name));
    return { name: intName(id), html: writes.length ? `<div class="policy-ask"><div class="policy-ask-head">${logoHtml(id)}<span>${escapeHtml(intName(id))}</span></div>
        ${pick.map(t => toolBox(t.name)).join('')}
        ${always.length ? `<div class="policy-ask-always">Always ask: ${always.map(t => `<code>${escapeHtml(t.name)}</code>`).join(' ')}</div>` : ''}</div>` : '' };
  }).filter(g => g.html).sort((a, b) => a.name.localeCompare(b.name));
  const stray = [...new Set([...namedIn('confirm', ed.before), ...namedIn('confirm', ed.facts)])].filter(name => !choosable.has(name)).sort();
  if (stray.length) groups.push({ html: `<div class="policy-ask"><div class="policy-ask-head"><span>Other entries</span></div>${stray.map(name => toolBox(name, strayTag(name))).join('')}</div>` });
  return groups.length ? `<div class="policy-asks">${groups.map(g => g.html).join('')}</div>` : emptyHtml('This deployment offers no write tool.');
}

function derivedHtml() {
  const ids = [...new Set([...namedIn('derived', ed.before), ...namedIn('derived', ed.facts)])].sort();
  if (!ids.length) return '';
  return `<section class="panel"><h2>Derived checks</h2>
      <p class="panel-note">Whether a person must also hold the access in the integration itself. Enforce on an integration without such a check denies every call to it.</p>
      <table class="data-table"><tbody>${ids.map(id => {
        const k = fact.derived(id);
        const mode = ed.facts.get(k) || '';
        return `<tr><td>${intCellHtml(id)}</td>
          <td><select class="form-input m-select" data-change="policy-derived" data-fact="${escapeHtml(k)}" aria-label="${escapeHtml('Derived check on ' + intName(id))}">${['', ...DERIVED_MODES].map(m => `<option value="${m}"${m === mode ? ' selected' : ''}>${m || 'not set'}</option>`).join('')}</select></td></tr>`;
      }).join('')}</tbody></table></section>`;
}

/* Changes */

const levelText = v => (v ? LEVELS[v] : 'no access');
const arrow = (from, to) => `<span class="chg-from">${escapeHtml(from)}</span> → <span class="chg-to">${escapeHtml(to)}</span>`;

function opHtml(op) {
  const [kind, a, b] = partsOf(op.key);
  const on = op.to !== undefined;
  const svc = `Service <code>${escapeHtml(a)}</code>`;
  switch (kind) {
    case 'use': return `<b>${escapeHtml(who(a))}</b> ${on ? 'may use' : 'may no longer use'} the assistant`;
    case 'role': return `<b>${escapeHtml(who(b))}</b> ${on ? 'becomes' : 'is no longer'} ${escapeHtml((ROLE_LABELS[a] || [a])[0].toLowerCase())}`;
    case 'start': return `<b>${escapeHtml(who(b))}</b> ${on ? 'may start' : 'may no longer start'} <code>${escapeHtml(a)}</code> runs`;
    case 'grant': return `<b>${escapeHtml(who(b))}</b> on ${escapeHtml(intName(a))}: ${arrow(levelText(op.from), levelText(op.to))}`;
    case 'service': return `${svc} ${on ? 'added' : 'removed'}`;
    case 'reach': return `${svc} on ${escapeHtml(intName(b))}: ${arrow(levelText(op.from), levelText(op.to))}`;
    case 'owner': return `${svc} owner: ${arrow(op.from || 'none', op.to || 'none')}`;
    case 'channel': return `${svc} Slack channel <code>${escapeHtml(b)}</code> ${on ? 'added' : 'removed'}`;
    case 'confirm': return `<code>${escapeHtml(a)}</code> ${on ? 'asks to confirm first' : 'no longer asks to confirm'}`;
    case 'derived': return `Derived check on ${escapeHtml(intName(a))}: ${arrow(op.from || 'not set', op.to || 'not set')}`;
  }
  return escapeHtml(op.key);
}

function changeLines() {
  const left = new Set(subjectsOf(ed.facts));
  const gone = subjectsOf(ed.before).filter(s => !left.has(s));
  const goneServices = servicesOf(ed.before).filter(name => !ed.facts.has(fact.service(name)));
  const lines = gone.map(s => [0, `<b>${escapeHtml(who(s))}</b> loses every permission`]);
  for (const op of diff(ed.before, ed.facts)) {
    const kind = partsOf(op.key)[0];
    if (gone.includes(subjectIn(op.key)) || (kind !== 'service' && goneServices.includes(serviceIn(op.key)))) continue;
    lines.push([CHANGE_ORDER.indexOf(kind), opHtml(op)]);
  }
  return lines.sort((a, b) => a[0] - b[0]).map(([, html]) => html);
}

function paintChanges() {
  const box = byId('policy-changes');
  if (!box) return;
  const lines = changeLines();
  box.hidden = !lines.length;
  byId('policy-changes-count').textContent = plural(lines.length, 'unsaved change');
  byId('policy-changes-list').innerHTML = lines.map(html => `<li>${html}</li>`).join('');
  byId('policy-save').disabled = !lines.length;
  byId('policy-discard').disabled = !lines.length;
}

function paint() {
  const el = byId('policy-editor');
  if (!el) return;
  const scroll = $$('.matrix-wrap', el).map(w => [w.id, w.scrollLeft, w.scrollTop]);
  const subjects = audiences();
  const services = servicesOf(ed.facts).sort();
  const rows = integrationRows();
  const hidden = rows.filter(r => r.note && !r.named).length;
  const shown = rows.filter(r => !r.note || r.named || ed.showAll);
  el.innerHTML = `${hidden ? `<label class="check-row policy-toggle"><input type="checkbox" data-change="policy-show-all"${ed.showAll ? ' checked' : ''}> Show the ${plural(hidden, 'integration')} not offered here</label>` : ''}
    <section class="panel">
      <h2>People and groups <small>${plural(subjects.length, 'audience')}</small><span class="h2-actions"><button type="button" class="btn-mini" data-action="policy-subject-add">Add audience</button></span></h2>
      <p class="panel-note">Tick what each audience may do; anything left blank is denied. Everyone is every full member of the workspace. Guests, bots and people from other workspaces only match an email or Slack user audience.</p>
      ${peopleHtml(subjects, services, shown)}
    </section>
    <section class="panel">
      <h2>Service principals <small>${plural(services.length, 'service')}</small><span class="h2-actions"><button type="button" class="btn-mini" data-action="policy-service-add">Add service</button></span></h2>
      <p class="panel-note">Workflow runs, dashboard renders and project rounds act as a service and reach exactly what is ticked for it. Nobody is asked to confirm a service's writes.</p>
      ${servicesHtml(services, shown)}
    </section>
    <section class="panel">
      <h2>Confirm first <small>${plural(namedIn('confirm', ed.facts).length, 'tool')} added</small></h2>
      <p class="panel-note">Writes that wait for the asker's approval in Slack or on the session page, on top of the tools that always ask.</p>
      ${confirmHtml()}
    </section>
    ${derivedHtml()}`;
  for (const [id, left, top] of scroll) {
    const wrap = byId(id);
    if (wrap) { wrap.scrollLeft = left; wrap.scrollTop = top; }
  }
  const fresh = el.querySelector('.m-col.fresh');
  if (fresh) fresh.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  ed.fresh = '';
  byId('policy-meta').innerHTML = metaHtml(ed.base);
  paintChanges();
}

function adopt(doc, ops, keepColumns) {
  ed.base = doc;
  ed.before = factsOf(doc);
  const r = rebase(ed.before, ops);
  ed.facts = r.facts;
  ed.columns = [...new Set([...subjectsOf(ed.before), ...(keepColumns ? ed.columns : [])])];
  return r.skipped;
}

function skippedHtml(version, skipped) {
  return `<strong>Version ${fmtInt(version)} is loaded with your changes on top, except these, which it changed differently.</strong>
    <ul class="warn-list">${skipped.map(op => `<li>${opHtml(op)}</li>`).join('')}</ul>`;
}

function load(ctx) {
  const urls = ['/api/access/policy', '/api/access/catalog', '/api/integrations', '/api/mcp', '/api/workflows', '/api/dashboards'];
  if (state.settings.projects) urls.push('/api/projects');
  return api.swr(urls, results => {
    if (!ctx.alive()) return;
    show(results);
    const doc = results[0].data;
    if (doc) repaintNamed([...usersIn(subjectsOf(factsOf(doc))), doc.updated_by]);
  });
}

function repaintNamed(ids) {
  loadNames(ids).then(named => {
    const el = byId('policy-editor');
    if (named && ed.ctx.alive() && el && !el.contains(document.activeElement)) paint();
  });
}

function show([doc, catalog, cards, connectors, workflows, dashboards, projects = { data: [] }]) {
  if (doc.error) {
    byId('policy-editor').innerHTML = errorHtml(doc.error, doc.error.status === 403 ? 'The server refused: the access policy is for access admins.' : 'The access policy could not be read.');
    return;
  }
  ed.info = infoOf(catalog.data, cards.data, connectors.data, usageOf(workflows.data, dashboards.data, projects.data));
  const skipped = adopt(doc.data, ed.facts ? diff(ed.before, ed.facts) : [], true);
  paint();
  const missing = [['the tool catalogue', catalog], ['the integrations', cards], ['the connectors', connectors], ['the workflows', workflows], ['the dashboards', dashboards], ['the projects', projects]]
    .filter(([, r]) => r.error).map(([what]) => what);
  if (skipped.length) note('conflict', skippedHtml(doc.data.version, skipped));
  else if (missing.length) note('', `Not loaded: ${escapeHtml(missing.join(', '))}. Names, tools or run counts may be missing below.`);
}

/** The access-policy editor: checkboxes for each audience and each service, saved back as the policy document. */
export function renderPolicy(ctx, root) {
  ed.ctx = ctx;
  root.innerHTML = `<div class="policy-bar">
      <div class="policy-state">
        <span id="policy-meta"></span>
        <details class="policy-changes" id="policy-changes" hidden><summary id="policy-changes-count"></summary><ul id="policy-changes-list"></ul></details>
      </div>
      <div class="actions">
        <button type="button" class="btn-mini" id="policy-discard" data-action="policy-discard" disabled>Discard</button>
        <button type="button" class="btn-mini primary" id="policy-save" data-action="policy-save" disabled>Save policy</button>
      </div>
    </div>
    <div class="policy-note" id="policy-note"></div>
    <div id="policy-editor">${emptyHtml('Loading…', true)}</div>`;
  return load(ctx);
}

/* Forms */

function groupChips(present) {
  const groups = (ed.info.groups || []).filter(g => !present.has('group:' + g.id));
  if (!groups.length) return '<span class="muted small">Every Slack group is already an audience.</span>';
  return groups.map(g => `<button type="button" class="chip" data-action="chip-toggle" data-id="${escapeHtml(g.id)}" title="${escapeHtml([g.handle && '@' + g.handle, plural(g.members, 'member')].filter(Boolean).join(' · '))}">${escapeHtml(g.name)}</button>`).join('');
}

function audienceForm() {
  const present = new Set(audiences());
  const hint = ed.info.groups
    ? 'One a line: an email address, which matches that person even as a guest; an email domain, which matches every full member with an address there; or a Slack user id.'
    : 'One a line: an email address, an email domain, or a Slack group or user id, or a Slack link to one. Slack groups could not be listed here.';
  openForm({
    title: 'Add audiences',
    subtitle: 'Each one becomes a column of checkboxes',
    saveLabel: 'Add',
    html: (present.has(EVERYONE) ? '' : checkRow('f-everyone', false, 'Everyone: every full member of the workspace'))
      + (ed.info.groups ? formField('Slack groups', `<input class="search-input" type="search" placeholder="Search groups" data-input="policy-group-search" aria-label="Search Slack groups"><div class="chip-select group-pick" id="f-groups">${groupChips(present)}</div>`) : '')
      + formField('People and domains', '<textarea class="form-textarea short" id="f-subjects" spellcheck="false" autocapitalize="off" placeholder="someone@example.com"></textarea>', hint),
    onSave: () => {
      const picked = $$('#f-groups .chip.on').map(chip => 'group:' + chip.dataset.id);
      if (byId('f-everyone') && byId('f-everyone').checked) picked.unshift(EVERYONE);
      const lines = byId('f-subjects').value.split('\n').map(line => line.trim()).filter(Boolean);
      lines.forEach((line, i) => {
        try {
          picked.push(subjectOf(line));
        } catch (err) {
          throw new Error(lines.length > 1 ? `Line ${i + 1}: ${err.message}` : err.message);
        }
      });
      const added = [...new Set(picked)].filter(s => !present.has(s));
      if (!added.length) throw new Error('Pick or type an audience that is not a column yet.');
      ed.columns.push(...added);
      ed.fresh = added[0];
      paint();
      repaintNamed(usersIn(added));
    },
  });
}

function serviceForm(name) {
  const declared = new Set(servicesOf(ed.facts));
  const undeclared = [...ed.info.usage.keys()].filter(n => !declared.has(n)).sort();
  openForm({
    title: 'Add service',
    subtitle: 'A principal for work nobody is present for',
    saveLabel: 'Add',
    html: formField('Name', `<input class="form-input" id="f-service" value="${escapeHtml(name)}" placeholder="reports" maxlength="127" autocapitalize="off" spellcheck="false">`,
      `A workflow or dashboard runs as its run_as, else its label; a project as its run_as, else <code>${PROJECT_RUN_AS}</code>.`)
      + (undeclared.length ? formField('Named by runs, not declared yet', `<div class="chip-select">${undeclared.map(n => `<button type="button" class="chip" data-action="policy-service-pick" data-key="${escapeHtml(n)}" title="${escapeHtml(usageText(n))}">${escapeHtml(n)}</button>`).join('')}</div>`) : '')
      + formField('Owner', '<input class="form-input" id="f-owner" maxlength="200" placeholder="Team or person">', 'Free text for whoever reads the policy.'),
    onSave: () => {
      const n = formValue('f-service');
      const problem = serviceError(n) || (declared.has(n) ? `${n} is already a service.` : '');
      if (problem) throw new Error(problem);
      ed.facts.set(fact.service(n), true);
      setFact(fact.owner(n), formValue('f-owner'));
      ed.fresh = n;
      paint();
    },
  });
}

/* Actions */

async function save(el) {
  const ctx = ed.ctx;
  el.disabled = true;
  note('', 'Saving…');
  try {
    const saved = await api.put('/api/access/policy', { ...docOf(ed.base, ed.facts), version: ed.base.version });
    if (!ctx.alive()) return;
    adopt(saved, [], false);
    paint();
    note('ok', `Saved as version ${fmtInt(saved.version)}.`);
  } catch (err) {
    if (!ctx.alive()) return;
    paintChanges();
    if (err.status === 409) {
      note('conflict', `<strong>Not saved: someone else saved the policy after you loaded version ${fmtInt(ed.base.version)}.</strong>
        <span>Reload it to put your changes on top of theirs. Where they changed the same permission, theirs stays and yours is listed.</span>
        <button type="button" class="btn-mini primary" data-action="policy-rebase">Reload and keep my changes</button>`);
    } else if (err.status === 400) {
      note('error', `<strong>The server refused this policy.</strong><span>${escapeHtml(err.message)}</span>`);
    } else if (err.status === 403) {
      note('error', `<strong>Not saved: you may not change the policy.</strong><span>${escapeHtml(err.message)}</span>`);
    } else {
      note('error', `<strong>Not saved.</strong><span>${escapeHtml(err.message)}</span>`);
    }
  }
}

export const policyActions = {
  'policy-fact': el => { setFact(el.dataset.fact, el.checked || undefined); paintChanges(); },
  'policy-level': el => {
    const level = el.checked ? el.dataset.level : el.dataset.level === 'write' ? 'read' : undefined;
    setFact(el.dataset.fact, level);
    const [read, write] = el.closest('.rw').querySelectorAll('input');
    read.checked = !!level;
    read.disabled = level === 'write';
    write.checked = level === 'write';
    paintChanges();
  },
  'policy-owner': el => { setFact(el.dataset.fact, el.value.trim()); paintChanges(); },
  'policy-channels': el => { setChannels(ed.facts, el.dataset.key, el.value); paintChanges(); },
  'policy-derived': el => { setFact(el.dataset.fact, el.value); paintChanges(); },
  'policy-show-all': el => { ed.showAll = el.checked; paint(); },
  'policy-subject-add': () => audienceForm(),
  'policy-group-search': el => {
    const q = el.value.trim().toLowerCase();
    $$('#f-groups .chip').forEach(chip => { chip.hidden = !!q && !(chip.textContent + ' ' + chip.title).toLowerCase().includes(q); });
  },
  async 'policy-subject-remove'(el) {
    const s = el.dataset.key;
    const held = [...ed.facts.keys()].filter(k => subjectIn(k) === s).length;
    if (held && !(await uiConfirm(`It loses ${plural(held, 'permission')} once you save.`, { title: `Remove ${who(s)}?`, tone: 'danger', okLabel: 'Remove' }))) return;
    dropSubject(ed.facts, s);
    ed.columns = ed.columns.filter(x => x !== s);
    paint();
  },
  'policy-service-add': el => serviceForm(el.dataset.key || ''),
  'policy-service-pick': el => { byId('f-service').value = el.dataset.key; },
  async 'policy-service-remove'(el) {
    const name = el.dataset.key;
    const used = usageText(name);
    const message = used ? `${used} run as it; their runs fail once you save, until it is added again.` : 'Nothing runs as it. It leaves the policy once you save.';
    if (!(await uiConfirm(message, { title: `Remove the service ${name}?`, tone: 'danger', okLabel: 'Remove' }))) return;
    dropService(ed.facts, name);
    paint();
  },
  async 'policy-discard'() {
    if (!(await uiConfirm('The editor goes back to the stored policy.', { title: 'Discard your changes?', tone: 'danger', okLabel: 'Discard' }))) return;
    ed.facts = new Map(ed.before);
    ed.columns = subjectsOf(ed.before);
    note('', '');
    paint();
  },
  'policy-save': save,
  async 'policy-rebase'() {
    const ctx = ed.ctx;
    const ops = diff(ed.before, ed.facts);
    const r = await api.settle(api.get('/api/access/policy'));
    if (!ctx.alive()) return;
    if (r.error) { note('error', `<strong>The stored policy could not be read.</strong><span>${escapeHtml(r.error.message)}</span>`); return; }
    const skipped = adopt(r.data, ops, true);
    paint();
    if (skipped.length) note('conflict', skippedHtml(r.data.version, skipped));
    else note('ok', `Version ${fmtInt(r.data.version)} is loaded with your changes on top. Review them and save again.`);
  },
};
