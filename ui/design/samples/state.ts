import type { BackendFile, BackendListing, BackendSummary, BackendTotals, BackendVectors } from '../../js/api.gen.js';
import type { Made, Reads } from '../sample-api.js';
import { at, day } from './clock.js';

const SUMMARY: Made<BackendSummary> = {
  state: { bucket: 'acme-arbetern-state', prefix: 'prod/', region: 'eu-north-1' },
  vectors: { arn: 'arn:aws:s3vectors:eu-north-1:000000000000:bucket/acme-arbetern-vectors/index/search', region: 'eu-north-1', bucket: 'acme-arbetern-vectors', name: 'search', metric: 'cosine' },
};

const LISTINGS: Record<string, Made<BackendListing>> = {
  '': {
    folders: ['api-keys/', 'audit/', 'journal/', 'sessions/', 'skills/', 'workflows/'],
    objects: [{ key: 'policy.json', size: 2841, last_modified: at(-6439) }, { key: 'settings.json', size: 612, last_modified: at(-61039) }],
  },
  'api-keys/': {
    folders: [],
    objects: [
      { key: 'api-keys/aaaa1111bbbb2222.json', size: 640, last_modified: at(-6319) },
      { key: 'api-keys/a41c5d9e0b7f2c13.json', size: 671, last_modified: at(-10639) },
      { key: 'api-keys/0b6e8f2a9c4d1e75.json', size: 702, last_modified: at(-14959) },
      { key: 'api-keys/c7d20e4f1a8b3956.json', size: 733, last_modified: at(-19279) },
      { key: 'api-keys/e58b3a7c2d9f0146.json', size: 764, last_modified: at(-23599) },
      { key: 'api-keys/9d14f6b0a2c85e37.json', size: 795, last_modified: at(-27919) },
    ],
  },
  'audit/': { folders: [`audit/${day(-5)}/`, `audit/${day(-4)}/`, `audit/${day(-3)}/`, `audit/${day(-2)}/`], objects: [] },
  'journal/': { folders: [], objects: [] },
  'sessions/': {
    folders: [
      'sessions/arb_0001ae38ef974d0f622c18cb3c4297ab/',
      'sessions/arb_040221eb43c562b988b7d32431a42032/',
      'sessions/arb_07b21bc690b0fda5445207d91c336fc9/',
      'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/',
      'sessions/arb_12b6bbfd9b4ee44689db1ea4a6301622/',
      'sessions/arb_17e9c3fb34fdff171f70fb98e15bcf9a/',
    ],
    objects: [],
  },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/': {
    folders: ['sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/'],
    objects: [
      { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/events.bin', size: 18220, last_modified: at(-2239) },
      { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/gone.json', size: 310, last_modified: at(-2239) },
      { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/record.json', size: 1187, last_modified: at(-2239) },
      { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/transcript.jsonl', size: 40960, last_modified: at(-2239) },
      { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/workspace.tar.zst', size: 48234496, last_modified: at(-2299) },
    ],
  },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/': {
    folders: [],
    objects: [
      { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/plan.json', size: 4010, last_modified: at(-2239) },
      { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/route.json', size: 2110, last_modified: at(-2239) },
    ],
  },
  'skills/': {
    folders: [],
    objects: [
      { key: 'skills/3f9a1c2b7d4e5a60.json', size: 1911, last_modified: at(-14959) },
      { key: 'skills/8b2d6e0f1a3c4d57.json', size: 804, last_modified: at(-14959) },
      { key: 'skills/oncall-triage.json', size: 1320, last_modified: at(-14959) },
      { key: 'skills/release-notes.json', size: 1288, last_modified: at(-14959) },
      { key: 'skills/repo-conventions.json', size: 1104, last_modified: at(-14959) },
    ],
  },
  'workflows/': { folders: ['workflows/application/', 'workflows/data/', 'workflows/platform/'], objects: [] },
  'workflows/platform/': {
    folders: [],
    objects: [
      { key: 'workflows/platform/cert-check.json', size: 2210, last_modified: at(-2293) },
      { key: 'workflows/platform/new-hire-access.json', size: 940, last_modified: at(-21576) },
      { key: 'workflows/platform/nightly-dependency-audit.json', size: 2480, last_modified: at(-3278) },
      { key: 'workflows/platform/oncall-alert-triage.json', size: 3105, last_modified: at(-2062) },
    ],
  },
};

const TOTALS: Record<string, Made<BackendTotals>> = {
  '': {
    folders: {
      'api-keys/': { objects: 6, bytes: 4310, last_modified: at(-2179) },
      'journal/': { objects: 0, bytes: 0 },
      'sessions/': { objects: 20000, bytes: 912261120, last_modified: at(-2001), partial: true },
      'skills/': { objects: 14, bytes: 88200, last_modified: at(-14959) },
      'workflows/': { objects: 131, bytes: 1740800, last_modified: at(-2011) },
      'audit/': { objects: 1150, bytes: 4302848, last_modified: at(-43) },
    },
    counting: false,
  },
  'sessions/': {
    folders: {
      'sessions/arb_0001ae38ef974d0f622c18cb3c4297ab/': { objects: 30, bytes: 697468, last_modified: at(-8328) },
      'sessions/arb_040221eb43c562b988b7d32431a42032/': { objects: 27, bytes: 78623, last_modified: at(-19053) },
      'sessions/arb_07b21bc690b0fda5445207d91c336fc9/': { objects: 31, bytes: 414293, last_modified: at(-28081) },
      'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/': { objects: 12, bytes: 703877, last_modified: at(-23329) },
      'sessions/arb_12b6bbfd9b4ee44689db1ea4a6301622/': { objects: 29, bytes: 14439, last_modified: at(-15403) },
      'sessions/arb_17e9c3fb34fdff171f70fb98e15bcf9a/': { objects: 15, bytes: 808894, last_modified: at(-10297) },
    },
    counting: false,
  },
  'audit/': {
    folders: { [`audit/${day(-5)}/`]: { objects: 280, bytes: 1048576, last_modified: at(-4879) }, [`audit/${day(-4)}/`]: { objects: 283, bytes: 1101004, last_modified: at(-3439) }, [`audit/${day(-3)}/`]: { objects: 286, bytes: 1153432, last_modified: at(-1999) }, [`audit/${day(-2)}/`]: { objects: 289, bytes: 1205860, last_modified: at(-559) } },
    counting: false,
  },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/': { folders: { 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/': { objects: 2, bytes: 6120, last_modified: at(-2239) } }, counting: false },
  'workflows/': {
    folders: {
      'workflows/application/': { objects: 4, bytes: 9920, last_modified: at(-2098) },
      'workflows/data/': { objects: 2, bytes: 4410, last_modified: at(-5798) },
      'workflows/platform/': { objects: 4, bytes: 8735, last_modified: at(-2062) },
    },
    counting: false,
  },
};

const POLICY = { version: 14, use: ['domain:example.com', 'group:S0EXAMPLE77'], integrations: { github: { read: ['domain:example.com'], write: ['group:S0EXAMPLE77'] } } };

const FILES: Record<string, Made<BackendFile>> = {
  'policy.json': { key: 'policy.json', size: 2841, last_modified: at(-6439), kind: 'json', content: JSON.stringify(POLICY, null, 2) },
  'settings.json': {
    key: 'settings.json',
    size: 612,
    last_modified: at(-61039),
    kind: 'json',
    content: `{
  "header": "arbetern",
  "projects": true
}`,
  },
  'api-keys/aaaa1111bbbb2222.json': {
    key: 'api-keys/aaaa1111bbbb2222.json',
    size: 640,
    last_modified: at(-6319),
    kind: 'json',
    content: `{
  "id": "aaaa1111bbbb2222",
  "name": "ci-deploy",
  "enabled": true,
  "token_hash": "[redacted]",
  "created_by": "U0EXAMPLE02"
}`,
  },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/record.json': {
    key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/record.json',
    size: 1187,
    last_modified: at(-2239),
    kind: 'json',
    content: `{
  "id": "arb_102c46ca9ad7d0ac73f5737ef6accf6f",
  "title": "Why did the checkout deploy fail?",
  "opener": "U0EXAMPLE03",
  "state": "closed",
  "kind": "slack",
  "size": "light",
  "model": "sonnet",
  "created_at": "2026-12-24T18:18:58Z",
  "closed_at": "2026-12-24T19:18:58Z",
  "share": [
    {
      "subject": "user:U0EXAMPLE02",
      "role": "collaborator",
      "label": "Lin Chen"
    }
  ],
  "gateway_token": "[redacted]",
  "turns": 4,
  "cost_usd": 0.4127
}`,
  },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/events.bin': { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/events.bin', size: 18220, last_modified: at(-2239), kind: 'binary' },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/transcript.jsonl': {
    key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/transcript.jsonl',
    size: 40960,
    last_modified: at(-2239),
    kind: 'text',
    content: `{"n":1,"role":"user","at":"2026-12-24T18:18:58Z","text":"Why did the checkout deploy fail?"}
{"n":2,"role":"assistant","at":"2026-12-24T18:20:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":3,"role":"user","at":"2026-12-24T18:22:58Z","text":"Why did the checkout deploy fail?"}
{"n":4,"role":"assistant","at":"2026-12-24T18:24:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":5,"role":"user","at":"2026-12-24T18:26:58Z","text":"Why did the checkout deploy fail?"}
{"n":6,"role":"assistant","at":"2026-12-24T18:28:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":7,"role":"user","at":"2026-12-24T18:30:58Z","text":"Why did the checkout deploy fail?"}
{"n":8,"role":"assistant","at":"2026-12-24T18:32:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":9,"role":"user","at":"2026-12-24T18:34:58Z","text":"Why did the checkout deploy fail?"}
{"n":10,"role":"assistant","at":"2026-12-24T18:36:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":11,"role":"user","at":"2026-12-24T18:38:58Z","text":"Why did the checkout deploy fail?"}
{"n":12,"role":"assistant","at":"2026-12-24T18:40:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":13,"role":"user","at":"2026-12-24T18:42:58Z","text":"Why did the checkout deploy fail?"}
{"n":14,"role":"assistant","at":"2026-12-24T18:44:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":15,"role":"user","at":"2026-12-24T18:46:58Z","text":"Why did the checkout deploy fail?"}
{"n":16,"role":"assistant","at":"2026-12-24T18:48:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":17,"role":"user","at":"2026-12-24T18:50:58Z","text":"Why did the checkout deploy fail?"}
{"n":18,"role":"assistant","at":"2026-12-24T18:52:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":19,"role":"user","at":"2026-12-24T18:54:58Z","text":"Why did the checkout deploy fail?"}
{"n":20,"role":"assistant","at":"2026-12-24T18:56:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":21,"role":"user","at":"2026-12-24T18:58:58Z","text":"Why did the checkout deploy fail?"}
{"n":22,"role":"assistant","at":"2026-12-24T19:00:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":23,"role":"user","at":"2026-12-24T19:02:58Z","text":"Why did the checkout deploy fail?"}
{"n":24,"role":"assistant","at":"2026-12-24T19:04:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":25,"role":"user","at":"2026-12-24T19:06:58Z","text":"Why did the checkout deploy fail?"}
{"n":26,"role":"assistant","at":"2026-12-24T19:08:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":27,"role":"user","at":"2026-12-24T19:10:58Z","text":"Why did the checkout deploy fail?"}
{"n":28,"role":"assistant","at":"2026-12-24T19:12:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
{"n":29,"role":"user","at":"2026-12-24T19:14:58Z","text":"Why did the checkout deploy fail?"}
{"n":30,"role":"assistant","at":"2026-12-24T19:16:58Z","text":"The deploy of acme/checkout failed in its migration step: the job ran out of memory while it built the index. The two retries failed the same way, and the release was rolled back by the pipeline."}
`,
  },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/workspace.tar.zst': { key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/workspace.tar.zst', size: 48234496, last_modified: at(-2299), kind: 'large' },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/plan.json': {
    key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/plan.json',
    size: 4010,
    last_modified: at(-2239),
    kind: 'json',
    content: `{
  "steps": [
    "Read the pipeline run",
    "Read the logs of the migration job",
    "Say what failed and why"
  ],
  "tools": [
    "get_pull_request",
    "datadog_search_logs"
  ],
  "model": "sonnet"
}`,
  },
  'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/route.json': {
    key: 'sessions/arb_102c46ca9ad7d0ac73f5737ef6accf6f/inference/route.json',
    size: 2110,
    last_modified: at(-2239),
    kind: 'json',
    content: `{
  "model": "sonnet",
  "size": "light",
  "reason": "A question about one deploy; no repository work."
}`,
  },
};

