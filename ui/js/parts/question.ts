import { html, nothing } from '../view.js';
import { fmtTime } from '../format.js';
import { act } from '../lib/toast.js';
import { deadlineOf } from '../lib/questions.js';
import type { NamedTool } from '../lib/tools.js';
import { mark } from './marks.js';
import { ago } from './people.js';

const clock = (ms: number) => `${fmtTime(new Date(ms).toISOString())} UTC`;

/** A write that waits for the person's answer: what is asked, whole and in the server's words, and the two answers. */
export function questionBand(asked: { id: string; tool: string; summary: string; askedAt: string }, { named, from, busy = false, onAnswer }: { named: NamedTool; from?: unknown; busy?: boolean; onAnswer: (approve: boolean) => unknown }) {
  const until = deadlineOf(asked.askedAt);
  const time = !until ? ''
    : until > Date.now() ? ` Without an answer by ${clock(until)}, arbetern goes on without it.`
      : ` The time to answer ended at ${clock(until)}, so arbetern may have gone on without it.`;
  const answer = (approve: boolean) => act(() => onAnswer(approve), 'Your answer was not sent.');
  return html`<section class="gate band bleed" aria-labelledby="question-${asked.id}">
    <span>${mark('asks', 22)}</span>
    <div>
      <h2 id="question-${asked.id}">${asked.tool ? `${named.name}?` : 'Make this write?'}</h2>
      <p class="small">${from || 'arbetern'} asked ${ago(asked.askedAt)}. The write${named.place ? ` to ${named.place}` : ''} is made only if you approve it.${time}</p>
    </div>
    ${asked.summary ? html`<pre class="gate-ask mono" tabindex="0" aria-label="What is asked">${asked.summary}</pre>` : nothing}
    <div class="gate-foot">
      <div class="actions">
        <button type="button" class="button" ?disabled=${busy} @click=${answer(false)}>Deny</button>
        <button type="button" class="button primary" ?disabled=${busy} @click=${answer(true)}>Approve</button>
      </div>
      <p class="small">Only you can answer: this request runs with your access.</p>
    </div>
  </section>`;
}
