import type { Answer } from '../../js/api.js';
import type { Made, Reads } from '../sample-api.js';
import { at, day } from './clock.js';

// Calls of each day, today last; a day without any was not worked.
const CALLS = [0, 0, 0, 12, 31, 27, 44, 18, 0, 0, 39, 52, 61, 48, 22, 0, 0, 57, 73, 40, 0, 0, 0, 0, 0, 0, 35, 66, 81, 29];

const FAILED: Record<number, number> = { 6: 2, 13: 3, 27: 4 };
const REFUSED: Record<number, number> = { 18: 3 };

const DAYS = CALLS.flatMap((calls, i) => (calls ? [{ day: day(i + 1 - CALLS.length), calls, failed: FAILED[i] ?? 0, refused: REFUSED[i] ?? 0 }] : []));
const ALL = CALLS.reduce((sum, calls) => sum + calls, 0);

const MINE: Made<Answer<'GET', '/api/gateway'>> = {
  integrations: [
    { id: 'github', tools: 21 }, { id: 'atlassian', tools: 13 }, { id: 'datadog', tools: 11 }, { id: 'grafana', tools: 13 }, { id: 'slack', tools: 6 },
    { id: 'arbetern', tools: 7 }, { id: 'mcp:7c1e5b9a2d4f6083', tools: 3 },
  ],
  withheld: ['postgres', 'clickhouse'],
  skills: 14,
  clients: [
    { name: 'Claude Code', version: '2.1.352', first_seen: at(-38_200), last_seen: at(-1), calls: ALL - 103, failed: 9, refused: 3 },
    { name: 'Cursor', version: '3.4.1', first_seen: at(-12_900), last_seen: at(-1_730), calls: 103 },
  ],
  days: DAYS,
  sources: [
    { id: 'atlassian', calls: ALL - 484 }, { id: 'github', calls: 198, failed: 7 }, { id: 'datadog', calls: 132, failed: 2 },
    { id: 'skills', calls: 66 }, { id: 'slack', calls: 51, refused: 3 }, { id: 'context', calls: 37 },
  ],
};

const PEOPLE: Made<Answer<'GET', '/api/gateway/people'>> = {
  people: [
    { person: 'U0EXAMPLE01', clients: MINE.clients, days: MINE.days, sources: MINE.sources },
    {
      person: 'U0EXAMPLE05', clients: [{ name: 'Claude Code', version: '2.1.352', first_seen: at(-46), last_seen: at(-3), calls: 5 }],
      days: [{ day: day(0), calls: 5 }], sources: [{ id: 'skills', calls: 3 }, { id: 'context', calls: 2 }],
    },
    {
      person: 'U0EXAMPLE02', clients: [{ name: 'Codex', version: '1.9.0', first_seen: at(-20_300), last_seen: at(-194), calls: 148, failed: 4 }],
      days: [{ day: day(-6), calls: 61 }, { day: day(-1), calls: 58, failed: 4 }, { day: day(0), calls: 29 }],
      sources: [{ id: 'datadog', calls: 97, failed: 4 }, { id: 'slack', calls: 38 }, { id: 'arbetern', calls: 13 }],
    },
    { person: 'U0EXAMPLE06', clients: [{ name: 'LM Studio', version: '0.6.3', first_seen: at(-9_840), last_seen: at(-9_835), calls: 0 }], days: [], sources: [] },
  ],
};

export const reads: Reads = { '/api/gateway': () => MINE, '/api/gateway/people': () => PEOPLE };
