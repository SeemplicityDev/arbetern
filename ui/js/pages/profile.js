import * as api from '../api.js';
import {
  byId, escapeHtml, emptyHtml, errorHtml, avatarHtml, personLabel, fmtInt, fmtBytes, fmtDateTime, timeAgo, plural, hasTime,
} from '../dom.js';
import { state, ROLE_LABELS, policyCards } from '../state.js';
import { renderMarkdownDoc, renderSlackMarkdown } from '../lib/markdown.js';
import { logoHtml } from '../lib/logos.js';
import { devicesHtml, loadDevices, deviceActions } from '../lib/devices.js';

const view = { tab: 'summary', query: '', profile: null, open: new Set() };

const YES = '<span class="perm-status granted"><span class="perm-status-icon">✓</span> yes</span>';
const NO = '<span class="perm-status unknown">—</span>';

function identityHtml(me) {
  const name = personLabel(me);
  const groups = me.groups || [];
  return `<div class="id-head">${avatarHtml(name, false)}<div><div class="id-title">${escapeHtml(name)}</div><div class="id-sub">${escapeHtml(me.email || '')}</div></div></div>
    <dl class="id-row profile-id">
      <dt>User id</dt><dd class="mono">${escapeHtml(me.id || '')}</dd>
      <dt>Email</dt><dd>${escapeHtml(me.email || '—')}</dd>
      <dt>Groups</dt><dd class="wrap">${groups.length ? groups.map(g => `<code class="tool-chip">${escapeHtml(g)}</code>`).join('') : '<span class="muted">none</span>'}</dd>
      <dt>Assistant</dt><dd class="wrap">${me.may_use ? 'You may use the assistant.' : `You may not use the assistant: ${escapeHtml(me.reason || 'no reason given')}`}</dd>
    </dl>
    <div class="id-note">This is what your sign-in resolved to. Access below is decided from it by the access policy.</div>`;
}

function rolesHtml(me) {
  const roles = me.roles || [];
  if (!roles.length) return emptyHtml('You hold no console role. You can use the assistant and read what your access allows.');
  return `<ul class="role-list">${roles.map(r => {
    const [label, what] = ROLE_LABELS[r] || [r, ''];
    return `<li><strong>${escapeHtml(label)}</strong><code>${escapeHtml(r)}</code><span>${escapeHtml(what)}</span></li>`;
  }).join('')}</ul>`;
}

function accessHtml(me, integrations) {
  const read = new Set((me.access && me.access.read) || []);
  const write = new Set((me.access && me.access.write) || []);
  const cards = policyCards(integrations);
  const ids = [...new Set([...cards.keys(), ...read, ...write])].sort((a, b) => {
    const ha = read.has(a) || write.has(a), hb = read.has(b) || write.has(b);
    return ha === hb ? a.localeCompare(b) : ha ? -1 : 1;
  });
  if (!ids.length) return emptyHtml('The access policy grants you no integration.');
  const rows = ids.map(id => {
    const r = read.has(id) || write.has(id), w = write.has(id);
    const connector = id.startsWith('mcp:');
    return `<tr class="${r ? '' : 'dim'}">
      <td><span class="int-cell">${logoHtml(id)}<span>${escapeHtml((cards.get(id) || {}).name || (connector ? 'Connector' : id))}</span><code>${escapeHtml(id)}</code></span></td>
      <td>${r ? YES : NO}</td><td>${w ? YES : NO}</td></tr>`;
  }).join('');
  return `<table class="data-table"><thead><tr><th>Integration</th><th>Read</th><th>Write</th></tr></thead><tbody>${rows}</tbody></table>
    <div class="rows-note">A session you open can never do more than this. Some writes also ask you to confirm first.</div>`;
}

