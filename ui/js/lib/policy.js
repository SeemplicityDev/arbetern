export const EVERYONE = '*';

const GROUP_RE = /^S[A-Z0-9]{2,}$/;
const USER_RE = /^[UW][A-Z0-9]{2,}$/;
const DOMAIN_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/;
const LOCAL_RE = /^[^\s@*]+$/;
const SERVICE_RE = /^[a-z0-9][a-z0-9._:/-]{0,126}$/;
export const SERVICE_PREFIX = 'svc:';

const asciiLower = s => s.replace(/[A-Z]/g, c => c.toLowerCase());

function lastSegment(url) {
  try {
    return new URL(url).pathname.split('/').filter(Boolean).pop() || '';
  } catch (e) {
    return '';
  }
}

function guessKind(value) {
  if (value.startsWith('@')) return 'domain';
  if (value.includes('@')) return 'email';
  if (/^S[A-Z0-9]{2,}$/i.test(value)) return 'group';
  if (/^[UW][A-Z0-9]{2,}$/i.test(value)) return 'user';
  return value.includes('.') ? 'domain' : '';
}

/** The subject one typed line names: an email address, a domain, a Slack group or user id, or a Slack link to one; throws when it is none. */
export function subjectOf(text) {
  const raw = String(text || '').trim();
  if (raw === EVERYONE) return EVERYONE;
  const prefixed = /^(group|user|email|domain):(.*)$/i.exec(raw);
  const value = prefixed ? prefixed[2].trim() : /^https?:\/\//i.test(raw) ? lastSegment(raw) : raw;
  const kind = prefixed ? prefixed[1].toLowerCase() : guessKind(value);
  if (kind === 'group' && GROUP_RE.test(value.toUpperCase())) return 'group:' + value.toUpperCase();
  if (kind === 'user' && USER_RE.test(value.toUpperCase())) return 'user:' + value.toUpperCase();
  if (kind === 'domain' && DOMAIN_RE.test(asciiLower(value.replace(/^@/, '')))) return 'domain:' + asciiLower(value.replace(/^@/, ''));
  if (kind === 'email') {
    const [local, domain, extra] = asciiLower(value).split('@');
    if (extra === undefined && LOCAL_RE.test(local) && DOMAIN_RE.test(domain || '')) return 'email:' + asciiLower(value);
  }
  throw new Error(`“${raw}” is not an email address, an email domain or a Slack group or user id.`);
}

/** Why a service name would be refused, or '' when it is fine. */
export function serviceError(name) {
  return name.startsWith(SERVICE_PREFIX) || !SERVICE_RE.test(name)
    ? 'A service name is up to 127 lowercase letters, digits and . _ : / -, and does not start with svc:.'
    : '';
}

const key = (...parts) => JSON.stringify(parts);

/** Keys of the single grants a policy is made of. */
export const fact = {
  use: subject => key('use', subject),
  role: (role, subject) => key('role', role, subject),
  grant: (integration, subject) => key('grant', integration, subject),
  start: (service, subject) => key('start', service, subject),
  service: name => key('service', name),
  reach: (service, integration) => key('reach', service, integration),
  owner: service => key('owner', service),
  channel: (service, channel) => key('channel', service, channel),
  confirm: tool => key('confirm', tool),
  derived: integration => key('derived', integration),
};

/** The kind and names a fact key was built from. */
export const partsOf = k => JSON.parse(k);

const SUBJECT_AT = { use: 1, role: 2, grant: 2, start: 2 };
const SERVICE_KINDS = ['service', 'reach', 'start', 'owner', 'channel'];

/** The subject a fact grants something to, or '' for facts about services, tools and checks. */
export function subjectIn(k) {
  const p = partsOf(k);
  return Object.hasOwn(SUBJECT_AT, p[0]) ? p[SUBJECT_AT[p[0]]] : '';
}

/** The service a fact belongs to, or ''. */
export function serviceIn(k) {
  const p = partsOf(k);
  return SERVICE_KINDS.includes(p[0]) ? p[1] : '';
}

const entries = o => Object.entries(o || {});

function addLevels(facts, rule, at) {
  for (const v of rule.read || []) if (!facts.has(at(v))) facts.set(at(v), 'read');
  for (const v of rule.write || []) facts.set(at(v), 'write');
}

/** Every grant a policy document makes; a level is 'read' or 'write', which includes read. */
export function factsOf(doc) {
  const f = new Map();
  for (const s of doc.use || []) f.set(fact.use(s), true);
  for (const [id, rule] of entries(doc.integrations)) addLevels(f, rule, s => fact.grant(id, s));
  for (const [role, list] of entries(doc.roles)) for (const s of list || []) f.set(fact.role(role, s), true);
  for (const [name, rule] of entries(doc.services)) {
    f.set(fact.service(name), true);
    addLevels(f, rule, id => fact.reach(name, id));
    for (const s of rule.trigger || []) f.set(fact.start(name, s), true);
    for (const c of rule.channels || []) f.set(fact.channel(name, c), true);
    if (rule.owner) f.set(fact.owner(name), rule.owner);
  }
  for (const tool of doc.confirm || []) f.set(fact.confirm(tool), true);
  for (const [id, mode] of entries(doc.derived)) f.set(fact.derived(id), mode);
  return f;
}

/** Subjects the facts grant anything to, in the order they first appear. */
export function subjectsOf(facts) {
  const out = new Set();
  for (const k of facts.keys()) {
    const s = subjectIn(k);
    if (s) out.add(s);
  }
  return [...out];
}

