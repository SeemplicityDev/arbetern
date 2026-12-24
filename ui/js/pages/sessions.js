import * as api from '../api.js';
import {
  byId, escapeHtml, emptyHtml, errorHtml, statusPillHtml, timeCellHtml, tagHtml, chipsHtml, personLabel, hasTime,
  fmtDateTime, timeAgo, fmtInt, tok, money, utcDay, safeId, sessionPath, dataTable, factListHtml,
} from '../dom.js';
import { state, hasRole } from '../state.js';
import { uiAlert, uiConfirm } from '../lib/dialog.js';
import { Transcript } from '../lib/transcript.js';
import { inferenceNode, inferenceLine } from '../lib/inference.js';
import { desktop, inDesktop } from '../lib/desktop.js';
import { openStream } from '../lib/live.js';
import { openShare, shareActions, missingText, isGroup } from '../lib/share.js';
import { nameOf, personHtml, faceHtml, stackHtml, subjectId } from '../lib/people.js';

const KINDS = { thread: 'Slack thread', console: 'Console', workflow: 'Workflow run', dashboard: 'Dashboard render', project: 'Project task' };
const AUTOMATED = new Set(['workflow', 'dashboard', 'project']);
const REASONS = {
  stopped: 'stopped by a person', idle: 'closed after being idle', lifetime: 'reached its maximum lifetime',
  completed: 'completed', error: 'ended with an error', 'interrupted:not_started': 'its pod never started',
  'interrupted:pod_lost': 'its pod was lost', 'interrupted:terminated': 'its pod was terminated',
};
const POLL_RUNNING_MS = 2000;
const POLL_IDLE_MS = 8000;
const POLL_LIST_MS = 10000;
const PROMPTS_KEY = 'arbetern-console-prompts';
const DRAFTING_EVERY_MS = 4000;
const DRAFTING_IDLE_MS = 6000;
const PRESENCE = {
  here: ['ok', 'here'], away: ['paused', 'away'], drafting: ['info', 'drafting'],
  speaking: ['running', 'speaking'], approving: ['auto', 'approving'],
};

const isOpen = s => s === 'starting' || s === 'live';
const reasonLabel = r => REASONS[r] || r || '';
const kindLabel = k => KINDS[k] || k || 'session';

function statePill(s) {
  const reason = reasonLabel(s.reason);
  switch (s.state) {
    case 'starting': return statusPillHtml(['info', 'starting', 'Waiting for its pod']);
    case 'live': return statusPillHtml(['ok', 'live', '']);
    case 'done': return statusPillHtml(['paused', 'ended', reason]);
    case 'failed': return statusPillHtml(['failed', 'failed', reason]);
  }
  return statusPillHtml(['paused', s.state || 'unknown', '']);
}

function rememberPrompt(key, text) {
  try {
    const all = JSON.parse(sessionStorage.getItem(PROMPTS_KEY) || '{}');
    all[key] = text;
    const keys = Object.keys(all);
    for (const k of keys.slice(0, Math.max(0, keys.length - 50))) delete all[k];
    sessionStorage.setItem(PROMPTS_KEY, JSON.stringify(all));
  } catch (e) { /* storage is optional */ }
}

function rememberedPrompts() {
  try { return JSON.parse(sessionStorage.getItem(PROMPTS_KEY) || '{}'); } catch (e) { return {}; }
}

function composerHtml(placeholder, button, hint, modelHtml = '') {
  return `<form class="composer panel" data-action="compose">
      <textarea class="form-textarea composer-input" id="composer-text" rows="3" maxlength="60000" placeholder="${escapeHtml(placeholder)}" data-enter="compose-key" data-input="compose-typing"></textarea>
      <div class="composer-foot">
        <span class="composer-hint" id="composer-note">${escapeHtml(hint)}</span>
        <span class="composer-send">${modelHtml}<button class="btn-mini primary" type="submit" id="composer-send">${escapeHtml(button)}</button></span>
      </div>
    </form>`;
}

const AUTO_MODEL = 'Auto';

function modelOptionsHtml(models) {
  return `<option value="">${AUTO_MODEL}</option>${models.map(m => `<option value="${escapeHtml(m.id)}">${escapeHtml(m.name || m.id)}</option>`).join('')}`;
}

const modelPickerHtml = () => `<select class="form-input composer-model" id="composer-model" aria-label="Model" title="${AUTO_MODEL} lets the inference model pick the model for the request.">${modelOptionsHtml([])}</select>`;

function loadModels(ctx) {
  return api.swr('/api/models', r => {
    const select = byId('composer-model');
    if (!ctx.alive() || !select || r.error) return;
    const picked = select.value;
    select.innerHTML = modelOptionsHtml(r.data.models || []);
    select.value = [...select.options].some(o => o.value === picked) ? picked : '';
  });
}

const modelName = h => h.model_name || h.model || '';

const sessionModel = s => (s.harness ? modelName(s.harness) : '');

const sessionModelHtml = s => `<span class="composer-model-fixed" id="composer-model-fixed" title="A session keeps the model it started on.">${escapeHtml(sessionModel(s))}</span>`;

async function submitComposer(url, ctx) {
  const input = byId('composer-text');
  const note = byId('composer-note');
  const send = byId('composer-send');
  const text = input.value.trim();
  if (!text) { input.focus(); return null; }
  const model = (byId('composer-model') || {}).value || '';
  send.disabled = true;
  note.classList.remove('error');
  note.textContent = 'Sending…';
  try {
    const out = await api.post(url, model ? { text, model } : { text });
    if (out && out.prompt) rememberPrompt(out.prompt, text);
    if (ctx.alive()) { input.value = ''; note.textContent = ''; }
    return { out, text };
  } catch (err) {
    if (ctx.alive()) {
      note.classList.add('error');
      note.textContent = err.status === 429 ? `No capacity right now: ${err.message}` : err.message;
    }
    return null;
  } finally {
    if (ctx.alive()) send.disabled = false;
  }
}

/* List */

const list = { day: '' };

function summaryPeople(s) {
  const people = s.opener ? [{ id: s.opener, name: s.opener_name, note: 'opener' }] : [];
  for (const e of s.share || []) {
    people.push({ id: subjectId(e.subject), name: e.label || e.subject, group: isGroup(e.subject), note: e.role });
  }
  return people;
}

