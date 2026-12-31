import { html, render } from '../js/view.js';
import { byId } from '../js/dom.js';
import { own } from '../js/data.js';
import { GUIDE_PATH } from '../js/format.js';
import { icon, logo } from '../js/parts/icons.js';
import { MENU } from '../js/shell/menu.js';
import { drawQuickTheme } from './quick-theme.js';
import { drawTour } from './tour.js';
import { drawAccess } from './sections/access.js';
import { drawCode } from './sections/code.js';
import { drawContext } from './sections/context.js';
import { drawGlossary } from './sections/glossary.js';
import { drawIdeas } from './sections/ideas.js';
import { drawMemory } from './sections/memory.js';
import { drawPlanner } from './sections/planner.js';
import { drawRequest } from './sections/request.js';
import { drawSessions } from './sections/sessions.js';
import { drawUnattended } from './sections/unattended.js';

const SECTIONS: Record<string, (host: HTMLElement) => void> = {
  ideas: drawIdeas,
  tour: drawTour,
  request: drawRequest,
  context: drawContext,
  memory: drawMemory,
  planner: drawPlanner,
  access: drawAccess,
  sessions: drawSessions,
  unattended: drawUnattended,
  parts: drawCode,
  glossary: drawGlossary,
};

const CONSOLE_PAGES = ['overview', 'sessions', 'workflows'];
const pages = MENU.flatMap(group => group.items).filter(item => CONSOLE_PAGES.includes(item.key));

render(logo(30), byId('menu-logo', HTMLElement));
render(html`<p class="menu-group" id="menu-console">In the console</p>
  <ul aria-labelledby="menu-console">${pages.map(page => html`<li><a class="menu-item" href=${page.href}>${icon(page.icon)}<span>${page.name}</span></a></li>`)}</ul>
  <p class="menu-group" id="menu-guides">Guides</p>
  <ul aria-labelledby="menu-guides"><li><a class="menu-item" href=${GUIDE_PATH}>Design guide</a></li></ul>`, byId('menu-more', HTMLElement));
drawQuickTheme(byId('quick-theme', HTMLElement));

document.querySelectorAll<HTMLElement>('[data-section]').forEach(host => {
  const name = host.dataset.section ?? '';
  const draw = own(SECTIONS, name);
  if (!draw) throw new Error(`The guide has no section named "${name}".`);
  draw(host);
});
byId('guide-waits', HTMLElement).remove();

// The address may name a section, and the browser went there before the sections above it were drawn.
if (location.hash) document.getElementById(location.hash.slice(1))?.scrollIntoView();
