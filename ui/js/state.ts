import type { AccessGrant, DesktopSettings, IntegrationTool, IntegrationView, MeAnswer } from './api.gen.js';
import { own } from './data.js';

interface ConsoleState {
  /** Who is signed in; null until the server has said. */
  me: MeAnswer | null;
  settings: { header: string; projects: boolean; subscriptions: boolean; gateway: boolean; desktop: DesktopSettings | null; version: string };
  /** The days the usage pages look back; 0 is all time. */
  days: number;
}

/** What the whole console knows about the caller and the deployment. */
export const state: ConsoleState = {
  me: null,
  settings: { header: 'arbetern', projects: false, subscriptions: false, gateway: false, desktop: null, version: '' },
  days: 30,
};

export const WINDOWS: [number, string][] = [[7, '7 days'], [30, '30 days'], [90, '90 days'], [0, 'All time']];

export const windowLabel = () => (state.days ? `last ${state.days} days` : 'all time');

export function hasRole(role: string) {
  return !!(state.me && Array.isArray(state.me.roles) && state.me.roles.includes(role));
}

const ADMIN_ROLES = { workflows: 'workflow_admin', dashboards: 'dashboard_admin', projects: 'project_admin', skills: 'skill_admin' };

/** A kind of thing with an admin role of its own, as the API's paths name it. */
export type Managed = keyof typeof ADMIN_ROLES;

/** Whether the person may change the workflows, dashboards, projects or skills that plural_ names. */
export const mayManage = (plural_: Managed) => hasRole(ADMIN_ROLES[plural_]);

/** Whether the person may start runs of a workflow or dashboard: its admins, and whoever its service lists under trigger. */
export function mayStart(plural_: Managed, item: { run_as?: string; label?: string } | null | undefined) {
  if (mayManage(plural_)) return true;
  const service = item && (item.run_as || item.label);
  return !!(service && state.me && Array.isArray(state.me.start) && state.me.start.includes(service));
}

export function mayRead(integration: string) {
  const a: AccessGrant = (state.me && state.me.access) || {};
  return (a.read || []).includes(integration) || (a.write || []).includes(integration);
}

export function mayWrite(integration: string) {
  const a: AccessGrant = (state.me && state.me.access) || {};
  return (a.write || []).includes(integration);
}

/** What marking an integration or connector sensitive does; docs/SENSITIVE.md has the whole of it. */
export const SENSITIVE_HINT = 'Sensitive: its results are kept in memory only and never stored. A session that reads them stores no transcript text, per-person memory keeps only the question, and neither a person’s console chat nor a dashboard is offered its tools.';

/** The roles of the access policy: the name shown, and what the role allows. */
export const ROLE_LABELS: Readonly<Record<string, readonly [name: string, allows: string]>> = {
  access_admin: ['Access admin', 'Edits the access policy, reads the audit log, sees and removes anybody’s subscription, and sees who connected an MCP client.'],
  project_admin: ['Project admin', 'Creates, edits and runs projects, and starts their GitOps sync.'],
  connector_admin: ['Connector admin', 'Adds, edits and tests connectors.'],
  state_viewer: ['State viewer', 'Sees every session and every dashboard, browses the stored state, and reads what arbetern remembers of every person and channel.'],
  workflow_admin: ['Workflow admin', 'Creates, edits, pauses, runs and deletes workflows, and starts their GitOps sync.'],
  dashboard_admin: ['Dashboard admin', 'Edits, renders, refreshes and deletes dashboards, and starts their GitOps sync.'],
  skill_admin: ['Skill admin', 'Creates, edits and deletes stored skills, and starts their GitOps sync.'],
};

/** The API areas a key can be granted: the name shown, what read lets it call and what write adds. */
export const KEY_AREA_LABELS: Readonly<Record<string, readonly [name: string, read: string, write: string]>> = {
  console: ['Console', 'the integration catalogue, the global instructions and the changelog', ''],
  sessions: ['Sessions', 'the sessions it opened', 'open sessions, send them requests and stop them'],
  workflows: ['Workflows', 'workflows, their run history and their GitOps status', 'create, edit, pause, run and delete workflows, and start their GitOps sync'],
  dashboards: ['Dashboards', 'dashboards with their data, and their GitOps status', 'edit, render, refresh and delete dashboards, and start their GitOps sync'],
  projects: ['Projects', 'projects with their tasks and notes, and their GitOps status', 'create, edit, run and delete projects, and start their GitOps sync'],
  skills: ['Skills', 'the built-in and the stored skills, and their GitOps status', 'create, edit and delete stored skills, and start their GitOps sync'],
  connectors: ['Connectors', 'connectors, with their secrets masked', 'add, edit, test and delete connectors'],
  activity: ['Activity', 'open pull requests and Jira tickets, and the figures of every pull request arbetern opened', ''],
  usage: ['Usage', 'estimated spend and response times', ''],
  state: ['State', 'the stored state, and every session rather than only its own', ''],
};

// The catalogue shows Jira and Confluence as two cards over one policy integration; the model provider is not one.
const POLICY_IDS: Record<string, string> = { jira: 'atlassian', confluence: 'atlassian', anthropic: '' };

/** The access-policy integration id behind a catalogue card id; '' when the policy does not govern it. */
export const policyIdOf = (id: string) => own(POLICY_IDS, id) ?? id;

/** What the access policy governs as one integration: one catalogue card, or several merged. */
export interface PolicyCard {
  name: string;
  configured: boolean;
  tools: IntegrationTool[];
}

/** Catalogue cards by access-policy integration id; cards sharing an id are merged. */
export function policyCards(cards: readonly IntegrationView[] | null | undefined) {
  const out = new Map<string, PolicyCard>();
  for (const c of cards || []) {
    const id = policyIdOf(c.id);
    if (!id) continue;
    const seen = out.get(id);
    out.set(id, seen
      ? { name: seen.name + ' + ' + c.name, configured: seen.configured || !!c.configured, tools: [...seen.tools, ...(c.tools || [])] }
      : { name: c.name, configured: !!c.configured, tools: c.tools || [] });
  }
  return out;
}
