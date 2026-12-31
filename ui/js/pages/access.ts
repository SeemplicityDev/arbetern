import { html, nothing } from '../view.js';
import { own } from '../data.js';
import { hasRole, state } from '../state.js';
import { plural } from '../format.js';
import { toast } from '../lib/toast.js';
import { pageHead, tabs } from '../parts/layout.js';
import { message, notice } from '../parts/states.js';
import { devicesPanel } from '../parts/devices.js';
import { policyTab, unsavedChanges } from './access/policy.js';
import { keysTab } from './access/keys.js';
import { subscriptionsTab } from './access/subscriptions.js';
import { gatewaysTab } from './access/gateways.js';
import { auditTab } from './access/audit.js';
import type { PageContext } from '../router.js';

const PATH = '/ui/access';

/** One view of the page, as the module that makes it hands it over. */
interface Tab {
  load: () => Promise<unknown>;
  view: () => unknown;
  /** Reads what the address names for this view. */
  route?: () => void;
  pane?: () => unknown;
  paneLabel?: () => string;
  /** What a window too narrow for both shows. */
  showing?: () => 'list' | 'details';
  /** The buttons of the page head. */
  actions?: () => unknown;
}

function devicesTab(ctx: PageContext, draw: () => void) {
  const panel = devicesPanel(ctx, { all: true, draw });
  return {
    load: panel.load,
    view: () => html`<p class="tab-text">Every desktop app that people have linked to this console.</p>${panel.view()}`,
  };
}

const TABS = {
  policy: { name: 'Policy', href: PATH, title: 'Access policy', make: policyTab },
  keys: { name: 'API keys', href: `${PATH}?tab=keys`, title: 'API keys', make: keysTab },
  devices: { name: 'Devices', href: `${PATH}?tab=devices`, title: 'Devices', make: devicesTab },
  subscriptions: { name: 'Subscriptions', href: `${PATH}?tab=subscriptions`, title: 'Subscriptions', make: subscriptionsTab },
  gateways: { name: 'Gateways', href: `${PATH}?tab=gateways`, title: 'Gateways', make: gatewaysTab },
  audit: { name: 'Audit', href: `${PATH}?tab=audit`, title: 'Audit log', make: auditTab },
};

type TabKey = keyof typeof TABS;

// The views of features a deployment turns on.
const OPTIONAL: Readonly<Record<string, 'subscriptions' | 'gateway'>> = { subscriptions: 'subscriptions', gateways: 'gateway' };

const isOffered = (key: string) => {
  const feature = own(OPTIONAL, key);
  return !feature || state.settings[feature];
};
const isTabKey = (key: string | null): key is TabKey => key !== null && Object.hasOwn(TABS, key) && isOffered(key);

const unsavedText = (n: number) => `${plural(n, 'change')} to the access policy ${n === 1 ? 'is' : 'are'} not saved`;

export default {
  mount(ctx: PageContext) {
    if (!hasRole('access_admin')) {
      ctx.render(html`<main class="page">
        ${pageHead({ title: 'Access' })}
        ${message({
          kind: 'lock',
          title: 'This page is for access admins',
          note: html`You do not hold that role, so nothing was asked of the server. An access admin grants roles in the access policy; yours are listed on your <a href="/ui/profile">profile</a>.${hasRole('state_viewer') ? html` You can still browse the <a href="/ui/backend">stored state</a>.` : nothing}`,
        })}
      </main>`);
      return undefined;
    }

    const made: Partial<Record<TabKey, Tab>> = {};
    const keyNow = (): TabKey => {
      const key = ctx.query.get('tab');
      return isTabKey(key) ? key : 'policy';
    };
    const tabOf = (key: TabKey): Tab => made[key] || (made[key] = TABS[key].make(ctx, () => draw()));

    function draw() {
      const key = keyNow();
      const tab = tabOf(key);
      const pane = tab.pane ? tab.pane() : null;
      const unsaved = key === 'policy' ? 0 : unsavedChanges();
      ctx.show(tab.showing ? tab.showing() : 'list');
      ctx.render(html`<main class="page ${pane ? 'has-picks' : ''}">
          ${pageHead({ title: 'Access', note: 'Who may do what through the assistant, and what was decided.', actions: tab.actions ? tab.actions() : nothing })}
          ${tabs('Views of access', Object.entries(TABS).filter(([k]) => isOffered(k)).map(([, t]) => ({ href: t.href, name: t.name })), TABS[key].href)}
          ${unsaved ? notice({ text: `${unsavedText(unsaved)}. ${unsaved === 1 ? 'It is kept until you save or discard it' : 'They are kept until you save or discard them'}.`, action: html`<a class="button" href=${PATH}>Open the policy</a>` }) : nothing}
          ${tab.view()}
        </main>
        ${pane ? html`<aside class="pane picks" aria-label=${tab.paneLabel ? tab.paneLabel() : nothing}>${pane}</aside>` : nothing}`);
    }

    function route() {
      const key = keyNow();
      const tab = tabOf(key);
      ctx.title(TABS[key].title);
      if (tab.route) tab.route();
      draw();
      return tab.load();
    }

    ctx.onRoute(route);
    ctx.onLeave(() => {
      const unsaved = unsavedChanges();
      // A page mounted again after the person's access was read anew is not a page left.
      if (!unsaved || /^\/ui\/access\/?$/.test(location.pathname)) return;
      toast(`${unsavedText(unsaved)}. ${unsaved === 1 ? 'It stays' : 'They stay'} until you reload or close this tab.`, { action: { label: 'Back to the policy', run: () => ctx.go(PATH) } });
    });
    return route();
  },
};
