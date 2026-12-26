import { render } from '../../js/view.js';
import { terms } from '../parts.js';

export function drawIdeas(host: HTMLElement) {
  render(terms([
    ['Context over personas', 'The right context for each request, in place of one bot that knows everything.'],
    ['A small model plans, a large one works', 'A small model on CPU picks the model and the pod, then shapes the request while the pod starts.'],
    ['The pod holds nothing', 'No credentials but the token of its own session, and one way out: the gateway.'],
    ['Every write is accountable', 'Checked for the person who asked, confirmed first where it matters, and written to the audit log.'],
    ['Unattended work, same machinery', 'Workflows, prompt dashboards and projects are sessions too.'],
    ['State is data', 'One S3 bucket holds all of it. The servers are replicas that can be replaced at any time.'],
  ]), host);
}
