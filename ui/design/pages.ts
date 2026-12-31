import * as api from '../js/api.js';
import { byId } from '../js/dom.js';
import { state } from '../js/state.js';
import * as questions from '../js/lib/questions.js';
import { startSampleApi } from './sample-api.js';
import { showPageSamples } from './page-samples.js';
import { showShellSample } from './shell-sample.js';

startSampleApi();

// What the console's own start does before its first page: who is signed in, what the deployment has, what waits for them.
const [settings, me] = await Promise.all([api.get('/api/settings'), api.get('/api/me')]);
state.me = me;
state.settings = { header: settings.header || state.settings.header, projects: settings.projects === true, subscriptions: settings.subscriptions === true, gateway: settings.gateway === true, desktop: settings.desktop || null, version: settings.version || '' };
await questions.refresh().catch(() => {});

const section = byId('pages', HTMLElement);
const shell = showShellSample(byId('shell-sample', HTMLElement), address => {
  pages.open(address);
  section.scrollIntoView();
});
const pages = showPageSamples(byId('page-bar', HTMLElement), byId('page-sample', HTMLElement), menuKey => shell.show(menuKey, questions.list().length));
shell.show('overview', questions.list().length);

// A page and its answers are loaded when the section comes near the window, so a guide that is only read stays light.
const near = new IntersectionObserver(entries => {
  if (!entries.some(entry => entry.isIntersecting)) return;
  near.disconnect();
  pages.start();
}, { rootMargin: '800px' });
near.observe(section);