export function servicesOf(facts) {
  return [...facts.keys()].map(partsOf).filter(p => p[0] === 'service').map(p => p[1]);
}

export function integrationsOf(facts) {
  const out = new Set();
  for (const k of facts.keys()) {
    const p = partsOf(k);
    if (p[0] === 'grant' || p[0] === 'derived') out.add(p[1]);
    else if (p[0] === 'reach') out.add(p[2]);
  }
  return out;
}

export function dropSubject(facts, subject) {
  for (const k of [...facts.keys()]) if (subjectIn(k) === subject) facts.delete(k);
}

export function dropService(facts, name) {
  for (const k of [...facts.keys()]) if (serviceIn(k) === name) facts.delete(k);
}

/** The Slack channels a service may post in; empty means any. */
export function channelsOf(facts, service) {
  return [...facts.keys()].map(partsOf).filter(p => p[0] === 'channel' && p[1] === service).map(p => p[2]);
}

/** Replaces a service's Slack channels with the ids one typed line names, separated by commas or spaces. */
export function setChannels(facts, service, text) {
  for (const c of channelsOf(facts, service)) facts.delete(fact.channel(service, c));
  for (const c of String(text || '').toUpperCase().split(/[\s,]+/).filter(Boolean)) facts.set(fact.channel(service, c), true);
}

/** Every fact whose value differs between two sets, as {key, from, to}; undefined means not granted. */
export function diff(before, after) {
  const out = [];
  for (const [k, v] of before) if (after.get(k) !== v) out.push({ key: k, from: v, to: after.get(k) });
  for (const [k, v] of after) if (!before.has(k)) out.push({ key: k, from: undefined, to: v });
  return out;
}

/** Applies changes made against an older policy to a newer one; a change the newer one made differently is skipped. */
export function rebase(fresh, ops) {
  const facts = new Map(fresh);
  const skipped = [];
  for (const op of ops) {
    const now = facts.get(op.key);
    if (now === op.to) continue;
    if (now !== op.from) { skipped.push(op); continue; }
    if (op.to === undefined) facts.delete(op.key);
    else facts.set(op.key, op.to);
  }
  return { facts, skipped };
}

function shapeOf(facts) {
  const s = { use: [], roles: {}, grants: {}, services: {}, confirm: [], derived: {} };
  for (const name of servicesOf(facts)) s.services[name] = { read: [], write: [], trigger: [], channels: [], owner: facts.get(fact.owner(name)) || '' };
  for (const [k, v] of facts) {
    const [kind, a, b] = partsOf(k);
    switch (kind) {
      case 'use': s.use.push(a); break;
      case 'role': (s.roles[a] || (s.roles[a] = [])).push(b); break;
      case 'grant': (s.grants[a] || (s.grants[a] = { read: [], write: [] }))[v].push(b); break;
      case 'confirm': s.confirm.push(a); break;
      case 'derived': s.derived[a] = v; break;
      case 'reach': if (s.services[a]) s.services[a][v].push(b); break;
      case 'start': if (s.services[a]) s.services[a].trigger.push(b); break;
      case 'channel': if (s.services[a]) s.services[a].channels.push(b); break;
    }
  }
  return s;
}

function keepOrder(old, list) {
  const left = new Set(list);
  const kept = (old || []).filter(v => left.delete(v));
  return [...kept, ...left];
}

const compact = o => Object.fromEntries(Object.entries(o).filter(([, v]) => (Array.isArray(v) ? v.length : v)));

function mapOf(old = {}, now, touched, build) {
  const out = {};
  for (const name of new Set([...Object.keys(old), ...Object.keys(now)])) {
    const value = !touched(name) ? old[name] : Object.hasOwn(now, name) ? build(old[name], now[name], name) : undefined;
    if (value !== undefined) out[name] = value;
  }
  return Object.keys(out).length ? out : undefined;
}

const levels = (old = {}, now) => ({ read: keepOrder(old.read, now.read), write: keepOrder(old.write, now.write) });

/** The document to store: what changed is rebuilt from the facts, everything else is kept exactly as it was loaded. */
export function docOf(base, facts) {
  const changed = diff(factsOf(base), facts).map(op => partsOf(op.key));
  const touched = (kinds, name) => changed.some(p => kinds.includes(p[0]) && (name === undefined || p[1] === name));
  const now = shapeOf(facts);
  return compact({
    use: touched(['use']) ? keepOrder(base.use, now.use) : base.use,
    integrations: mapOf(base.integrations, now.grants, id => touched(['grant'], id), (old, g) => compact(levels(old, g))),
    confirm: touched(['confirm']) ? keepOrder(base.confirm, now.confirm) : base.confirm,
    roles: mapOf(base.roles, now.roles, role => touched(['role'], role), keepOrder),
    services: mapOf(base.services, now.services, name => touched(SERVICE_KINDS, name), (old = {}, s, name) => compact({
      ...old,
      ...(touched(['reach'], name) ? levels(old, s) : { read: old.read, write: old.write }),
      channels: touched(['channel'], name) ? keepOrder(old.channels, s.channels) : old.channels,
      trigger: touched(['start'], name) ? keepOrder(old.trigger, s.trigger) : old.trigger,
      owner: touched(['owner'], name) ? s.owner : old.owner,
    })),
    derived: mapOf(base.derived, now.derived, id => touched(['derived'], id), (old, mode) => mode),
  });
}