function turnHtml(t) {
  const question = t.question || '(no question recorded)';
  return `<details class="run" data-key="${escapeHtml(t.id)}"${view.open.has(t.id) ? ' open' : ''}>
    <summary>
      <span class="run-time">${escapeHtml(fmtDateTime(t.at))}</span>
      <span class="turn-q">${escapeHtml(question)}</span>
      ${t.channel ? `<span class="turn-channel">${escapeHtml(t.channel)}</span>` : ''}
    </summary>
    <div class="run-body">
      <div class="turn-label">You asked</div>
      <div class="rich">${escapeHtml(question)}</div>
      <div class="turn-label">The assistant answered</div>
      <div class="rich">${t.channel ? renderSlackMarkdown(t.answer) : renderMarkdownDoc(t.answer)}</div>
    </div>
  </details>`;
}

function countsHtml(items) {
  return items.map(c => `<span class="chip">${escapeHtml(c.label || c.name)} <b>${fmtInt(c.count)}</b></span>`).join('');
}

function channelsHtml(items) {
  return items.map(c => {
    if (c.label) return `<span class="chip">${escapeHtml(c.label)} <b>${fmtInt(c.count)}</b></span>`;
    const href = 'https://slack.com/app_redirect?channel=' + encodeURIComponent(c.name);
    const why = c.note || 'This channel has no name yet.';
    return `<span class="chip unnamed" title="${escapeHtml(why)}"><a href="${escapeHtml(href)}" target="_blank" rel="noopener">${escapeHtml(c.name)}</a> <b>${fmtInt(c.count)}</b></span>`;
  }).join('');
}

function proseHtml(text) {
  return text.split(/\n\s*\n/).map(par => `<p>${escapeHtml(par.trim()).replace(/\n/g, '<br>')}</p>`).join('');
}

function summaryHtml(p) {
  const m = p.metrics || {};
  const turns = p.turns || [];
  const counted = !!m.turns;
  const hour = String(m.busiest_hour || 0).padStart(2, '0');
  const tiles = [
    ['Turns remembered', fmtInt(turns.length)],
    ['Active days', counted ? fmtInt(m.active_days) : '—'],
    ['Turns a week', counted ? Number(m.per_week || 0).toFixed(1) : '—'],
    ['First remembered', hasTime(m.first_seen) ? escapeHtml(new Date(m.first_seen).toLocaleDateString()) : '—'],
    ['Busiest hour', counted ? `${hour}:00 <small>UTC</small>` : '—'],
  ].map(([k, v]) => `<div class="stat"><div class="k">${escapeHtml(k)}</div><div class="v">${v}</div></div>`).join('');
  const summary = p.summary
    ? `<div class="report">${proseHtml(p.summary)}</div>`
    : emptyHtml(counted ? 'No written profile yet. The planner writes one from your turns in the background; a deployment without a planner has none.'
      : 'This profile has not been counted or written yet. The background pass counts it on its next run; the planner writes it, where there is one.', true);
  const stale = p.summary && p.summary_for && p.fingerprint && p.summary_for !== p.fingerprint;
  const written = p.summary
    ? `<div class="page-note after-block">Written ${escapeHtml(timeAgo(p.summary_at))} from your turns${stale ? ' as they stood then' : ''}.</div>` : '';
  const groups = [['Channels', channelsHtml(m.channels || [])], ['Repositories', countsHtml(m.repos || [])]]
    .filter(([, html]) => html)
    .map(([title, html]) => `<div class="group-title">${escapeHtml(title)}</div><div class="chip-row">${html}</div>`).join('');
  return `<div class="stats">${tiles}</div>${summary}${written}${groups}`;
}

