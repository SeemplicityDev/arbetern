import { elem, escapeHtml, fmtInt, statusPillHtml } from '../dom.js';

// rewrite is a task sessions recorded before follow-ups went to their session as written.
const FALLBACKS = {
  route: 'the session got the default model on a pod for any kind of work',
  plan: 'the session got the default harness and the person\'s own words',
  rewrite: 'the person\'s words went through unchanged',
};

const OUTCOMES = {
  used: ['ok', 'used', ''],
  busy: ['paused', 'busy', 'No slot of the inference model was free, so'],
  slow: ['failed', 'too slow', 'It did not answer in time, so'],
  down: ['failed', 'unreachable', 'It could not be reached, so'],
  invalid: ['failed', 'unusable', 'It could not take the request, or its answer could not be used, so'],
  cancelled: ['paused', 'cancelled', 'The call was cancelled, so'],
};

/** What a call's outcome is called on screen. */
export const outcomeLabel = outcome => (OUTCOMES[outcome] || [])[1] || outcome;

const seconds = ms => `${(Number(ms) / 1000).toFixed(1)} s`;

function taskLabel(rec) {
  const used = rec.outcome === 'used';
  if (rec.task === 'route') return used ? 'picked the model and the pod size' : 'tried to pick the model and the pod size';
  if (rec.task === 'plan') return used ? 'prepared this request' : 'tried to prepare this request';
  if (rec.task === 'rewrite') {
    if (!used) return 'tried to rewrite this follow-up';
    return rec.rewritten ? 'rewrote this follow-up' : 'kept this follow-up as written';
  }
  return rec.task || 'call';
}

function verdict(rec) {
  if (rec.outcome === 'used' && !rec.applied) {
    return [['paused', 'too late', ''], 'It answered after the session had already taken the request, so the session went ahead without it.'];
  }
  const [cls, label, why] = OUTCOMES[rec.outcome] || ['paused', rec.outcome || 'unknown', ''];
  const fallback = FALLBACKS[rec.task] || 'the session went ahead without it';
  return [[cls, label, ''], why ? `${why} ${fallback}.` : ''];
}

function prettyAnswer(text) {
  try {
    const parsed = JSON.parse(text);
    if (parsed && typeof parsed === 'object') return JSON.stringify(parsed, null, 2);
  } catch (e) { /* the raw text is what it wrote */ }
  return text;
}

function sectionHtml(title, body) {
  return `<h4 class="inf-h">${escapeHtml(title)}</h4><pre class="content">${escapeHtml(body)}</pre>`;
}

function readHtml(rec) {
  const input = rec.input || [];
  if (!input.length) return '';
  const names = input.map(b => b.name).join(' · ');
  const blocks = input.map(b => `<div class="inf-block"><div class="inf-block-name">${escapeHtml(b.name)}</div>${b.text ? `<pre class="content">${escapeHtml(b.text)}</pre>` : ''}</div>`).join('');
  return `<details class="inf-sub"><summary><strong>${rec.sent ? 'What it read' : 'What it would have read'}</strong><span>${escapeHtml(names)}</span></summary>${blocks}</details>`;
}

/** A collapsible card of one call the inference model made for a request: what it read, what it answered and what the session got. */
export function inferenceNode(rec) {
  const [pill, why] = verdict(rec);
  const tokens = [rec.read ? `${fmtInt(rec.read)} read` : '', rec.cached ? `${fmtInt(rec.cached)} cached` : '', rec.wrote ? `${fmtInt(rec.wrote)} written` : ''].filter(Boolean).join(' · ');
  const facts = [
    ['Took', escapeHtml(seconds(rec.took_ms))],
    tokens ? ['Tokens', escapeHtml(tokens)] : null,
    rec.model ? ['Model', `<code>${escapeHtml(rec.model)}</code>`] : null,
    rec.detail ? ['Error', `<code>${escapeHtml(rec.detail)}</code>`] : null,
  ].filter(Boolean);
  const notes = [
    why,
    rec.outcome !== 'used' && !rec.sent ? 'The request never reached the inference model.' : '',
    rec.withheld ? 'Not stored: what it read and answered could carry data from a sensitive integration, so its text is kept out.' : '',
  ].filter(Boolean);
  const node = elem('details', 'inference');
  node.innerHTML = `<summary>
      <span class="inf-title"><strong>Inference model</strong><span>${escapeHtml(taskLabel(rec))}</span></span>
      <span class="inf-state">${statusPillHtml(pill)}<span class="inf-took">${escapeHtml(seconds(rec.took_ms))}</span></span>
    </summary>
    <div class="inf-body">
      ${notes.map(n => `<p class="inf-why">${escapeHtml(n)}</p>`).join('')}
      <dl class="facts">${facts.map(([k, v]) => `<dt>${escapeHtml(k)}</dt><dd>${v}</dd>`).join('')}</dl>
      ${rec.answer ? sectionHtml('What it answered', prettyAnswer(rec.answer)) : ''}
      ${rec.delivered ? sectionHtml('What the session was given', rec.delivered) : ''}
      ${readHtml(rec)}
      ${rec.instructions ? `<details class="inf-sub"><summary><strong>Its instructions</strong><span>the same for every request with the same skills and access</span></summary><pre class="content">${escapeHtml(rec.instructions)}</pre></details>` : ''}
    </div>`;
  return node;
}

/** The pill and time of one call, for a one-line summary. */
export function inferenceLine(rec) {
  const [pill] = verdict(rec);
  return `${statusPillHtml(pill)} <span class="muted small">${escapeHtml(seconds(rec.took_ms))}</span>`;
}
