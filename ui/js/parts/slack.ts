import type { SessionsPost as Post } from '../api.gen.js';
import { html, nothing } from '../view.js';
import { fmtDateTime, plural, safeExternalUrl } from '../format.js';
import { outLink } from './layout.js';

const THREADS_SHOWN = 3;

/** Where a Slack channel opens in Slack. */
export const slackChannel = (id: string) => `https://slack.com/app_redirect?channel=${encodeURIComponent(id)}`;

/** The Slack threads arbetern wrote in, the newest first; one whose address is not known leads to its channel. */
export function slackThreads(posts: Post[] | undefined) {
  const list = [...(posts || [])].reverse();
  if (!list.length) return '';
  const more = list.length - THREADS_SHOWN;
  return html`${list.slice(0, THREADS_SHOWN).map(p => html`<div>${outLink(safeExternalUrl(p.url) || slackChannel(p.channel), `Thread of ${fmtDateTime(p.at)}`)}</div>`)}
    ${more > 0 ? html`<div class="dim">and ${plural(more, 'earlier thread')}</div>` : nothing}`;
}