function titleCellHtml(s) {
  const href = sessionPath(s.id);
  const title = s.title || '(untitled)';
  return `<td>${href ? `<a class="row-link" href="${href}">${escapeHtml(title)}</a>` : escapeHtml(title)}</td>`;
}

function stateCellHtml(s) {
  return `<td>${statePill(s)}${s.reason && !isOpen(s.state) ? ` <span class="muted small">${escapeHtml(reasonLabel(s.reason))}</span>` : ''}</td>`;
}

function sessionRowHtml(s, everyone) {
  return `${titleCellHtml(s)}
    <td>${tagHtml(kindLabel(s.kind), s.kind)}</td>
    ${stateCellHtml(s)}
    <td>${stackHtml(summaryPeople(s))}</td>
    ${everyone ? `<td>${personHtml(s.opener, s.opener_name)}</td>` : ''}
    ${timeCellHtml(s.created_at)}`;
}

function paintShared(rows) {
  byId('shared-panel').hidden = !rows.length;
  byId('shared-meta').textContent = rows.length ? `${fmtInt(rows.length)} open` : '';
  dataTable(byId('shared-sessions'), '', ['Session', 'Opened by', 'State', 'People', ''], rows, s => {
    const href = sessionPath(s.id);
    return `${titleCellHtml(s)}
      <td>${personHtml(s.opener, s.opener_name)}</td>
      ${stateCellHtml(s)}
      <td>${stackHtml(summaryPeople(s))}</td>
      <td class="row-actions">${href ? `<a class="btn-mini" href="${href}">Open</a>` : ''}</td>`;
  });
}

function loadOpen(ctx) {
  return api.swr('/api/sessions', r => {
    if (!ctx.alive()) return;
    const el = byId('open-sessions');
    if (r.error) { el.innerHTML = errorHtml(r.error, 'The open sessions could not be listed.'); return; }
    const everyone = hasRole('state_viewer');
    const newest = (a, b) => String(b.created_at).localeCompare(String(a.created_at));
    const rows = (r.data.sessions || []).slice().sort(newest);
    byId('open-meta').textContent = rows.length ? `${fmtInt(rows.length)} open` : '';
    dataTable(el, everyone ? 'No session is open.' : 'You have no open session. Ask something above, or mention the assistant in Slack.',
      ['Session', 'Kind', 'State', 'People', ...(everyone ? ['Opened by'] : []), 'Started'], rows, s => sessionRowHtml(s, everyone));
    paintShared((r.data.shared || []).slice().sort(newest));
  });
}

function loadEnded(ctx) {
  const day = list.day;
  return api.swr('/api/sessions?day=' + encodeURIComponent(day), r => {
    if (!ctx.alive() || day !== list.day) return;
    const el = byId('ended-sessions');
    if (r.error) { el.innerHTML = errorHtml(r.error, 'The sessions of that day could not be listed.'); return; }
    const everyone = hasRole('state_viewer');
    const rows = (r.data.sessions || []).slice().sort((a, b) => String(b.ended_at).localeCompare(String(a.ended_at)));
    byId('ended-meta').textContent = rows.length ? `${fmtInt(rows.length)} ended` : '';
    dataTable(el, `No session ended on ${day}.`,
      ['Session', 'Kind', 'Outcome', 'People', ...(everyone ? ['Opened by'] : []), 'Started', 'Ended'], rows,
      s => sessionRowHtml(s, everyone) + timeCellHtml(s.ended_at));
  });
}

function renderList(ctx) {
  const q = ctx.query.get('day') || '';
  list.day = /^\d{4}-\d{2}-\d{2}$/.test(q) ? q : utcDay();
  const everyone = hasRole('state_viewer');
  ctx.root.innerHTML = `<div class="page-head">
      <div>
        <h1 class="page-title">Sessions</h1>
        <p class="page-desc">Every request runs as a session in its own pod. ${everyone ? 'As a state viewer you see everyone\'s sessions.' : 'These are the sessions you opened and the ones shared with you.'}</p>
      </div>
    </div>
    ${composerHtml('Ask the assistant something. It can only reach what you can.', 'Start session', 'Enter sends, Shift+Enter adds a line.', modelPickerHtml())}
    <section class="panel">
      <h2>Open now <small id="open-meta"></small></h2>
      <div id="open-sessions" class="scroll-x">${emptyHtml('Loading…')}</div>
    </section>
    <section class="panel" id="shared-panel" hidden>
      <h2>Shared with you <small id="shared-meta"></small></h2>
      <div id="shared-sessions" class="scroll-x"></div>
    </section>
    <section class="panel">
      <h2>Ended <small id="ended-meta"></small>
        <span class="day-nav">
          <button type="button" class="btn-mini" data-action="day-step" data-value="-1" title="Previous day">←</button>
          <input type="date" class="form-input day-input" id="ended-day" value="${escapeHtml(list.day)}" max="${utcDay()}" data-change="day-pick" aria-label="Day (UTC)">
          <button type="button" class="btn-mini" data-action="day-step" data-value="1" title="Next day"${list.day >= utcDay() ? ' disabled' : ''}>→</button>
        </span>
      </h2>
      <div id="ended-sessions" class="scroll-x">${emptyHtml('Loading…')}</div>
      <div class="rows-note">Days are in UTC.</div>
    </section>`;
  loadOpen(ctx);
  loadEnded(ctx);
  loadModels(ctx);
  ctx.every(POLL_LIST_MS, () => {
    loadOpen(ctx);
    if (list.day === utcDay()) loadEnded(ctx);
  });
}

function shiftDay(day, by) {
  const t = new Date(day + 'T00:00:00Z').getTime() + by * 86400000;
  const next = new Date(t).toISOString().slice(0, 10);
  return next > utcDay() ? utcDay() : next;
}

/* Detail */

let detail = null;
const painted = new WeakMap();

// Repaints only what changed, so a frame that brings nothing new leaves focus, selection and scroll alone.
function paint(el, html) {
  if (!el || painted.get(el) === html) return;
  painted.set(el, html);
  el.innerHTML = html;
}

