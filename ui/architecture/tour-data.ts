import { secondsText } from '../js/lib/schedule.js';
import { DEFAULTS } from './facts.gen.js';

/** The drawing's own units; the camera moves inside them. */
export const VIEW = { width: 1200, height: 600 };

/** A dashed border around the boxes that run together. */
export interface Frame {
  x: number;
  y: number;
  width: number;
  height: number;
  label: string;
}

export interface Box {
  id: string;
  x: number;
  y: number;
  width: number;
  height: number;
  title: string;
  lines: string[];
}

export interface Edge {
  id: string;
  /** The path from one box to the next, in SVG path syntax. */
  d: string;
  label?: { text: string; x: number; y: number; anchor: 'start' | 'middle' | 'end' };
}

export interface Chapter {
  title: string;
  /** Where the camera looks: the centre, and how wide a part of the drawing it shows. */
  view: [x: number, y: number, width: number];
  /** The boxes this chapter is about; 'all' leaves every box as it is. */
  boxes: 'all' | string[];
  /** The edges a dot runs along, in order; a leading - runs one backwards. */
  edges: string[];
  /** Boxes that are not there yet at this point of the story. */
  absent?: string[];
  /** The chapter's words, shown under the drawing. */
  says: string;
}

export const FRAMES: Frame[] = [
  { x: 185, y: 40, width: 380, height: 250, label: 'arbetern server · replicas that hold nothing' },
  { x: 600, y: 40, width: 205, height: 250, label: 'Kubernetes · fenced' },
];

export const BOXES: Box[] = [
  { id: 'slack', x: 6, y: 70, width: 150, height: 58, title: 'Slack', lines: ['mention or direct message'] },
  { id: 'console', x: 6, y: 150, width: 150, height: 58, title: 'Console', lines: ['its start box'] },
  { id: 'schedule', x: 6, y: 330, width: 150, height: 58, title: 'Schedules', lines: ['workflows · projects'] },
  { id: 'who', x: 205, y: 85, width: 160, height: 58, title: 'Who is asking', lines: ['Slack profile, groups'] },
  { id: 'policy', x: 385, y: 85, width: 160, height: 58, title: 'May they?', lines: ['access policy'] },
  { id: 'session', x: 205, y: 195, width: 160, height: 58, title: 'Session', lines: ['one for each thread'] },
  { id: 'route', x: 385, y: 195, width: 160, height: 58, title: 'Route and plan', lines: ['asks the planner'] },
  { id: 'planner', x: 385, y: 330, width: 160, height: 58, title: 'Planner', lines: ['a small model, on CPU'] },
  { id: 'bucket', x: 185, y: 450, width: 405, height: 58, title: 'State bucket', lines: ['policy · sessions · transcripts · audit · memory'] },
  { id: 'pod', x: 615, y: 85, width: 180, height: 110, title: 'Session pod', lines: ['a Job of its own', 'opencode and its supervisor', 'light or code', 'holds no credentials'] },
  { id: 'others', x: 615, y: 215, width: 180, height: 55, title: 'Other sessions', lines: ['a pod each'] },
  { id: 'gateway', x: 860, y: 85, width: 105, height: 185, title: 'Gateway', lines: ['the pod’s', 'only door:', 'model keys,', 'policy checks,', 'approvals,', 'audit'] },
  { id: 'model', x: 1040, y: 85, width: 150, height: 58, title: 'Model API', lines: ['Anthropic or Databricks'] },
  { id: 'tools', x: 1040, y: 165, width: 150, height: 80, title: 'Integrations', lines: ['GitHub · Jira', 'Datadog · Slack · MCP'] },
  { id: 'git', x: 1040, y: 330, width: 150, height: 58, title: 'Git repository', lines: ['definitions'] },
];

export const EDGES: Edge[] = [
  { id: 'mention', d: 'M156 99 C181 99 181 108 205 108' },
  { id: 'typed', d: 'M156 179 C181 179 181 122 205 122' },
  { id: 'known', d: 'M365 114 H385' },
  { id: 'reads', d: 'M545 114 H582 V450', label: { text: 'reads the policy', x: 575, y: 425, anchor: 'end' } },
  { id: 'allowed', d: 'M465 143 C465 172 285 166 285 195', label: { text: 'allowed', x: 425, y: 186, anchor: 'middle' } },
  { id: 'record', d: 'M285 253 V450', label: { text: 'session record', x: 292, y: 400, anchor: 'start' } },
  { id: 'opened', d: 'M365 224 H385' },
  { id: 'asks', d: 'M465 253 V330', label: { text: 'route, then plan', x: 472, y: 314, anchor: 'start' } },
  { id: 'starts', d: 'M545 224 C587 224 580 140 615 140' },
  { id: 'checkin', d: 'M795 140 H860', label: { text: 'check-in', x: 832, y: 132, anchor: 'middle' } },
  { id: 'key', d: 'M965 114 H1040', label: { text: 'adds the key', x: 1002, y: 106, anchor: 'middle' } },
  { id: 'checked', d: 'M965 205 H1040', label: { text: 'checked', x: 1002, y: 197, anchor: 'middle' } },
  { id: 'audit', d: 'M912 270 V479 H590', label: { text: 'audit log', x: 755, y: 471, anchor: 'middle' } },
  { id: 'answer', d: 'M912 85 V22 H81 V70', label: { text: 'the answer goes back to the thread', x: 496, y: 16, anchor: 'middle' } },
  { id: 'tick', d: 'M156 359 C183 359 183 230 205 230' },
  { id: 'sync', d: 'M1115 388 V575 H81 V388', label: { text: 'definitions read from git', x: 650, y: 567, anchor: 'middle' } },
];

