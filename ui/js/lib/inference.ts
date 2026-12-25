import type { SessionsInference as Inference } from '../api.gen.js';
import { own } from '../data.js';
import { html, nothing } from '../view.js';
import { fmtInt, plural, hasTime, fmtDateTime, capital } from '../format.js';
import { openSheet } from './sheet.js';
import { icon } from '../parts/icons.js';
import { status } from '../parts/marks.js';
import type { MarkKind } from '../parts/marks.js';
import { facts, sectionHead, fold } from '../parts/layout.js';

type Kind = 'ok' | 'paused' | 'failed';

// rewrite is a task sessions recorded before follow-ups went to their session as written.
const FALLBACKS: Record<string, string> = {
  route: 'the session got the default model on a pod for any kind of work',
  plan: 'the session got the default harness and the person\'s own words',
  rewrite: 'the person\'s words went through unchanged',
};

const OUTCOMES: Record<string, [kind: Kind, label: string, why: string]> = {
  used: ['ok', 'used', ''],
  busy: ['paused', 'busy', 'No slot of the inference model was free, so'],
  slow: ['failed', 'too slow', 'It did not answer in time, so'],
  down: ['failed', 'unreachable', 'It could not be reached, so'],
  invalid: ['failed', 'unusable', 'It could not take the request, or its answer could not be used, so'],
  cancelled: ['paused', 'cancelled', 'The call was cancelled, so'],
};

const MARKS: Record<Kind, MarkKind> = { ok: 'done', paused: 'paused', failed: 'failed' };

/** What a call's outcome is called on screen. */
export const outcomeLabel = (outcome: string) => (own(OUTCOMES, outcome) || [])[1] || outcome;

const seconds = (ms: number) => `${(Number(ms) / 1000).toFixed(1)} s`;

function taskLabel(rec: Inference) {
  const used = rec.outcome === 'used';
  if (rec.task === 'route') return used ? 'picked the model and the pod size' : 'tried to pick the model and the pod size';
  if (rec.task === 'plan') return used ? 'prepared this request' : 'tried to prepare this request';
  if (rec.task === 'rewrite') {
    if (!used) return 'tried to rewrite this follow-up';
    return rec.rewritten ? 'rewrote this follow-up' : 'kept this follow-up as written';
  }
  return rec.task || 'made a call';
}

function verdict(rec: Inference): { mark: MarkKind; word: string; why: string } {
  if (rec.outcome === 'used' && !rec.applied) {
    return { mark: 'paused', word: 'Too late', why: 'It answered after the session had already taken the request, so the session went ahead without it.' };
  }
  const [kind, label, why] = own(OUTCOMES, rec.outcome) || ['paused', rec.outcome || 'unknown', ''];
  const fallback = own(FALLBACKS, rec.task) || 'the session went ahead without it';
  return { mark: MARKS[kind], word: capital(label), why: why ? `${why} ${fallback}.` : '' };
}

function prettyAnswer(text: string) {
  try {
    const parsed: unknown = JSON.parse(text);
    if (parsed && typeof parsed === 'object') return JSON.stringify(parsed, null, 2);
  } catch { /* the raw text is what it wrote */ }
  return text;
}

/** The verdict of one call as a shape and a word. */
export function inferenceStatus(rec: Inference) {
  const v = verdict(rec);
  return status(v.mark, v.word);
}

function folded(open: Set<string>, key: string, title: unknown, note: string, toggle: (key: string) => void, body: () => unknown) {
  const on = open.has(key);
  return html`<div>
    ${fold({ open: on, text: title, onToggle: () => toggle(key), after: true })}
    ${note ? html`<p class="small dim">${note}</p>` : nothing}
    ${on ? body() : nothing}
  </div>`;
}

const textBlock = (text: unknown) => html`<pre class="output mono as-written" tabindex="0">${text}</pre>`;

/** Opens the sheet of one call the inference model made: what it read, what it answered and what the session was given. */
export function openInference(rec: Inference) {
  const v = verdict(rec);
  const open = new Set<string>();
  const input = rec.input || [];
  const tokens = [rec.read ? `${fmtInt(rec.read)} read` : '', rec.cached ? `${fmtInt(rec.cached)} cached` : '', rec.wrote ? `${fmtInt(rec.wrote)} written` : ''].filter(Boolean).join(', ');
  const notes = [
    v.why,
    rec.outcome !== 'used' && !rec.sent ? 'The request never reached the inference model.' : '',
    rec.withheld ? 'Not stored: what it read and answered could carry data from a sensitive integration, so its text is kept out.' : '',
  ].filter(Boolean);
  let sheet: ReturnType<typeof openSheet> | null = null;
  const toggle = (key: string) => {
    if (!open.delete(key)) open.add(key);
    if (sheet) sheet.redraw();
  };
  sheet = openSheet({
    title: `The inference model ${taskLabel(rec)}`,
    note: hasTime(rec.at) ? `Called ${fmtDateTime(rec.at)}` : '',
    wide: true,
    page: 'session',
    view: () => html`<div class="stack">
      <div>
        <p>${status(v.mark, v.word)}</p>
        ${notes.map(n => html`<p class="pane-text">${n}</p>`)}
        ${facts([
          ['Took', seconds(rec.took_ms)],
          ['Tokens', tokens],
          ['Model', rec.model ? html`<span class="code">${rec.model}</span>` : ''],
          ['Error', rec.detail ? html`<span class="code wrap">${rec.detail}</span>` : ''],
        ])}
      </div>
      ${rec.answer ? html`<section>${sectionHead('What it answered', null, { sub: true })}<pre class="output mono" tabindex="0">${prettyAnswer(rec.answer)}</pre></section>` : nothing}
      ${rec.delivered ? html`<section>${sectionHead('What the session was given', null, { sub: true })}${textBlock(rec.delivered)}</section>` : nothing}
      ${input.length ? html`<section>
        ${sectionHead(rec.sent ? 'What it read' : 'What it would have read', plural(input.length, 'part'), { sub: true })}
        ${input.map((block, i) => folded(open, `read-${i}`, block.name, '', toggle, () => (block.text ? textBlock(block.text) : html`<p class="none dim small">Its text is not stored.</p>`)))}
      </section>` : nothing}
      ${rec.instructions ? html`<section>
        ${sectionHead('Its instructions', null, { sub: true })}
        ${folded(open, 'instructions', 'Show the instructions', 'The same for every request with the same skills and access.', toggle, () => textBlock(rec.instructions))}
      </section>` : nothing}
    </div>`,
  });
}

/** One call the inference model made for a request, as a row that opens the whole of it. */
export function inferenceRow(rec: Inference) {
  return html`<button type="button" class="step" aria-haspopup="dialog" @click=${() => openInference(rec)}>
    <span class="step-name">The inference model ${taskLabel(rec)}</span>
    <span class="small">${inferenceStatus(rec)}</span>
    <span class="num dim small">${seconds(rec.took_ms)}</span>
    ${icon('opens', { size: 16 })}
  </button>`;
}
