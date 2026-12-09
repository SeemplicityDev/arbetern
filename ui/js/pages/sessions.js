import * as api from '../api.js';
import {
  byId, escapeHtml, emptyHtml, errorHtml, statusPillHtml, timeCellHtml, tagHtml, chipsHtml, personLabel, hasTime,
  fmtDateTime, timeAgo, fmtInt, tok, money, utcDay, safeId, sessionPath, dataTable,
} from '../dom.js';
import { state, hasRole } from '../state.js';
import { uiConfirm } from '../lib/dialog.js';
import { Transcript } from '../lib/transcript.js';
import { inferenceNode, inferenceLine } from '../lib/inference.js';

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

function composerHtml(placeholder, button, hint) {
  return `<form class="composer panel" data-action="compose">
      <textarea class="form-textarea composer-input" id="composer-text" rows="3" maxlength="60000" placeholder="${escapeHtml(placeholder)}" data-enter="compose-key"></textarea>
      <div class="composer-foot">
        <span class="composer-hint" id="composer-note">${escapeHtml(hint)}</span>
        <button class="btn-mini primary" type="submit" id="composer-send">${escapeHtml(button)}</button>
      </div>
    </form>`;
}

async function submitComposer(url, ctx) {
  const input = byId('composer-text');
  const note = byId('composer-note');
  const send = byId('composer-send');
  const text = input.value.trim();
  if (!text) { input.focus(); return null; }
  send.disabled = true;
  note.classList.remove('error');
  note.textContent = 'Sending…';
  try {
    const out = await api.post(url, { text });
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

function sessionRowHtml(s, everyone) {
  const href = sessionPath(s.id);
  const title = s.title || '(untitled)';
  return `<td>${href ? `<a class="row-link" href="${href}">${escapeHtml(title)}</a>` : escapeHtml(title)}</td>
    <td>${tagHtml(kindLabel(s.kind), s.kind)}</td>
    <td>${statePill(s)}${s.reason && !isOpen(s.state) ? ` <span class="muted small">${escapeHtml(reasonLabel(s.reason))}</span>` : ''}</td>
    ${everyone ? `<td class="mono small">${escapeHtml(s.opener || '')}</td>` : ''}
    ${timeCellHtml(s.created_at)}`;
}

function loadOpen(ctx) {
  return api.swr('/api/sessions', r => {
    if (!ctx.alive()) return;
    const el = byId('open-sessions');
    if (r.error) { el.innerHTML = errorHtml(r.error, 'The open sessions could not be listed.'); return; }
    const everyone = hasRole('state_viewer');
    const rows = (r.data.sessions || []).slice().sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)));
    byId('open-meta').textContent = rows.length ? `${fmtInt(rows.length)} open` : '';
    dataTable(el, everyone ? 'No session is open.' : 'You have no open session. Ask something above, or mention the assistant in Slack.',
      ['Session', 'Kind', 'State', ...(everyone ? ['Opened by'] : []), 'Started'], rows, s => sessionRowHtml(s, everyone));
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
      ['Session', 'Kind', 'Outcome', ...(everyone ? ['Opened by'] : []), 'Started', 'Ended'], rows,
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
        <p class="page-desc">Every request runs as a session in its own pod. ${everyone ? 'As a state viewer you see everyone\'s sessions.' : 'These are the sessions you opened.'}</p>
      </div>
    </div>
    ${composerHtml('Ask the assistant something. It can only reach what you can.', 'Start session', 'Enter sends, Shift+Enter adds a line.')}
    <section class="panel">
      <h2>Open now <small id="open-meta"></small></h2>
      <div id="open-sessions" class="scroll-x">${emptyHtml('Loading…')}</div>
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
  ctx.every(POLL_LIST_MS, () => loadOpen(ctx));
}

function shiftDay(day, by) {
  const t = new Date(day + 'T00:00:00Z').getTime() + by * 86400000;
  const next = new Date(t).toISOString().slice(0, 10);
  return next > utcDay() ? utcDay() : next;
}

/* Detail */

let detail = null;

function grantHtml(g) {
  const read = (g && g.read) || [];
  const write = new Set((g && g.write) || []);
  if (!read.length && !write.size) return '<span class="muted">nothing</span>';
  const all = [...new Set([...read, ...write])].sort();
  return all.map(i => `<code class="tool-chip${write.has(i) ? ' rw' : ''}" title="${write.has(i) ? 'read and write' : 'read only'}">${escapeHtml(i)}${write.has(i) ? ' <b>rw</b>' : ''}</code>`).join('');
}

function personHtml(p) {
  if (!p || !p.id) return '<span class="muted">nobody</span>';
  const label = personLabel(p);
  const sub = [p.kind === 'service' ? 'service principal' : '', label !== p.id ? p.id : '', p.external ? 'external' : ''].filter(Boolean).join(' · ');
  return `<span class="who">${escapeHtml(label)}${sub ? `<small>${escapeHtml(sub)}</small>` : ''}</span>`;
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
    ['Opened by', personHtml(s.opener)],
    [speaking ? 'Speaking now' : 'Last spoke', personHtml(speaking || last || s.opener)],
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
  return `<dl class="facts">${rows.map(([k, v]) => `<dt>${escapeHtml(k)}</dt><dd>${v}</dd>`).join('')}</dl>`;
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
    return ['planner', 'inference model', `The inference model (the planner) read the opening request and chose the skills and model tier below.${seen}`];
  }
  if (h.source !== 'default') return ['', h.source || 'unknown', 'The record does not say how this harness was chosen.'];
  if (isOpen(s.state) && hasTime(s.harness_by)) {
    return ['default', 'preparing', 'The inference model (the planner) is still preparing the opening request; until it answers, the session holds the default harness.'];
  }
  const why = (h.notes || []).length ? ' The notes say why.'
    : plan && plan.outcome === 'used' && !plan.applied ? ' It answered after the session had already started.' : '';
  return ['default', 'default', `The inference model (the planner) did not shape this harness, so the session got the default one: every tool the person may use, no skills and the general model.${why}${seen}`];
}

