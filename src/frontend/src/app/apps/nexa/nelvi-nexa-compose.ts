/**
 * Compose pages for Nexa programs.
 *
 * The Core stores a page as a tree of nodes. Nexa has no recursive structs, so a
 * program holds the same nodes as one list in reading order, each with its depth:
 * a node and everything inside it is a contiguous part of the list. Page values
 * and actions become lists as well. Nothing else changes; the Core validates the
 * document it receives like any other.
 */
type Json = Record<string, unknown>;

const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value);
const objects = (value: unknown): Json[] => Array.isArray(value) ? value.filter(isObject) : [];
const entries = (value: unknown): [string, unknown][] => isObject(value) ? Object.entries(value).sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0) : [];
/** Node types that hold other nodes. The Core rejects children on all others. */
const CONTAINERS: ReadonlySet<unknown> = new Set(['section', 'card', 'container', 'layout', 'form']);

/** Tree to list. */
export function composeNodeList(nodes: unknown, depth = 0): Json[] {
  return objects(nodes).flatMap(node => {
    const { children, ...own } = node;
    return [{ ...own, depth }, ...composeNodeList(children, depth + 1)];
  });
}

/** List to tree. A node deeper than one level below its predecessor belongs to that predecessor. */
export function composeNodeTree(list: unknown): Json[] {
  const roots: Json[] = [];
  const open: { depth: number; children: Json[] }[] = [];
  for (const entry of objects(list)) {
    const { depth, ...own } = entry;
    const level = Number(depth) || 0;
    while (open.length && open[open.length - 1].depth >= level) open.pop();
    // Unset fields stay out: the Core accepts only the fields that belong to a node type.
    const node = Object.fromEntries(Object.entries(own).filter(([, value]) => value !== '' && value !== 0 && value !== false && value !== null && !(isObject(value) && !Object.keys(value).length)));
    const children: Json[] = [];
    if (CONTAINERS.has(node['type'])) node['children'] = children;
    // `false` differs from "not set" here.
    if (own['visitorRegistrationAllowed'] === false) node['visitorRegistrationAllowed'] = false;
    (open.length ? open[open.length - 1].children : roots).push(node);
    open.push({ depth: level, children });
  }
  return roots;
}

const kindOf = (value: unknown): string => typeof value === 'boolean' ? 'boolean' : typeof value === 'number' ? 'number' : 'string';
function scalar(kind: unknown, value: unknown): string | number | boolean {
  const text = String(value ?? '');
  if (kind === 'boolean') return text === 'true';
  if (kind === 'number') return Math.trunc(Number(text) || 0);
  return text;
}

function documentToProgram(document: unknown): Json {
  const source = isObject(document) ? document : {};
  const logic = isObject(source['logic']) ? source['logic'] : {};
  return {
    nodes: composeNodeList(source['nodes']),
    state: entries(logic['state']).map(([key, value]) => ({ key, kind: kindOf(value), value: String(value) })),
    steps: entries(logic['actions']).flatMap(([action, steps]) => objects(steps).map(step => ({
      action, operation: step['type'], key: step['key'],
      value: step['type'] === 'set' ? String(step['value']) : step['type'] === 'increment' ? String(step['amount']) : '',
    }))),
  };
}

function documentToCore(document: unknown): Json {
  const source = isObject(document) ? document : {};
  const values = objects(source['state']);
  const kinds = new Map(values.map(value => [value['key'], value['kind']]));
  const actions: Record<string, Json[]> = {};
  for (const step of objects(source['steps'])) {
    const operation = step['operation'];
    (actions[String(step['action'])] ??= []).push({
      type: operation, key: step['key'],
      ...(operation === 'set' ? { value: scalar(kinds.get(step['key']), step['value']) } : {}),
      ...(operation === 'increment' ? { amount: scalar('number', step['value']) } : {}),
    });
  }
  return {
    version: 3, nodes: composeNodeTree(source['nodes']),
    ...(values.length ? { logic: { state: Object.fromEntries(values.map(value => [String(value['key']), scalar(value['kind'], value['value'])])), actions } } : {}),
  };
}

function templatesToProgram(templates: unknown): Json {
  const source = isObject(templates) ? templates : {};
  return {
    buttonPrimary: source['buttonPrimary'] ?? null,
    registry: entries(source['registry']).map(([id, value]) => ({ ...(isObject(value) ? value : {}), id })),
    fragments: entries(source['fragments']).map(([id, value]) => {
      const fragment = isObject(value) ? value : {};
      return { id, name: fragment['name'], nodes: composeNodeList([fragment['root']]) };
    }),
  };
}

function templatesToCore(templates: unknown): Json {
  const source = isObject(templates) ? templates : {};
  const registry = objects(source['registry']);
  const fragments = objects(source['fragments']);
  return {
    ...(source['buttonPrimary'] ? { buttonPrimary: source['buttonPrimary'] } : {}),
    ...(registry.length ? { registry: Object.fromEntries(registry.map(({ id, button, ...rest }) => [String(id), { ...rest, ...(button ? { button } : {}) }])) } : {}),
    ...(fragments.length ? { fragments: Object.fromEntries(fragments.map(({ id, name, nodes }) => [String(id), { name, root: composeNodeTree(nodes)[0] }])) } : {}),
  };
}

/** An answer of a `compose.*` method, with its pages and templates in the form a program reads. */
export function composeToProgram(answer: unknown): unknown {
  if (Array.isArray(answer)) return answer.map(composeToProgram);
  if (!isObject(answer)) return answer;
  return {
    ...answer,
    ...(Array.isArray(answer['items']) ? { items: answer['items'].map(composeToProgram) } : {}),
    ...('document' in answer ? { document: documentToProgram(answer['document']) } : {}),
    ...('templates' in answer ? { templates: templatesToProgram(answer['templates']) } : {}),
  };
}
export const composeTemplatesToProgram = templatesToProgram;

/** A request for a `compose.*` method, with its page or templates in the form the Core stores. */
export function composeToCore(params: Json): Json {
  return {
    ...params,
    ...('document' in params ? { document: documentToCore(params['document']) } : {}),
    ...('templates' in params ? { templates: templatesToCore(params['templates']) } : {}),
  };
}