const WHOLE: Chapter['view'] = [VIEW.width / 2, VIEW.height / 2, VIEW.width];

// A sentence writes a span out: "30 minutes", where a table says "30 min".
const inWords = (seconds: number) => secondsText(seconds).replace(/ min$/, ' minutes').replace(/ s$/, ' seconds');

export const CHAPTERS: [Chapter, ...Chapter[]] = [
  {
    title: 'arbetern in one picture', view: WHOLE, boxes: 'all', edges: [],
    says: 'This is arbetern: one assistant for a whole company, in Slack and in this console. It keeps no standing agent. For every conversation it builds one, runs it in a pod of its own, and removes it when the conversation is over. Follow one request through.',
  },
  {
    title: 'A request comes in', view: [185, 150, 420], boxes: ['slack', 'console', 'who'], edges: ['mention', 'typed'],
    says: 'It starts with a person. Someone mentions arbetern in a Slack thread, writes to it in a direct message, or types into the console. There are no commands to learn: you ask.',
  },
  {
    title: 'Who is asking, and may they?', view: [410, 295, 880], boxes: ['who', 'policy', 'bucket'], edges: ['known', 'reads'],
    says: 'arbetern first works out who is asking, from their Slack profile and their groups. Then it reads the access policy, which is kept in the state bucket: may this person use it, and which systems may they read or change?',
  },
  {
    title: 'One session for a thread', view: [400, 300, 860], boxes: ['policy', 'session', 'bucket'], edges: ['allowed', 'record'],
    says: 'Each thread has one open session. A follow-up goes to the session that is already running. Its record is in the state bucket, so any replica of the server can take the next message. The servers hold nothing themselves.',
  },
  {
    title: 'A small model routes the request', view: [375, 290, 500], boxes: ['session', 'route', 'planner'], edges: ['opened', 'asks', '-asks'], absent: ['pod'],
    says: 'Before anything starts, a small model that runs on CPU inside the cluster reads the request, for about two seconds. Is it work on code, and how hard is it? The answers pick the cheapest model that is up to it, and the size of the pod.',
  },
  {
    title: 'A fresh pod starts', view: [595, 170, 520], boxes: ['route', 'pod'], edges: ['starts'],
    says: 'Kubernetes now starts a pod for this one session: a light pod with tools only, or a code pod with a workspace, a shell and the repositories.',
  },
  {
    title: 'Planning while it starts', view: [595, 240, 700], boxes: ['planner', 'route', 'pod'], edges: ['asks', '-asks'],
    says: 'While the pod starts, the small model is asked a second time. It says what a short request refers to, such as “it” or “same as last time”, and picks up to four skills. The person’s own words come first, and they are what counts.',
  },
  {
    title: 'Check-in', view: [790, 175, 480], boxes: ['pod', 'gateway'], edges: ['checkin'],
    says: 'The pod checks in through the gateway, with a token that is good for this session only, and is handed its harness: the rules, who is asking and when, the skills, and the tools this person may use: the likely ones at hand, the others to look up.',
  },
  {
    title: 'The pod holds nothing', view: [905, 170, 620], boxes: ['pod', 'gateway', 'model'], edges: ['checkin', 'key', '-key', '-checkin'],
    says: 'This is the central choice of the design. The pod has no credentials and a single way out. Every call to the model goes through the gateway, which adds the key on the way.',
  },
  {
    title: 'Every tool call is checked', view: [905, 180, 620], boxes: ['pod', 'gateway', 'tools'], edges: ['checkin', 'checked', '-checked', '-checkin'],
    says: 'Tool calls go the same way: GitHub, Jira, Datadog, Slack and the rest. Each one is checked against the policy as it is made, for the person who opened the session and for whoever wrote the latest message. Some writes wait until that person presses Approve.',
  },
  {
    title: 'What happened is written down', view: [580, 300, 1000], boxes: ['gateway', 'bucket'], edges: ['audit'],
    says: 'Each call, each clone and push, each refusal by the policy and each approval is written to the audit log in the same bucket, with credentials taken out.',
  },
  {
    title: 'The answer comes back', view: WHOLE, boxes: ['gateway', 'slack'], edges: ['answer'],
    says: 'The answer is posted in the same thread. While a request runs for longer than twenty seconds, one line there says that it is still working and what the last step was. The console shows each step as it happens.',
  },
  {
    title: 'When it is quiet, it is gone', view: WHOLE, boxes: ['bucket', 'slack', 'session'], edges: [], absent: ['pod'],
    says: `After ${inWords(DEFAULTS.sessions.idleSeconds)} without a request, or ${inWords(DEFAULTS.sessions.lifetimeSeconds)} in all, the session ends and its pod is removed. Nothing stays behind. The next mention opens a new session, which is handed the thread so far.`,
  },
  {
    title: 'Unattended work, same machinery', view: WHOLE, boxes: ['git', 'schedule', 'session', 'pod'], edges: ['sync', 'tick'],
    says: 'Unattended work runs on the same machinery. Workflows, prompt dashboards and projects run as sessions under a service principal of their own. Their set-up comes from a definition that can be kept in git, not from the small model. A project also keeps notes, which every later session of it is given.',
  },
  {
    title: 'The whole idea', view: WHOLE, boxes: 'all', edges: [],
    says: 'So: context is put together for each request, a small model plans and a large one works, the pod holds nothing, every write is checked and written down, and all state is in one bucket. That is arbetern.',
  },
];