const VECTORS: Made<BackendVectors> = {
  index: { arn: 'arn:aws:s3vectors:eu-north-1:000000000000:bucket/acme-arbetern-vectors/index/search', region: 'eu-north-1', bucket: 'acme-arbetern-vectors', name: 'search', metric: 'cosine' },
  vectors: [
    { key: 'skill/platform/cert-check#0', metadata: { kind: 'skill', label: 'platform', id: 'cert-check', chunk: 0, updated_at: at(-27062) } },
    { key: 'workflow/data/cert-check#1', metadata: { kind: 'workflow', label: 'data', id: 'cert-check', chunk: 1, updated_at: at(-2590) } },
    { key: 'dashboard/data/oncall-triage#2', metadata: { kind: 'dashboard', label: 'data', id: 'oncall-triage', chunk: 2, updated_at: at(-25967) } },
    { key: 'memory/data/cert-check#3', metadata: { kind: 'memory', label: 'data', id: 'cert-check', chunk: 3, person: 'U0EXAMPLE04', updated_at: at(-42092) } },
    { key: 'skill/platform/oncall-triage#4', metadata: { kind: 'skill', label: 'platform', id: 'oncall-triage', chunk: 4, updated_at: at(-34387) } },
    { key: 'workflow/application/oncall-triage#5', metadata: { kind: 'workflow', label: 'application', id: 'oncall-triage', chunk: 5, updated_at: at(-36475) } },
    { key: 'dashboard/data/weekly-cost-report#6', metadata: { kind: 'dashboard', label: 'data', id: 'weekly-cost-report', chunk: 6, updated_at: at(-15170) } },
    { key: 'memory/data/release-notes#7', metadata: { kind: 'memory', label: 'data', id: 'release-notes', chunk: 0, person: 'U0EXAMPLE02', updated_at: at(-20524) } },
    { key: 'skill/platform/cert-check#8', metadata: { kind: 'skill', label: 'platform', id: 'cert-check', chunk: 1, updated_at: at(-19276) } },
    { key: 'workflow/platform/weekly-cost-report#9', metadata: { kind: 'workflow', label: 'platform', id: 'weekly-cost-report', chunk: 2, updated_at: at(-14839) } },
  ],
  truncated: false,
};

const listed = (key: string) => Object.values(LISTINGS).flatMap(folder => folder.objects ?? []).find(object => object.key === key);

export const reads: Reads = {
  '/api/backend': () => SUMMARY,
  '/api/backend/objects': ({ query }) => LISTINGS[query.get('prefix') ?? ''] ?? { folders: [], objects: [] },
  '/api/backend/totals': ({ query }) => TOTALS[query.get('prefix') ?? ''] ?? { folders: {}, counting: false },
  '/api/backend/object': ({ query }) => {
    const key = query.get('key') ?? '';
    const object = listed(key);
    return FILES[key] ?? (object && { ...object, kind: 'json', content: JSON.stringify({ id: key.replace(/^.*\/|\.json$/g, '') }, null, 2) });
  },
  '/api/backend/vectors': () => VECTORS,
};
