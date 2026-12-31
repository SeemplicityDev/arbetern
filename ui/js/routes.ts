import { html } from './view.js';
import { message } from './parts/states.js';
import type { Page } from './router.js';

const ID = '([a-z0-9][a-z0-9-]{0,62})';

interface PageEntry {
  title: string;
  /** The menu item that is current while the page is open. */
  menu?: string;
  load: () => Promise<{ default: Page }>;
}

const pages = {
  overview: { title: 'Overview', menu: 'overview', load: () => import('./pages/overview.js') },
  sessions: { title: 'Sessions', menu: 'sessions', load: () => import('./pages/sessions.js') },
  session: { title: 'Session', menu: 'sessions', load: () => import('./pages/session.js') },
  pulls: { title: 'Pull requests', menu: 'pulls', load: () => import('./pages/pulls.js') },
  tickets: { title: 'Tickets', menu: 'tickets', load: () => import('./pages/tickets.js') },
  workflows: { title: 'Workflows', menu: 'workflows', load: () => import('./pages/workflows.js') },
  workflow: { title: 'Workflow', menu: 'workflows', load: () => import('./pages/workflow.js') },
  projects: { title: 'Projects', menu: 'projects', load: () => import('./pages/projects.js') },
  project: { title: 'Project', menu: 'projects', load: () => import('./pages/project.js') },
  dashboards: { title: 'Dashboards', menu: 'dashboards', load: () => import('./pages/dashboards.js') },
  dashboard: { title: 'Dashboard', menu: 'dashboards', load: () => import('./pages/dashboard.js') },
  skills: { title: 'Skills', menu: 'skills', load: () => import('./pages/skills.js') },
  skill: { title: 'Skill', menu: 'skills', load: () => import('./pages/skill.js') },
  connections: { title: 'Connections', menu: 'connections', load: () => import('./pages/connections.js') },
  subscriptions: { title: 'Subscriptions', menu: 'subscriptions', load: () => import('./pages/subscriptions.js') },
  'all-subscriptions': { title: 'All subscriptions', menu: 'all-subscriptions', load: () => import('./pages/all-subscriptions.js') },
  context: { title: 'Context', menu: 'context', load: () => import('./pages/context.js') },
  channel: { title: 'Channel', menu: 'context', load: () => import('./pages/channel.js') },
  person: { title: 'Profile', menu: 'context', load: () => import('./pages/person.js') },
  usage: { title: 'Usage', menu: 'usage', load: () => import('./pages/usage.js') },
  access: { title: 'Access', menu: 'access', load: () => import('./pages/access.js') },
  state: { title: 'Stored state', menu: 'state', load: () => import('./pages/state.js') },
  profile: { title: 'Profile', load: () => import('./pages/profile.js') },
  changelog: { title: 'What’s new', load: () => import('./pages/changelog.js') },
  api: { title: 'API reference', load: () => import('./pages/api.js') },
  'desktop-link': { title: 'Link the desktop app', load: () => import('./pages/desktop-link.js') },
} satisfies Record<string, PageEntry>;

export type PageName = keyof typeof pages;

export const PAGES: Record<PageName, PageEntry> = pages;

// The addresses the server answers with the shell: [pattern, page, names of the captured parts, fixed parts].
const ROUTES: [RegExp, PageName, string[]?, Record<string, string>?][] = [
  [/^\/ui\/?$/, 'overview'],
  [/^\/ui\/overview\/?$/, 'overview'],
  [/^\/ui\/sessions\/?$/, 'sessions'],
  [/^\/ui\/session\/(arb_[0-9a-f]{32})\/?$/, 'session', ['id']],
  [/^\/ui\/profile\/?$/, 'profile'],
  [/^\/ui\/integrations\/?$/, 'connections', [], { tab: 'integrations' }],
  [/^\/ui\/mcp\/?$/, 'connections', [], { tab: 'connectors' }],
  [/^\/ui\/subscriptions\/?$/, 'subscriptions'],
  [/^\/ui\/subscriptions\/all\/?$/, 'all-subscriptions'],
  [/^\/ui\/context\/?$/, 'context'],
  [/^\/ui\/channel\/([A-Z0-9]{2,24})\/?$/, 'channel', ['id']],
  [/^\/ui\/profile\/([A-Za-z0-9_-]{1,80})\/?$/, 'person', ['id']],
  [/^\/ui\/skills\/?$/, 'skills'],
  [new RegExp(`^/ui/skill/${ID}/?$`), 'skill', ['id']],
  [/^\/ui\/workflows\/?$/, 'workflows'],
  [new RegExp(`^/ui/${ID}/workflow/${ID}/?$`), 'workflow', ['label', 'id']],
  [/^\/ui\/dashboards\/?$/, 'dashboards'],
  [new RegExp(`^/ui/${ID}/dashboard/${ID}/?$`), 'dashboard', ['label', 'id']],
  [/^\/ui\/projects\/?$/, 'projects'],
  [new RegExp(`^/ui/project/${ID}/?$`), 'project', ['id']],
  [/^\/ui\/pulls\/?$/, 'pulls'],
  [/^\/ui\/tickets\/?$/, 'tickets'],
  [/^\/ui\/billing\/?$/, 'usage', [], { tab: 'cost' }],
  [/^\/ui\/performance\/?$/, 'usage', [], { tab: 'performance' }],
  [/^\/ui\/git\/?$/, 'usage', [], { tab: 'git' }],
  [/^\/ui\/changelog\/?$/, 'changelog'],
  [/^\/ui\/access\/?$/, 'access'],
  [/^\/ui\/backend\/?$/, 'state'],
  [/^\/ui\/api\/?$/, 'api'],
  [/^\/ui\/desktop\/link\/?$/, 'desktop-link'],
];

export function match(path: string): { page: PageName; params: Record<string, string> } | null {
  for (const [pattern, page, names = [], fixed = {}] of ROUTES) {
    const found = path.match(pattern);
    if (!found) continue;
    const params = { ...fixed };
    names.forEach((name, i) => { params[name] = decodeURIComponent(found[i + 1] ?? '') });
    return { page, params };
  }
  return null;
}

/** What an address without a page shows. */
export const noSuchPage = () => html`<main class="page">${message({
  kind: 'find', title: 'There is no page at this address',
  note: 'The address may be mistyped, or the page may have been removed.',
  action: html`<a class="button" href="/ui/">Go to the overview</a>`,
})}</main>`;