const firstName = p => nameOf(p.id, personLabel(p)).trim().split(/\s+/)[0] || 'someone';
const isMe = p => !!(p && state.me && p.id === state.me.id);
const isOpener = s => s.role === 'opener' || isMe(s.opener);

function grantHtml(g) {
  const read = (g && g.read) || [];
  const write = new Set((g && g.write) || []);
  if (!read.length && !write.size) return '<span class="muted">nothing</span>';
  const all = [...new Set([...read, ...write])].sort();
  return all.map(i => `<code class="tool-chip${write.has(i) ? ' rw' : ''}" title="${write.has(i) ? 'read and write' : 'read only'}">${escapeHtml(i)}${write.has(i) ? ' <b>rw</b>' : ''}</code>`).join('');
}

function principalHtml(p) {
  if (!p || !p.id) return '<span class="muted">nobody</span>';
  const label = nameOf(p.id, personLabel(p));
  const sub = [p.kind === 'service' ? 'service principal' : '', label !== p.id ? p.id : '', p.external ? 'external' : ''].filter(Boolean).join(' · ');
  return `<span class="who">${personHtml(p.id, label)}${sub ? `<small>${escapeHtml(sub)}</small>` : ''}</span>`;
}

function podLine(s) {
  if (s.state === 'starting') return ['Waiting for its pod', hasTime(s.start_by) ? `must start by ${fmtDateTime(s.start_by)}` : ''];
  if (s.state === 'live') {
    if (hasTime(s.closing_at)) return ['Closing', `asked to end ${timeAgo(s.closing_at)}`];
    if (s.turn) return ['Working on a request', s.stop ? 'a stop was requested' : ''];
    return ['Idle', s.idle_seconds ? `closes after ${Math.round(s.idle_seconds / 60)} min without a request` : ''];
  }
  const why = reasonLabel(s.reason);
  return [s.state === 'failed' ? 'Failed' : 'Ended', why];
}

function originHtml(s) {
  const ref = s.ref || {};
  const label = safeId(ref.label), wf = safeId(ref.workflow), project = safeId(ref.project);
  if (s.kind === 'workflow' && label && wf) return `<a href="/ui/${label}/workflow/${wf}">${escapeHtml(ref.workflow_name || wf)}</a>`;
  if (s.kind === 'dashboard' && label && wf) return `<a href="/ui/${label}/dashboard/${wf}">${escapeHtml(ref.workflow_name || wf)}</a>`;
  if (s.kind === 'project' && project) return `<a href="/ui/project/${project}">${escapeHtml(ref.project_name || project)}</a>${ref.task ? ` <span class="muted small">task ${escapeHtml(ref.task)}</span>` : ''}`;
  if (s.kind === 'thread') return `Slack ${s.channel ? `<code>${escapeHtml(s.channel)}</code>` : 'thread'}`;
  return 'This console';
}

function factsHtml(s) {
  const [pod, podSub] = podLine(s);
  const speaking = s.turn && s.turn.speaker && s.turn.speaker.id ? s.turn.speaker : null;
  const last = !speaking && s.last_speaker && s.last_speaker.id ? s.last_speaker : null;
  const u = s.usage || {};
  const rows = [
    ['Pod', `<strong>${escapeHtml(pod)}</strong>${podSub ? `<small>${escapeHtml(podSub)}</small>` : ''}${s.detail ? `<small class="warn">${escapeHtml(s.detail)}</small>` : ''}`],
    ['Runner', s.runner ? `<code>${escapeHtml(s.runner)}</code>` : '<span class="muted">not started</span>'],
    ['Opened by', principalHtml(s.opener)],
    [speaking ? 'Speaking now' : 'Last spoke', principalHtml(speaking || last || s.opener)],
    ['Comes from', originHtml(s)],
    ['Started', `${escapeHtml(fmtDateTime(s.created_at))}`],
    hasTime(s.ended_at) ? ['Ended', escapeHtml(fmtDateTime(s.ended_at))] : ['Last activity', hasTime(s.active_at) ? escapeHtml(timeAgo(s.active_at)) : '—'],
    isOpen(s.state) && hasTime(s.expires_at) ? ['Lifetime ends', escapeHtml(fmtDateTime(s.expires_at))] : null,
    ['Turns', `${fmtInt(s.turns)}${s.max_steps ? ` <small>up to ${fmtInt(s.max_steps)} steps each</small>` : ''}`],
    ['Model use', `${fmtInt(u.requests)} calls · ${tok(u.input)} in · ${tok(u.output)} out${u.cache_read ? ` · ${tok(u.cache_read)} cached` : ''}${u.cost_usd ? ` · ${u.unpriced ? 'at least ' : ''}${money(u.cost_usd)}` : ''}`],
    s.tool_calls ? ['Tool calls', fmtInt(s.tool_calls)] : null,
    ['May reach', `<div class="tool-chips">${grantHtml(s.ceiling)}</div>`],
    ['Has used', `<div class="tool-chips">${grantHtml(s.used)}</div>`],
    (s.sensitive || []).length ? ['Read sensitive', `<div class="tool-chips">${s.sensitive.map(i => `<code class="tool-chip">${escapeHtml(i)}</code>`).join('')}</div><small>Its text from then on is not stored.</small>`] : null,
  ].filter(Boolean);
  return factListHtml(rows);
}

function mayInspect(s) {
  return !!state.me && ((s.opener && s.opener.id === state.me.id) || hasRole('state_viewer'));
}

function harnessSource(s, plan) {
  const h = s.harness;
  if (AUTOMATED.has(s.kind)) {
    return ['descriptor', 'descriptor', 'It comes from what this run was set up with: its pinned skills and model. These runs do not go through the inference model.'];
  }
  const seen = !s.inferences ? ''
    : mayInspect(s) ? ' What it read and answered is under each request in the transcript.'
      : ' Only the person who opened the session and state viewers see what it read and answered.';
  if (h.source === 'planner') {
    return ['planner', 'inference model', `The inference model (the planner) read the opening request and chose the skills below.${seen}`];
  }
  if (h.source !== 'default') return ['', h.source || 'unknown', 'The record does not say how this harness was chosen.'];
  if (isOpen(s.state) && hasTime(s.harness_by)) {
    return ['default', 'preparing', 'The inference model (the planner) is still preparing the opening request; until it answers, the session holds the default harness.'];
  }
  const why = (h.notes || []).length ? ' The notes say why.'
    : plan && plan.outcome === 'used' && !plan.applied ? ' It answered after the session had already started.' : '';
  return ['default', 'default', `The inference model (the planner) did not shape this harness, so the session got the default one: every tool the person may use and no skills.${why}${seen}`];
}