function memoryHtml() {
  const p = view.profile;
  if (!p) return emptyHtml('Loading what the assistant remembers…', true);
  if (p.error) return errorHtml(p.error, 'Your stored context is unavailable right now.');
  if (p.anonymous) return emptyHtml('Sign in to see what the assistant remembers of you.', true);
  const turns = p.turns || [];
  const person = [p.person && p.person.title, p.person && p.person.timezone].filter(Boolean).join(' · ');
  const recall = p.semantic ? 'by meaning' : 'most recent';
  const chips = [
    person ? `<span class="chip">${escapeHtml(person)}</span>` : '',
    `<span class="chip">${plural(turns.length, 'turn')} remembered</span>`,
    `<span class="chip">${fmtBytes(p.bytes)}</span>`,
    `<span class="chip">kept <b>${fmtInt(p.retention_days)}d</b> after your last turn</span>`,
    `<span class="chip" title="${p.max_turns ? `Up to ${fmtInt(p.max_turns)} turns are kept for recall.` : ''}">recall <b>${recall}</b></span>`,
    ...(p.identities || []).map(id => `<span class="chip">stored as <b class="key">${escapeHtml(id)}</b></span>`),
  ].filter(Boolean).join('');
  const tabs = [['summary', 'Summary'], ['history', 'History']]
    .map(([id, label]) => `<button type="button" class="pill${view.tab === id ? ' active' : ''}" data-action="memory-tab" data-value="${id}">${label}</button>`).join('');
  let body;
  if (!turns.length) body = emptyHtml('Nothing is remembered yet. Ask the assistant something in Slack or from Sessions and it appears here.', true);
  else if (view.tab === 'summary') body = summaryHtml(p);
  else {
    const q = view.query.trim().toLowerCase();
    const hits = turns.filter(t => !q || (t.question || '').toLowerCase().includes(q) || (t.answer || '').toLowerCase().includes(q));
    body = `<input class="search-input" id="memory-search" type="search" placeholder="Search your turns" value="${escapeHtml(view.query)}" data-input="memory-search">
      <div id="memory-turns">${hits.length ? hits.map(turnHtml).join('') : emptyHtml('No remembered turn matches.', true)}</div>`;
  }
  return `<div class="chip-row">${chips}</div><div class="pills tab-pills">${tabs}</div>${body}`;
}

function paintMemory() {
  const el = byId('profile-memory');
  if (!el) return;
  el.querySelectorAll('details.run').forEach(d => { if (d.open) view.open.add(d.dataset.key); else view.open.delete(d.dataset.key); });
  el.innerHTML = memoryHtml();
}

export default {
  async render(ctx) {
    const me = state.me;
    view.profile = null;
    ctx.root.innerHTML = `<div class="page-head"><div>
        <h1 class="page-title">Profile</h1>
        <p class="page-desc">Who the assistant takes you for, what you may reach through it, and what it remembers about you.</p>
      </div></div>
      <div class="profile-grid">
        <section class="panel"><h2>Who you are</h2>${identityHtml(me)}</section>
        <section class="panel"><h2>Your roles</h2>${rolesHtml(me)}</section>
        <section class="panel span-all"><h2>Your access <small>per integration</small></h2><div id="profile-access" class="scroll-x">${emptyHtml('Loading…')}</div></section>
        ${state.settings.desktop && state.settings.desktop.signin ? `<section class="panel span-all"><h2>Devices <small>signed in with the desktop app</small></h2>${devicesHtml(false)}</section>` : ''}
        <section class="panel span-all"><h2>What the assistant remembers about you</h2><div id="profile-memory">${memoryHtml()}</div></section>
      </div>`;
    if (state.settings.desktop && state.settings.desktop.signin) loadDevices(ctx, false);
    await api.swr(['/api/integrations', '/api/me/context'], ([integrations, profile]) => {
      if (!ctx.alive()) return;
      byId('profile-access').innerHTML = accessHtml(me, integrations.data);
      view.profile = profile.error ? { error: profile.error } : profile.data;
      paintMemory();
    });
  },

  actions: {
    ...deviceActions,
    'memory-tab': el => { view.tab = el.dataset.value; paintMemory(); },
    'memory-search': el => {
      view.query = el.value;
      const p = view.profile;
      const q = view.query.trim().toLowerCase();
      const hits = (p.turns || []).filter(t => !q || (t.question || '').toLowerCase().includes(q) || (t.answer || '').toLowerCase().includes(q));
      byId('memory-turns').innerHTML = hits.length ? hits.map(turnHtml).join('') : emptyHtml('No remembered turn matches.', true);
    },
  },
};
