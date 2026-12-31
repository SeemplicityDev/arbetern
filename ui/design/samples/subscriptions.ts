import type { Answer } from '../../js/api.js';
import type { Made, Reads } from '../sample-api.js';
import { at, day } from './clock.js';

// Model calls of each day, today last; a day without any was not worked.
const CALLS = [64, 0, 0, 118, 143, 96, 171, 88, 0, 0, 132, 157, 201, 149, 74, 0, 0, 163, 188, 121, 0, 0, 0, 0, 0, 0, 94, 176, 212, 87];
const FELL_BACK: Record<number, number> = { 12: 23, 28: 41 };

const DAYS = CALLS.flatMap((requests, i) => (requests ? [{
  day: day(i + 1 - CALLS.length), requests, input: requests * 2140, cache_write: requests * 6300, cache_read: requests * 91_400, output: requests * 1180,
  fell_back: FELL_BACK[i] ?? 0,
}] : []));

const PROVIDERS: Made<Answer<'GET', '/api/subscriptions'>>['providers'] = [
  {
    id: 'claude', name: 'Claude', token_command: 'claude setup-token', token_start: 'sk-ant-oat',
    terms: 'Anthropic’s terms keep a Claude plan to your own use of Claude Code and Anthropic’s other apps. They do not allow other software to store your sign-in token or to send requests through your plan, and that is what happens here. Anthropic says that it may act on this without notice, so you could lose your plan or your account.',
    terms_url: 'https://code.claude.com/docs/en/legal-and-compliance',
    except: 'Fable always runs on the standard API key, because some plans do not include it and Claude would charge you extra.',
  },
];

const SUBSCRIPTIONS: Made<Answer<'GET', '/api/subscriptions'>> = {
  providers: PROVIDERS,
  subscriptions: [
    {
      provider: 'claude', state: 'active', connected_at: at(-42_600), answered_at: at(-4), reported_at: at(-4),
      windows: [{ id: 'five_hour', used: 0.62, resets_at: at(97) }, { id: 'seven_day', used: 0.38, resets_at: at(5380) }],
      days: DAYS,
    },
  ],
};

const used = (every: number, share: number) => DAYS.filter((_, i) => i % every === 0).map(d => ({
  day: d.day, requests: Math.round(d.requests * share), input: Math.round(d.input * share), cache_write: Math.round(d.cache_write * share),
  cache_read: Math.round(d.cache_read * share), output: Math.round(d.output * share), fell_back: 0,
}));

const EVERYONE: Made<Answer<'GET', '/api/subscriptions/people'>> = {
  max: 25,
  providers: PROVIDERS,
  subscriptions: [
    { person: 'U0EXAMPLE05', provider: 'claude', state: 'starting', connected_at: at(-1), windows: [], days: [] },
    {
      person: 'U0EXAMPLE02', provider: 'claude', state: 'limited', connected_at: at(-8_640), answered_at: at(-22), reported_at: at(-22),
      hold: { reason: 'limit', window: 'five_hour', since: at(-22), until: at(74) },
      windows: [{ id: 'five_hour', used: 1, resets_at: at(74) }, { id: 'seven_day', used: 0.71, resets_at: at(3120) }],
      days: used(1, 1.4).map((d, i) => (i === 17 ? { ...d, fell_back: 38 } : d)),
    },
    {
      person: 'U0EXAMPLE06', provider: 'claude', state: 'active', connected_at: at(-20_160), answered_at: at(-51), reported_at: at(-51),
      windows: [{ id: 'five_hour', used: 0.18, resets_at: at(201) }, { id: 'seven_day', used: 0.44, resets_at: at(4410) }, { id: 'seven_day_opus', used: 1, resets_at: at(4410) }],
      models: [{ model: 'claude-opus-5-6', until: at(4410) }], days: used(2, 0.6),
    },
    { person: 'U0EXAMPLE04', provider: 'claude', state: 'refused', connected_at: at(-39_000), answered_at: at(-1_610), reported_at: at(-1_610), windows: [{ id: 'five_hour', used: 0.09, resets_at: at(-1_400) }, { id: 'seven_day', used: 0.23, resets_at: at(2100) }], days: used(4, 0.3) },
    { person: 'U0EXAMPLE01', ...SUBSCRIPTIONS.subscriptions?.[0] },
  ],
};

export const reads: Reads = { '/api/subscriptions': () => SUBSCRIPTIONS, '/api/subscriptions/people': () => EVERYONE };