const MODEL_SOURCES = {
  routed: 'picked by the inference model for the opening request',
  chosen: 'chosen by the person who opened the session',
  pinned: 'named by what this run was set up with',
  default: 'the default: nothing picked one',
};

function modelHtml(h) {
  if (!h.model) return '—';
  const why = MODEL_SOURCES[h.model_source] || '';
  return `${h.model_name ? `<strong>${escapeHtml(h.model_name)}</strong> ` : ''}<code>${escapeHtml(h.model)}</code>${why ? `<small>${escapeHtml(why)}</small>` : ''}`;
}

const sectionTitles = text => [...String(text || '').matchAll(/^# (.+)$/gm)].map(m => m[1].trim());

function harnessHtml(s, { route, plan }) {
  const h = s.harness;
  if (!h) {
    const why = isOpen(s.state)
      ? `The harness is still being put together${hasTime(s.harness_by) ? ` (due by ${fmtDateTime(s.harness_by)})` : ''}.`
      : 'This session ended before it was given a harness.';
    return `<div class="empty">${escapeHtml(why)}</div>`;
  }
  const [srcClass, srcLabel, srcWhy] = harnessSource(s, plan);
  const tools = h.tools || [];
  const skills = h.skills || [];
  const notes = h.notes || [];
  const titles = sectionTitles(h.instructions);
  return `<div class="harness-source">${tagHtml(srcLabel, srcClass)}<p>${escapeHtml(srcWhy)}</p></div>
    ${route ? `<div class="harness-plan"><span>Inference model: model and pod size</span>${inferenceLine(route)}</div>` : ''}
    ${plan ? `<div class="harness-plan"><span>Inference model: skills and prompt</span>${inferenceLine(plan)}</div>` : ''}
    ${notes.length ? `<ul class="harness-notes">${notes.map(n => `<li>${escapeHtml(n)}</li>`).join('')}</ul>` : ''}
    <h3 class="harness-group">Chosen when the session opened</h3>
    <dl class="facts">
      <dt>Model</dt><dd>${modelHtml(h)}</dd>
      <dt>Pod size</dt><dd>${escapeHtml(h.size || '—')}<small>${h.size === 'code' ? 'room for checkouts and builds' : h.size === 'light' ? 'no checkouts' : ''}</small></dd>
    </dl>
    ${h.context ? `<h3>Context given <small>about the asker and the place</small></h3><pre class="content brief">${escapeHtml(h.context)}</pre>` : ''}
    ${h.brief ? `<h3>Brief <small>inferred from the person's earlier requests</small></h3><pre class="content brief">${escapeHtml(h.brief)}</pre>` : ''}
    <h3>Skills offered <small>${fmtInt(skills.length)}</small></h3>
    ${skills.length ? skills.map((k, i) => `<details class="harness-skill" data-key="skill-${i}"><summary><strong>${escapeHtml(k.name || k.id)}</strong>${k.description ? `<span>${escapeHtml(k.description)}</span>` : ''}</summary><pre class="content">${escapeHtml(k.body || '')}</pre></details>`).join('') : '<div class="muted small">No skills.</div>'}
    <h3>Tools offered <small>${fmtInt(tools.length)}</small></h3>
    ${tools.length ? `<div class="tool-chips">${chipsHtml(tools)}</div>` : '<div class="muted small">No tools: this session can only talk.</div>'}
    ${h.instructions ? `<h3 class="harness-group">Built in</h3>
    <details class="harness-skill" data-key="instructions"><summary><strong>Instructions</strong><span>the same for every session of this kind${titles.length ? `: ${fmtInt(titles.length)} sections` : ''}</span></summary>
      ${titles.length ? `<div class="tool-chips harness-titles">${chipsHtml(titles)}</div>` : ''}
      <pre class="content">${escapeHtml(h.instructions)}</pre>
    </details>` : ''}`;
}

// Without a presence frame (the page is polling) the people are the ones the record names, with no state.
function rosterOf(d) {
  const s = d.record;
  const named = s.opener && s.opener.id ? [{ id: s.opener.id, name: personLabel(s.opener), role: 'opener' }] : [];
  for (const e of s.share || []) {
    named.push({ id: String(e.subject).replace(/^user:/, ''), name: e.label || e.subject, role: e.role, group: isGroup(e.subject) });
  }
  if (!d.people) return named;
  const here = new Set(d.people.map(p => p.id));
  return [...d.people, ...named.filter(p => !here.has(p.id)).map(p => ({ ...p, absent: !p.group }))];
}

function speakerName(id) {
  const d = detail;
  const s = d.record;
  const seen = (d.people || []).find(p => p.id === id);
  if (seen && seen.name) return nameOf(id, seen.name);
  for (const p of [s.turn && s.turn.speaker, s.opener, ...(s.pending || []).map(x => x.speaker)]) {
    if (p && p.id === id) return nameOf(id, personLabel(p));
  }
  const entry = (s.share || []).find(e => e.subject === 'user:' + id);
  return nameOf(id, entry && entry.label);
}

function peopleHtml(d) {
  const s = d.record;
  const rows = rosterOf(d).map(p => {
    const [cls, label] = PRESENCE[p.state] || [];
    const sub = [p.role, p.group ? 'Slack group' : p.client].filter(Boolean).join(' · ');
    return `<div class="person-row${p.absent ? ' absent' : ''}">
        ${faceHtml(p.name, { id: p.id, group: p.group })}
        <span class="person-name"><b>${personHtml(p.id, p.name)}${isMe(p) ? ' (you)' : ''}</b><small>${escapeHtml(sub)}</small></span>
        ${label ? statusPillHtml([cls, label, hasTime(p.since) ? `since ${fmtDateTime(p.since)}` : '']) : p.absent ? '<span class="person-absent">not here</span>' : ''}
      </div>`;
  }).join('');
  const note = AUTOMATED.has(s.kind) ? ''
    : `<p class="people-note">A request runs for the person who sent it, and never reaches further than ${isOpener(s) ? 'you, the opener, may' : 'the opener may'}.</p>`;
  return `<div class="people">${rows}</div>${note}`;
}

function headHtml(s) {
  const d = detail;
  const speaking = isMe(s.turn && s.turn.speaker);
  const canStop = s.state === 'live' && s.turn && (isOpener(s) || speaking);
  const path = sessionPath(s.id);
  const shared = (s.share || []).length;
  const roster = rosterOf(d);
  const ownWindow = document.documentElement.dataset.window === 'session';
  return `<div class="page-head detail-head">
      <div class="detail-title">
        <div class="crumbs"><a href="/ui/sessions">Sessions</a></div>
        <h1 class="page-title">${escapeHtml(s.title || '(untitled session)')}</h1>
        <div class="detail-tags">${tagHtml(kindLabel(s.kind), s.kind)}${statePill(s)}${s.turn ? statusPillHtml(['info', 'turn in progress', '']) : ''}${shared ? tagHtml(`shared with ${fmtInt(shared)}`) : ''}<code class="mono small">${escapeHtml(s.id)}</code></div>
      </div>
      <div class="page-actions detail-actions">
        ${roster.length > 1 ? stackHtml(roster.map(p => ({ id: p.id, name: p.name, group: p.group, note: p.role })), { small: false }) : ''}
        ${canStop ? `<button type="button" class="btn-mini danger" data-action="stop-turn"${s.stop ? ' disabled' : ''}>${s.stop ? 'Stopping…' : 'Stop this turn'}</button>` : ''}
        ${inDesktop() && !ownWindow && path ? '<button type="button" class="btn-mini" data-action="open-window">Open in new window</button>' : ''}
        ${!inDesktop() && d.hasDevice && path ? `<a class="btn-mini" href="arbetern://${escapeHtml(location.host)}${path}">Open in the desktop app</a>` : ''}
        ${s.may_share ? '<button type="button" class="btn-mini primary" data-action="share-session">Share</button>' : ''}
      </div>
    </div>`;
}

function confirmationsHtml(listOf) {
  return listOf.map(c => {
    const id = escapeHtml(c.id);
    const name = speakerName(c.speaker);
    return `<div class="confirm-card" data-id="${id}">
        <div class="confirm-head"><strong>Waiting for a confirmation</strong><code>${escapeHtml(c.tool)}</code><span class="muted small" title="${escapeHtml(fmtDateTime(c.asked_at))}">asked ${escapeHtml(timeAgo(c.asked_at))}</span></div>
        <pre class="content confirm-summary">${escapeHtml(c.summary)}</pre>
        <div class="confirm-foot">
          ${isMe({ id: c.speaker })
            ? `<span class="muted small">This write runs only if you approve it.</span>
               <div class="actions"><button type="button" class="btn-mini danger" data-action="confirm-answer" data-id="${id}" data-value="deny">Deny</button><button type="button" class="btn-mini primary" data-action="confirm-answer" data-id="${id}" data-value="approve">Approve</button></div>`
            : `<span class="confirm-who">${faceHtml(name, { small: true, id: c.speaker })}<span class="muted small">Only ${personHtml(c.speaker, name)} may answer: this turn runs for them.</span></span>`}
        </div>
        <div class="form-error" data-role="confirm-error"></div>
      </div>`;
  }).join('');
}

function queueHtml(s) {
  const pending = s.pending || [];
  if (!pending.length) return '';
  const rows = pending.map(p => {
    const who = p.speaker || {};
    const name = nameOf(who.id, personLabel(who)) || 'someone';
    const text = String(p.original || p.text || '').replace(/\s+/g, ' ').trim();
    const control = isMe(who) ? 'Withdraw' : isOpener(s) ? 'Remove' : '';
    return `<div class="queue-row">
        ${faceHtml(name, { small: true, id: who.id })}
        <span class="queue-who">${isMe(who) ? 'You' : personHtml(who.id, name)}</span>
        <span class="queue-text" title="${escapeHtml(text)}">${escapeHtml(text)}</span>
        ${control && p.key ? `<button type="button" class="btn-mini" data-action="withdraw-prompt" data-key="${escapeHtml(p.key)}">${control}</button>` : ''}
      </div>`;
  }).join('');
  return `<div class="queue-strip"><span class="queue-label">Waiting · ${fmtInt(pending.length)}</span><div class="queue-rows">${rows}</div></div>`;
}

function composerHint(s) {
  const ahead = [s.turn, ...(s.pending || [])].filter(Boolean);
  const own = 'It runs with your access.';
  if (!ahead.length) return `Enter sends, Shift+Enter adds a line. ${own}`;
  if (ahead.length > 1) return `Goes after ${fmtInt(ahead.length)} requests. ${own}`;
  const who = ahead[0].speaker;
  return `Goes after ${isMe(who) ? 'your' : who && who.id ? firstName(who) + '\'s' : 'the'} request${s.turn ? ' in progress' : ''}. ${own}`;
}

function watchNoteHtml(s) {
  if (s.kind === 'thread') return '<div class="note-line">This session belongs to a Slack thread: follow up there.</div>';
  if (s.kind !== 'console') return '';
  if (!isOpen(s.state)) {
    return isOpener(s) || s.role === 'collaborator'
      ? '<div class="note-line">This session has ended. Start a new one from <a href="/ui/sessions">Sessions</a>.</div>' : '';
  }
  const lacks = missingText(s.missing);
  return lacks
    ? `<div class="note-line access-note">You are watching this session. To send it requests, your access would also need ${escapeHtml(lacks)}.</div>`
    : '<div class="note-line">You are watching this session. Its opener and collaborators send the requests.</div>';
}

function paintComposer() {
  const s = detail.record;
  const el = byId('session-composer');
  if (!(s.kind === 'console' && s.may_ask && isOpen(s.state))) {
    paint(el, detail.cut ? '' : watchNoteHtml(s));
    return;
  }
  const hint = composerHint(s);
  if (!byId('composer-text')) {
    painted.delete(el);
    el.innerHTML = composerHtml('Send a request to this session.', 'Send request', hint, sessionModelHtml(s));
    return;
  }
  byId('composer-model-fixed').textContent = sessionModel(s);
  const note = byId('composer-note');
  if (!note.classList.contains('error') && !byId('composer-send').disabled) note.textContent = hint;
}

function paintHarness() {
  const d = detail;
  const harness = byId('session-harness');
  const html = harnessHtml(d.record, d.inference);
  if (painted.get(harness) === html) return;
  const open = new Set([...harness.querySelectorAll('details[open]')].map(x => x.dataset.key));
  paint(harness, html);
  harness.querySelectorAll('details').forEach(x => { if (open.has(x.dataset.key)) x.open = true; });
}

function paintPeople() {
  const d = detail;
  const count = rosterOf(d).length;
  byId('session-people-panel').hidden = !count;
  byId('session-people-count').textContent = !count ? '' : d.people ? `${fmtInt(d.people.length)} here` : fmtInt(count);
  paint(byId('session-people'), count ? peopleHtml(d) : '');
}

function paintConfirmations() {
  paint(byId('session-confirmations'), confirmationsHtml(detail.confirmations));
  markWaiting(detail);
}

function markWaiting(d) {
  const waiting = d.confirmations || [];
  d.transcript.markWaiting(tool => {
    // The engine names a call after its tool server too, as arbetern_<tool>; a confirmation names the tool alone.
    const c = waiting.find(q => q.tool && (tool === q.tool || tool.endsWith('_' + q.tool)));
    if (!c) return '';
    return isMe({ id: c.speaker }) ? 'waiting for your approval' : `waiting for ${speakerName(c.speaker)} to approve`;
  });
}

function paintRecord() {
  const d = detail;
  const s = d.record;
  d.ctx.title(s.title || 'Session');
  paint(byId('session-head'), headHtml(s));
  paint(byId('session-facts'), factsHtml(s));
  paintHarness();
  paintPeople();
  paintComposer();
  paint(byId('session-queue'), queueHtml(s));
  paintConfirmations();
  for (const p of [s.turn, ...(s.pending || [])]) {
    if (p && p.key) d.transcript.setPrompt(p.key, p.original || p.text, p.speaker);
  }
  paintEmpty();
}

function paintEmpty() {
  const d = detail;
  const el = byId('session-empty');
  if (d.transcript.count) { el.hidden = true; return; }
  el.hidden = false;
  el.textContent = d.record.state === 'starting' ? 'Nothing yet: the session is waiting for its pod.'
    : isOpen(d.record.state) ? 'Nothing has happened in this session yet.' : 'This session recorded no events.';
}

async function refreshRecord() {
  const d = detail;
  const rec = await api.get('/api/sessions/' + encodeURIComponent(d.id));
  if (detail !== d || !d.ctx.alive()) return;
  d.record = rec;
  paintRecord();
}

async function syncInference() {
  const d = detail;
  const want = d.record.inferences || 0;
  if (d.inference.busy) return;
  if (want !== d.inference.count && mayInspect(d.record)) {
    d.inference.busy = true;
    try {
      const r = await api.get(`/api/sessions/${encodeURIComponent(d.id)}/inference`);
      if (detail !== d || !d.ctx.alive()) return;
      for (const rec of r.inference || []) {
        if (!rec.prompt || d.inference.shown.has(rec.id)) continue;
        d.inference.shown.add(rec.id);
        d.transcript.attach(rec.prompt, inferenceNode(rec), rec.at);
        if ((rec.task === 'plan' || rec.task === 'route') && !d.inference[rec.task]) d.inference[rec.task] = rec;
      }
      d.inference.count = want;
      paintHarness();
    } catch (err) {
      if (detail === d && (err.status === 403 || err.status === 404)) d.inference.count = want;
    } finally {
      if (detail === d) d.inference.busy = false;
    }
    if (detail !== d || !d.ctx.alive()) return;
  }
  if (d.final) d.transcript.settle();
}

async function refreshConfirmations() {
  const d = detail;
  const r = await api.get(`/api/sessions/${encodeURIComponent(d.id)}/confirmations`);
  if (detail !== d || !d.ctx.alive()) return;
  d.confirmations = r.confirmations || [];
  paintConfirmations();
}

function setBanner(text) {
  const el = byId('session-stale');
  if (!el) return;
  el.hidden = !text;
  el.textContent = text || '';
}

function setStale(err) {
  setBanner(err ? `Live updates paused: ${err.message} Retrying.` : '');
}

function addEvents(d, events) {
  const nearEnd = window.innerHeight + window.scrollY >= document.body.scrollHeight - 120;
  const added = d.transcript.add(events);
  if (added) { paintEmpty(); markWaiting(d); if (nearEnd) window.scrollTo(0, document.body.scrollHeight); }
  return added;
}

async function tick() {
  const d = detail;
  if (!d || !d.polling || !d.ctx.alive()) return;
  let delay = POLL_IDLE_MS;
  if (document.visibilityState === 'visible') {
    try {
      const wasRunning = d.transcript.running;
      const r = await api.get(`/api/sessions/${encodeURIComponent(d.id)}/events?after=${d.transcript.lastSeq}`);
      if (detail !== d || !d.ctx.alive()) return;
      const added = addEvents(d, r.events);
      if (!isOpen(r.state)) d.final = true;
      d.polls++;
      const boundary = wasRunning !== d.transcript.running;
      if (r.state !== d.record.state || boundary || (added && !d.record.harness) || d.polls % 5 === 0) await refreshRecord();
      if (detail !== d || !d.ctx.alive()) return;
      if (isOpen(d.record.state) || d.confirmations.length) await refreshConfirmations();
      if (detail !== d || !d.ctx.alive()) return;
      syncInference();
      setStale(null);
      d.failures = 0;
      if (!isOpen(d.record.state) && !added) { d.done = true; return; }
      delay = d.transcript.running || d.record.turn || d.record.state === 'starting' ? POLL_RUNNING_MS : POLL_IDLE_MS;
    } catch (err) {
      if (detail !== d || !d.ctx.alive()) return;
      if (err.status === 404) { d.done = true; setStale({ message: 'the session is no longer available to you.' }); return; }
      d.failures++;
      setStale(err);
      delay = Math.min(30000, POLL_RUNNING_MS * 2 ** d.failures);
    }
  }
  clearTimeout(d.timer);
  d.timer = d.ctx.later(delay, tick);
}

function pollNow() {
  const d = detail;
  if (!d) return;
  clearTimeout(d.timer);
  d.polling = true;
  d.done = false;
  tick();
}

// After something the person did here: a live stream brings the change by itself, polling is asked at once.
function nudge() {
  if (detail && detail.polling) pollNow();
}

function sendPresence(next) {
  const d = detail;
  if (!d || !d.live) return;
  d.presence.state = next;
  d.presence.at = Date.now();
  api.post(`/api/sessions/${encodeURIComponent(d.id)}/presence`, { state: next }).catch(() => {});
}

function restPresence(d) {
  clearTimeout(d.presence.idle);
  if (d.presence.state === 'drafting') sendPresence('here');
}

async function loadHarness(d) {
  if (d.harnessBusy) return;
  d.harnessBusy = true;
  try {
    const rec = await api.get('/api/sessions/' + encodeURIComponent(d.id));
    if (detail !== d || !d.ctx.alive() || !rec.harness) return;
    d.record = { ...d.record, harness: rec.harness, harness_by: rec.harness_by };
    paintHarness();
    paintComposer();
  } catch (err) {
    /* the next session frame asks again */
  } finally {
    d.harnessBusy = false;
  }
}

function onFrame(d, { event, data }) {
  switch (event) {
    case 'session': {
      const { has_harness: hasHarness, harness_by: harnessBy, ...rec } = data || {};
      // The stream never carries the harness; harness_by moves whenever it is set or replaced, so the two stay as read together.
      const stale = hasHarness && (!d.record.harness || harnessBy !== d.record.harness_by);
      d.record = { ...rec, harness: d.record.harness, harness_by: d.record.harness_by };
      if (!isOpen(d.record.state)) d.final = true;
      paintRecord();
      if (stale) loadHarness(d);
      syncInference();
      break;
    }
    case 'events': {
      const wasRunning = d.transcript.running;
      addEvents(d, data && data.events);
      if (wasRunning !== d.transcript.running) syncInference();
      break;
    }
    case 'confirmations':
      d.confirmations = (data && data.confirmations) || [];
      paintConfirmations();
      break;
    case 'presence':
      d.people = (data && data.people) || [];
      paint(byId('session-head'), headHtml(d.record));
      paintPeople();
      paintConfirmations();
      break;
    case 'bye':
      d.live = false;
      d.stream = null;
      if (data && data.reason === 'full') { pollNow(); break; }
      d.done = true;
      d.people = null;
      if (data && data.reason === 'access') {
        d.cut = true;
        d.record = { ...d.record, may_ask: false, may_share: false };
        paintRecord();
        setBanner('This session is no longer shared with you.');
        break;
      }
      d.final = true;
      refreshRecord().then(() => { if (detail === d && d.ctx.alive()) syncInference(); }).catch(() => {});
      break;
  }
}

function onStreamStatus(d, status) {
  d.live = status === 'live';
  if (status === 'live') {
    setStale(null);
  } else if (status === 'retrying') {
    setStale({ message: 'the connection was lost.' });
  } else {
    d.stream = null;
    d.people = null;
    paintRecord();
    pollNow();
  }
}

function startStream(d) {
  const guard = fn => (...args) => { if (detail === d && d.ctx.alive()) fn(d, ...args); };
  d.stream = openStream(`/api/sessions/${encodeURIComponent(d.id)}/stream`, {
    after: d.transcript.lastSeq, onFrame: guard(onFrame), onStatus: guard(onStreamStatus),
  });
}

// The link to the app is offered only to someone who has it: a person with at least one linked device.
async function findDevice(d) {
  try {
    const settings = await api.get('/api/settings');
    if (!settings || !settings.desktop || !settings.desktop.signin) return;
    const r = await api.get('/api/desktop/devices');
    if (detail !== d || !d.ctx.alive() || !(r.devices || []).length) return;
    d.hasDevice = true;
    paint(byId('session-head'), headHtml(d.record));
  } catch (err) {
    /* the link is simply not offered */
  }
}

function refusedHtml(err) {
  const head = `<div class="page-head"><div><div class="crumbs"><a href="/ui/sessions">Sessions</a></div><h1 class="page-title">Session</h1></div></div>`;
  const missing = err.status === 403 && err.data && err.data.missing;
  if (!missing) return head + errorHtml(err, err.status === 404 ? 'There is no such session, or you may not see it.' : 'The session could not be read.');
  return `${head}<section class="panel access-refused">
      <h2>Shared with you, but out of your reach</h2>
      <p>This session was shared with you, but it has used integrations that your access does not include, so you cannot open it.</p>
      <dl class="facts"><dt>It has used</dt><dd><div class="tool-chips">${grantHtml(missing)}</div></dd></dl>
      <p class="muted">An access admin can give you these; the person who shared the session cannot.</p>
    </section>`;
}

async function renderDetail(ctx) {
  const id = ctx.params.id;
  let rec;
  try {
    rec = await api.get('/api/sessions/' + encodeURIComponent(id));
  } catch (err) {
    if (ctx.alive()) ctx.root.innerHTML = refusedHtml(err);
    return;
  }
  if (!ctx.alive()) return;
  ctx.root.innerHTML = `<div id="session-head"></div>
    <div class="session-grid">
      <div class="session-main">
        <div id="session-composer"></div>
        <div id="session-queue"></div>
        <div id="session-confirmations"></div>
        <section class="panel transcript-panel">
          <h2>Transcript</h2>
          <div class="detail-banner" id="session-stale" hidden></div>
          <div class="empty" id="session-empty">Loading…</div>
          <div class="transcript" id="session-transcript"></div>
        </section>
      </div>
      <aside class="session-side">
        <section class="panel" id="session-people-panel" hidden><h2>In this session <small id="session-people-count"></small></h2><div id="session-people"></div></section>
        <section class="panel"><h2>Session</h2><div id="session-facts"></div></section>
        <section class="panel"><h2>Why this harness</h2><div id="session-harness"></div></section>
      </aside>
    </div>`;
  const openerId = rec.opener && rec.opener.id;
  const transcript = new Transcript(byId('session-transcript'), {
    roleOf: p => (rec.kind !== 'console' || !p || !p.id ? '' : p.id === openerId ? 'opener' : 'collaborator'),
  });
  for (const [key, text] of Object.entries(rememberedPrompts())) transcript.setPrompt(key, text, state.me);
  const d = {
    id, ctx, record: rec, transcript, confirmations: [], polls: 0, failures: 0, timer: 0, done: false, final: false,
    inference: { count: 0, busy: false, shown: new Set(), route: null, plan: null },
    stream: null, live: false, polling: false, cut: false, people: null, hasDevice: false, harnessBusy: false,
    presence: { state: 'here', at: 0, idle: 0 },
  };
  detail = d;
  paintRecord();
  if (desktop) desktop.viewing(id);
  else findDevice(d);
  startStream(d);
}

function onVisible() {
  const d = detail;
  if (!d) return;
  const visible = document.visibilityState === 'visible';
  if (d.live) {
    clearTimeout(d.presence.idle);
    sendPresence(visible ? 'here' : 'away');
  } else if (visible && d.polling && !d.done) {
    pollNow();
  }
}

function leaveDetail() {
  const d = detail;
  detail = null;
  if (!d) return;
  clearTimeout(d.presence.idle);
  if (d.stream) d.stream.close();
  if (desktop) desktop.viewing(null);
}

export default {
  render(ctx) {
    leaveDetail();
    document.addEventListener('visibilitychange', onVisible);
    return ctx.params.id ? renderDetail(ctx) : renderList(ctx);
  },

  leave() {
    document.removeEventListener('visibilitychange', onVisible);
    leaveDetail();
  },

  actions: {
    ...shareActions,

    async compose(el, e, ctx) {
      const d = detail;
      if (d) {
        const sent = await submitComposer(`/api/sessions/${encodeURIComponent(d.id)}/prompts`, ctx);
        if (detail !== d) return;
        if (sent) {
          if (sent.out && sent.out.prompt) d.transcript.setPrompt(sent.out.prompt, sent.text, state.me);
          restPresence(d);
          paintComposer();
          nudge();
        }
        return;
      }
      const sent = await submitComposer('/api/sessions', ctx);
      const path = sent && sent.out ? sessionPath(sent.out.session) : '';
      if (path) ctx.go(path);
    },

    'compose-key': (el) => { el.form.requestSubmit(); },

    'compose-typing'() {
      const d = detail;
      if (!d || !d.live) return;
      clearTimeout(d.presence.idle);
      d.presence.idle = setTimeout(() => { if (detail === d) restPresence(d); }, DRAFTING_IDLE_MS);
      if (d.presence.state !== 'drafting' || Date.now() - d.presence.at >= DRAFTING_EVERY_MS) sendPresence('drafting');
    },

    'day-step': (el, e, ctx) => ctx.go('/ui/sessions?day=' + shiftDay(list.day, Number(el.dataset.value))),

    'day-pick': (el, e, ctx) => { if (/^\d{4}-\d{2}-\d{2}$/.test(el.value)) ctx.go('/ui/sessions?day=' + el.value); },

    'share-session'() {
      const d = detail;
      if (!d) return null;
      return openShare(d.id, share => {
        if (detail !== d) return;
        d.record = { ...d.record, share };
        paintRecord();
        nudge();
      }, d.ctx.alive);
    },

    'open-window'() {
      const path = detail && sessionPath(detail.id);
      if (desktop && path) desktop.openWindow(path + '?window=session');
    },

    async 'withdraw-prompt'(el) {
      const d = detail;
      if (!d) return;
      const key = el.dataset.key;
      el.disabled = true;
      let out;
      try {
        out = await api.del(`/api/sessions/${encodeURIComponent(d.id)}/prompts/${encodeURIComponent(key)}`);
      } finally {
        el.disabled = false;
      }
      if (detail !== d) return;
      if (out && out.withdrawn === false) {
        await uiAlert('That request is no longer waiting: it has started or was already removed.', { title: 'Nothing to withdraw' });
      } else {
        d.record = { ...d.record, pending: (d.record.pending || []).filter(p => p.key !== key) };
        paintRecord();
      }
      nudge();
    },

    async 'stop-turn'(el) {
      const d = detail;
      if (!d) return;
      const yes = await uiConfirm('The request in progress is interrupted. The session stays open and can take another request.', { title: 'Stop this turn?', tone: 'danger', okLabel: 'Stop' });
      if (!yes || detail !== d) return;
      el.disabled = true;
      painted.delete(byId('session-head'));
      const out = await api.post(`/api/sessions/${encodeURIComponent(d.id)}/stop`);
      if (detail !== d) return;
      if (out && out.stopping === false) el.textContent = 'Nothing to stop';
      nudge();
    },

    async 'confirm-answer'(el) {
      const d = detail;
      if (!d) return;
      const card = el.closest('.confirm-card');
      const errEl = card.querySelector('[data-role="confirm-error"]');
      card.querySelectorAll('button').forEach(b => { b.disabled = true; });
      errEl.textContent = '';
      try {
        await api.post(`/api/sessions/${encodeURIComponent(d.id)}/confirmations/${encodeURIComponent(el.dataset.id)}`, { approve: el.dataset.value === 'approve' });
      } catch (err) {
        if (detail !== d) return;
        if (err.status !== 404) {
          errEl.textContent = err.status === 403 ? `The server refused: ${err.message}` : err.message;
          card.querySelectorAll('button').forEach(b => { b.disabled = false; });
          return;
        }
      }
      if (detail !== d) return;
      painted.delete(byId('session-confirmations'));
      if (d.polling) pollNow();
      else await refreshConfirmations();
    },
  },
};
