import type { IntegrationView } from '../api.gen.js';
import { capital } from '../format.js';

/** The prefix of the tools the gateway serves, as a session's events name them. */
export const GATEWAY = 'arbetern_';

/** The tool a session's pod serves itself, to run parts of a request side by side. */
const SUBAGENTS = 'subagents_run';

/** A tool in words, and where it runs. */
export interface NamedTool {
  name: string;
  place: string;
}

/** Names a tool in words and says where it runs: its integration, or the session's workspace for the pod's own tools. */
export function toolNamer(cards: readonly IntegrationView[] = []): (tool: string) => NamedTool {
  const byTool = new Map<string, IntegrationView>();
  const proper = new Map<string, string>();
  const named = new Map<string, NamedTool>([[SUBAGENTS, { name: 'Run subagents', place: 'Session' }]]);
  for (const card of cards) {
    proper.set(String(card.id).toLowerCase(), card.name || card.id);
    for (const t of card.tools || []) byTool.set(t.name, card);
  }
  return tool => {
    const kept = named.get(tool);
    if (kept) return kept;
    const ours = tool.startsWith(GATEWAY);
    const bare = ours ? tool.slice(GATEWAY.length) : tool;
    const card = byTool.get(bare) || cards.find(c => bare.startsWith(c.id + '_')) || null;
    const short = card && bare.startsWith(card.id + '_') ? bare.slice(card.id.length + 1) : bare;
    const text = short.split(/[_\s-]+/).filter(Boolean).map(w => proper.get(w.toLowerCase()) || w).join(' ');
    const out = { name: capital(text) || 'Step', place: card ? card.name || card.id : ours ? '' : 'Workspace' };
    named.set(tool, out);
    return out;
  };
}
