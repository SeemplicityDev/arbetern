import type { CommandsUserContextMetrics, CommandsUserContextTurn } from '../../api.gen.js';
import { html } from '../../view.js';
import { fmtDay, fmtInt, hasTime } from '../../format.js';
import { icon } from '../../parts/icons.js';
import { person } from '../../parts/people.js';
import { UNNAMED_CHANNEL } from '../../parts/memory.js';

export const CONTEXT = '/ui/context';
export const CHANNELS = `${CONTEXT}?tab=channel`;
export const PROFILES = `${CONTEXT}?tab=profile`;
export const REQUESTS = `${CONTEXT}?tab=request`;
export const OWN_PROFILE = '/ui/profile';

const CHANNEL_ID = /^[A-Z0-9]{2,24}$/;
const PERSON_ID = /^[A-Za-z0-9_-]{1,80}$/;
const DIRECT = /^D/;

/** The console address of a channel's page; '' for a direct message, which has none, and for an id an address cannot carry. */
export const channelPath = (id: string | undefined) => (id && CHANNEL_ID.test(id) && !DIRECT.test(id) ? `/ui/channel/${id}` : '');

/** The console address of a person's profile; '' when their id is not one an address can carry. */
export const personPath = (id: string | undefined) => (id && PERSON_ID.test(id) ? `${OWN_PROFILE}/${id}` : '');

/** How a channel is named: by its Slack name, or as one arbetern cannot name. */
export const channelName = (c: { label?: string } | null | undefined) => (c && c.label) || UNNAMED_CHANNEL;

/** A person of a remembered request by name; a person nobody can name is "Someone", never their id. */
export const asker = (id: string | undefined, name = '') => person(id, name || 'Someone');

/** The mark on what the person may not open, saying why. */
export const closed = (why: string) => html`<span class="closed" title=${why}>${icon('hidden', { size: 16, label: why })}</span>`;

/** Where a request was asked, by the names of the channels the person may read. */
export function placeOf(turn: CommandsUserContextTurn, labels: ReadonlyMap<string, string>) {
  if (!turn.channel) return 'Console';
  if (DIRECT.test(turn.channel)) return 'Direct message';
  return labels.get(turn.channel) || 'A private channel';
}

/** What the counts of remembered requests say, as rows for a list of facts; people is how many asked them, left out for one person's requests. */
export function countFacts(m: Partial<CommandsUserContextMetrics>, people: number | undefined): [unknown, unknown][] {
  return [
    ['People', people === undefined ? '' : fmtInt(people)],
    ['Requests remembered', fmtInt(m.turns)],
    ['Active days', fmtInt(m.active_days)],
    ['Requests a week', Number(m.per_week || 0).toFixed(1)],
    ['First remembered', hasTime(m.first_seen) ? fmtDay(m.first_seen) : ''],
    ['Last asked', hasTime(m.last_seen) ? fmtDay(m.last_seen) : ''],
    ['Busiest hour (UTC)', `${String(m.busiest_hour || 0).padStart(2, '0')}:00`],
  ];
}