const sectionTitles = text => [...String(text || '').matchAll(/^# (.+)$/gm)].map(m => m[1].trim());

function harnessHtml(s, plan) {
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
    ${plan ? `<div class="harness-plan"><span>Inference model</span>${inferenceLine(plan)}</div>` : ''}
    ${notes.length ? `<ul class="harness-notes">${notes.map(n => `<li>${escapeHtml(n)}</li>`).join('')}</ul>` : ''}
    <h3 class="harness-group">Chosen when the session opened</h3>
    <dl class="facts">
      <dt>Model</dt><dd><code>${escapeHtml(h.model || '—')}</code></dd>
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

function headHtml(s) {
  const mine = state.me && s.opener && s.opener.id === state.me.id;
  const speaking = state.me && s.turn && s.turn.speaker && s.turn.speaker.id === state.me.id;
  const canStop = s.state === 'live' && s.turn && (mine || speaking);
  return `<div class="page-head detail-head">
      <div class="detail-title">
        <div class="crumbs"><a href="/ui/sessions">Sessions</a></div>
        <h1 class="page-title">${escapeHtml(s.title || '(untitled session)')}</h1>
        <div class="detail-tags">${tagHtml(kindLabel(s.kind), s.kind)}${statePill(s)}${s.turn ? statusPillHtml(['info', 'turn in progress', '']) : ''}<code class="mono small">${escapeHtml(s.id)}</code></div>
      </div>
      <div class="page-actions detail-actions">
        ${canStop ? `<button type="button" class="btn-mini danger" data-action="stop-turn"${s.stop ? ' disabled' : ''}>${s.stop ? 'Stopping…' : 'Stop this turn'}</button>` : ''}
      </div>
    </div>`;
}

function confirmationsHtml(listOf) {
  if (!listOf.length) return '';
  const meId = state.me && state.me.id;
  return listOf.map(c => {
    const id = escapeHtml(c.id);
    const mine = c.speaker === meId;
    return `<div class="confirm-card" data-id="${id}">
        <div class="confirm-head"><strong>Waiting for a confirmation</strong><code>${escapeHtml(c.tool)}</code><span class="muted small" title="${escapeHtml(fmtDateTime(c.asked_at))}">asked ${escapeHtml(timeAgo(c.asked_at))}</span></div>
        <pre class="content confirm-summary">${escapeHtml(c.summary)}</pre>
        <div class="confirm-foot">
          ${mine
            ? `<span class="muted small">This write runs only if you approve it.</span>
               <div class="actions"><button type="button" class="btn-mini danger" data-action="confirm-answer" data-id="${id}" data-value="deny">Deny</button><button type="button" class="btn-mini primary" data-action="confirm-answer" data-id="${id}" data-value="approve">Approve</button></div>`
            : `<span class="muted small">Only the person who asked (<code>${escapeHtml(c.speaker)}</code>) may answer.</span>`}
        </div>
        <div class="form-error" data-role="confirm-error"></div>
      </div>`;
  }).join('');
}

function paintHarness() {
  const d = detail;
  const harness = byId('session-harness');
  const open = new Set([...harness.querySelectorAll('details[open]')].map(x => x.dataset.key));
  harness.innerHTML = harnessHtml(d.record, d.inference.plan);
  harness.querySelectorAll('details').forEach(x => { if (open.has(x.dataset.key)) x.open = true; });
}

function paintRecord() {
  const d = detail;
  const s = d.record;
  d.ctx.title(s.title || 'Session');
  byId('session-head').innerHTML = headHtml(s);
  byId('session-facts').innerHTML = factsHtml(s);
  paintHarness();

  const mine = state.me && s.opener && s.opener.id === state.me.id;
  const composer = byId('session-composer');
  const wantComposer = s.kind === 'console' && mine && isOpen(s.state);
  if (wantComposer && !composer.firstElementChild) {
    composer.innerHTML = composerHtml('Send a follow-up to this session.', 'Send follow-up', 'Enter sends, Shift+Enter adds a line.');
  } else if (!wantComposer) {
    composer.innerHTML = s.kind === 'console' && mine
      ? '<div class="note-line">This session has ended. Start a new one from <a href="/ui/sessions">Sessions</a>.</div>'
      : s.kind === 'thread' ? '<div class="note-line">This session belongs to a Slack thread: follow up there.</div>' : '';
  }

  for (const p of [s.turn, ...(s.pending || [])]) {
    if (p && p.key) d.transcript.setPrompt(p.key, p.original || p.text, p.speaker);
  }
  const waiting = (s.pending || []).length;
  byId('session-queue').textContent = waiting ? `${fmtInt(waiting)} more request${waiting === 1 ? '' : 's'} waiting for this turn to end.` : '';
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
        if (rec.task === 'plan' && !d.inference.plan) d.inference.plan = rec;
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
  const sig = d.confirmations.map(c => c.id).join(',');
  if (sig !== d.confirmSig) {
    d.confirmSig = sig;
    byId('session-confirmations').innerHTML = confirmationsHtml(d.confirmations);
  }
}

function setStale(err) {
  const el = byId('session-stale');
  if (!el) return;
  el.hidden = !err;
  el.textContent = err ? `Live updates paused: ${err.message} Retrying.` : '';
}

async function tick() {
  const d = detail;
  if (!d || !d.ctx.alive()) return;
  let delay = POLL_IDLE_MS;
  if (document.visibilityState === 'visible') {
    try {
      const wasRunning = d.transcript.running;
      const r = await api.get(`/api/sessions/${encodeURIComponent(d.id)}/events?after=${d.transcript.lastSeq}`);
      if (detail !== d || !d.ctx.alive()) return;
      const nearEnd = window.innerHeight + window.scrollY >= document.body.scrollHeight - 120;
      const added = d.transcript.add(r.events);
      if (!isOpen(r.state)) d.final = true;
      d.polls++;
      const boundary = wasRunning !== d.transcript.running;
      if (r.state !== d.record.state || boundary || (added && !d.record.harness) || d.polls % 5 === 0) await refreshRecord();
      if (detail !== d || !d.ctx.alive()) return;
      if (isOpen(d.record.state) || d.confirmations.length) await refreshConfirmations();
      if (detail !== d || !d.ctx.alive()) return;
      syncInference();
      if (added) { paintEmpty(); if (nearEnd) window.scrollTo(0, document.body.scrollHeight); }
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
  d.timer = d.ctx.later(delay, tick);
}

function pollNow() {
  const d = detail;
  if (!d) return;
  clearTimeout(d.timer);
  d.done = false;
  tick();
}

async function renderDetail(ctx) {
  const id = ctx.params.id;
  let rec;
  try {
    rec = await api.get('/api/sessions/' + encodeURIComponent(id));
  } catch (err) {
    if (!ctx.alive()) return;
    ctx.root.innerHTML = `<div class="page-head"><div><div class="crumbs"><a href="/ui/sessions">Sessions</a></div><h1 class="page-title">Session</h1></div></div>`
      + errorHtml(err, err.status === 404 ? 'There is no such session, or you may not see it.' : 'The session could not be read.');
    return;
  }
  if (!ctx.alive()) return;
  ctx.root.innerHTML = `<div id="session-head"></div>
    <div class="session-grid">
      <div class="session-main">
        <div id="session-composer"></div>
        <div id="session-confirmations"></div>
        <section class="panel transcript-panel">
          <h2>Transcript <small id="session-queue"></small></h2>
          <div class="detail-banner" id="session-stale" hidden></div>
          <div class="empty" id="session-empty">Loading…</div>
          <div class="transcript" id="session-transcript"></div>
        </section>
      </div>
      <aside class="session-side">
        <section class="panel"><h2>Session</h2><div id="session-facts"></div></section>
        <section class="panel"><h2>Why this harness</h2><div id="session-harness"></div></section>
      </aside>
    </div>`;
  const transcript = new Transcript(byId('session-transcript'));
  for (const [key, text] of Object.entries(rememberedPrompts())) transcript.setPrompt(key, text, state.me);
  detail = {
    id, ctx, record: rec, transcript, confirmations: [], confirmSig: '', polls: 0, failures: 0, timer: 0, done: false, final: false,
    inference: { count: 0, busy: false, shown: new Set(), plan: null },
  };
  paintRecord();
  tick();
}

function onVisible() {
  if (detail && document.visibilityState === 'visible' && !detail.done) pollNow();
}

export default {
  render(ctx) {
    detail = null;
    document.addEventListener('visibilitychange', onVisible);
    return ctx.params.id ? renderDetail(ctx) : renderList(ctx);
  },

  leave() {
    document.removeEventListener('visibilitychange', onVisible);
    detail = null;
  },

  actions: {
    async compose(el, e, ctx) {
      if (detail) {
        const sent = await submitComposer(`/api/sessions/${encodeURIComponent(detail.id)}/prompts`, ctx);
        if (sent && detail) {
          if (sent.out && sent.out.prompt) detail.transcript.setPrompt(sent.out.prompt, sent.text, state.me);
          pollNow();
        }
        return;
      }
      const sent = await submitComposer('/api/sessions', ctx);
      const path = sent && sent.out ? sessionPath(sent.out.session) : '';
      if (path) ctx.go(path);
    },

    'compose-key': (el) => { el.form.requestSubmit(); },

    'day-step': (el, e, ctx) => ctx.go('/ui/sessions?day=' + shiftDay(list.day, Number(el.dataset.value))),

    'day-pick': (el, e, ctx) => { if (/^\d{4}-\d{2}-\d{2}$/.test(el.value)) ctx.go('/ui/sessions?day=' + el.value); },

    async 'stop-turn'(el) {
      const d = detail;
      if (!d) return;
      const yes = await uiConfirm('The request in progress is interrupted. The session stays open and can take another request.', { title: 'Stop this turn?', tone: 'danger', okLabel: 'Stop' });
      if (!yes || detail !== d) return;
      el.disabled = true;
      const out = await api.post(`/api/sessions/${encodeURIComponent(d.id)}/stop`);
      if (detail !== d) return;
      if (out && out.stopping === false) el.textContent = 'Nothing to stop';
      pollNow();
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
      d.confirmSig = '?';
      pollNow();
    },
  },
};
