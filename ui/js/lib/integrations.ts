import * as api from '../api.js';
import type { IntegrationView, McpConnector } from '../api.gen.js';
import { policyCards, policyIdOf } from '../state.js';

/** An integration of the catalogue, or a connector: its name and the page that shows it. */
export interface Reached {
  name: string;
  href: string;
  connector?: boolean;
}

/** What the access policy can grant, by the id the policy knows it by; connectors are mcp:<id>. */
export type ReachCatalog = Map<string, Reached>;

export function reachCatalog(cards: readonly IntegrationView[] | null | undefined, connectors: readonly McpConnector[] | null | undefined) {
  const out: ReachCatalog = new Map();
  for (const [id, card] of policyCards(cards || [])) {
    const first = (cards || []).find(c => policyIdOf(c.id) === id);
    out.set(id, { name: card.name, href: `/ui/integrations?open=${encodeURIComponent(first ? first.id : id)}` });
  }
  for (const c of connectors || []) out.set(`mcp:${c.id}`, { name: c.name || 'Unnamed connector', href: `/ui/mcp?open=${encodeURIComponent(c.id)}`, connector: true });
  return out;
}

/** Reads the catalogue; a list that cannot be read leaves its part out. */
export async function loadReachCatalog() {
  const [cards, connectors] = await Promise.all([api.settle(api.get('/api/integrations')), api.settle(api.get('/api/mcp'))]);
  return reachCatalog(cards.data, connectors.data);
}
