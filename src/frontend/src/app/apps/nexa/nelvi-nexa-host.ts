/**
 * The `nelvi::` host functions of the Nexa VM.
 *
 * Every function is a thin mapping onto the Core API method the previous
 * application engine already called: the same request, the same session, the
 * same server-side authorization. Nothing here adds a protocol or a permission
 * path. The declarations a program compiles against are `src/sdk/nexa/nelvi.nxsh`.
 */
import type { HostHandler, Value } from '@nexa/web';
import { NELVI_NEXA_EVENTS, NELVI_NEXA_FUNCTIONS, NELVI_NEXA_STRUCTS, type NelviNexaFunction } from './nelvi-nexa-api.generated';
import { composeTemplatesToProgram, composeToCore, composeToProgram } from './nelvi-nexa-compose';
import { fromJson, parseNexaType, toJson, type NexaType } from './nelvi-nexa-values';

const MAX_DEPTH = 24;

/** The wire type text of a type in source notation (`?T`, `T[]`, `map[string, T]`, struct name). */
/**
 * A program's struct always carries every field, but the Core rejects fields a handler does not
 * know, and some methods decode different fields per target (local or external storage). Unset
 * plain values ("", 0, false) are left out, which the Core reads exactly like sending them.
 * Optional fields (`some`) and lists keep their value.
 */
function withoutUnset(type: NexaType, request: Record<string, unknown>): Record<string, unknown> {
  if (type.kind !== 'struct') return request;
  for (const field of type.fields) {
    const name = field.name.replace(/_$/, '');
    if ((field.type.kind === 'string' && request[name] === '') || (field.type.kind === 'int' && request[name] === 0) || (field.type.kind === 'bool' && request[name] === false)) delete request[name];
  }
  return request;
}

export function wireTypeText(expression: string, depth = 0): string {
  if (depth > MAX_DEPTH) throw new Error(`Nexa type ${expression} is nested too deeply`);
  const text = expression.trim();
  if (text.startsWith('?')) return `?${wireTypeText(text.slice(1), depth + 1)}`;
  if (text.endsWith('[]')) return `[]${wireTypeText(text.slice(0, -2), depth + 1)}`;
  const map = /^map\[string,\s*(.+)\]$/.exec(text);
  if (map) return `map[string]${wireTypeText(map[1], depth + 1)}`;
  if (text === 'float64') return 'float64';
  if (text === 'string' || text === 'int' || text === 'bool') return text;
  const fields = NELVI_NEXA_STRUCTS[text];
  if (!fields) throw new Error(`Unknown Nexa type ${text}`);
  return `struct(${text}${fields.map(([name, type]) => `,${name}:${wireTypeText(type, depth + 1)}`).join('')})`;
}

const typeCache = new Map<string, { text: string; type: NexaType }>();
/** Wire type text and parsed tree for a source notation type. */
export function resolveType(expression: string): { text: string; type: NexaType } {
  let entry = typeCache.get(expression);
  if (!entry) { const text = wireTypeText(expression); entry = { text, type: parseNexaType(text) }; typeCache.set(expression, entry); }
  return entry;
}

/** What a window or application gives the host functions. */
export interface NelviNexaHost {
  requestApi(method: string, params: Record<string, unknown>): Promise<unknown>;
}

// The data of an entity is free-form too; the program encodes and decodes it with `json`.
const entityToProgram = (entity: unknown): unknown => ({ ...(entity ?? {}) as object, data: JSON.stringify((entity as { data?: unknown } | null)?.data ?? {}) });
const jsonObject = (text: unknown): unknown => {
  let value: unknown;
  try { value = JSON.parse(String(text ?? '')); } catch { throw new Error('NEXA_INVALID_JSON'); }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('NEXA_JSON_NOT_AN_OBJECT');
  return value;
};
// `auth.session` answers with the user and the session; the program sees the user.
// Service settings are free-form: the program edits them as indented JSON text.
const unwrap: Readonly<Record<string, (result: unknown) => unknown>> = {
  'nelvi::CurrentUser': result => (result as { user?: unknown } | null)?.user ?? null,
  'nelvi::ServiceConfig': result => {
    const view = (result ?? {}) as { values?: unknown; schema?: unknown };
    return { ...view, values: JSON.stringify(view.values ?? {}, null, 2), schemaText: JSON.stringify(view.schema ?? [], null, 2) };
  },
  'nelvi::ResolveComposeTemplates': composeTemplatesToProgram,
  'nelvi::GetEntity': entityToProgram,
  'nelvi::CreateEntity': entityToProgram,
  'nelvi::UpdateEntity': entityToProgram,
  'nelvi::QueryEntities': result => ({ ...(result ?? {}) as object, items: ((result as { items?: unknown[] | null } | null)?.items ?? []).map(entityToProgram) }),
};

/** The program sends back the text it edited; the Core takes a JSON object. */
const prepare: Readonly<Record<string, (params: Record<string, unknown>) => Record<string, unknown>>> = {
  'nelvi::SetServiceConfig': params => ({ ...params, values: jsonObject(params['values']) }),
  'nelvi::CreateEntity': params => ({ ...params, data: jsonObject(params['data']) }),
  'nelvi::UpdateEntity': params => ({ ...params, data: jsonObject(params['data']) }),
  'nelvi::QueryEntities': params => (params['filter'] ? { ...params, filter: jsonObject(params['filter']) } : params),
};

/** Builds the handler of one host function. */
export function nelviNexaHandler(name: string, definition: NelviNexaFunction, host: NelviNexaHost): HostHandler {
  const result = resolveType(definition.result);
  const args = definition.args.map(resolveType);
  return async request => {
    const params: Record<string, unknown> = {};
    if (args.length === 1) {
      const json = toJson(args[0].type, request.args[0].value);
      if (definition.key) params[definition.key] = json;
      else if (json && typeof json === 'object' && !Array.isArray(json)) Object.assign(params, withoutUnset(args[0].type, json as Record<string, unknown>));
    }
    const compose = definition.method.startsWith('compose.');
    const answer = await host.requestApi(definition.method, compose ? composeToCore(params) : prepare[name]?.(params) ?? params);
    const value: Value = { type: result.text, value: fromJson(result.type, (unwrap[name] ?? (compose ? composeToProgram : (r: unknown) => r))(answer)) };
    return value;
  };
}

/**
 * The `Try` twin of a function: the program gets `(result, error)`. A call the Core rejects (missing permission,
 * unknown id, a server message) gives the zero value and the message instead of stopping the program.
 */
export function nelviNexaTryHandler(name: string, definition: NelviNexaFunction, host: NelviNexaHost): HostHandler {
  const result = resolveType(definition.result);
  const inner = nelviNexaHandler(name, definition, host);
  const text = `(${result.text},error)`;
  return async (request, signal) => {
    try {
      const answer = await inner(request, signal);
      return { type: text, value: [answer?.value ?? null, null] } as Value;
    } catch (error) {
      if (signal.aborted) throw error;
      const message = (error instanceof Error ? error.message : String(error)) || 'Request failed';
      return { type: text, value: [fromJson(result.type, null), message] } as Value;
    }
  };
}

/** All `nelvi::` functions for one window. */
export function nelviNexaFunctions(host: NelviNexaHost): Record<string, HostHandler> {
  const functions: Record<string, HostHandler> = {};
  for (const [name, definition] of Object.entries(NELVI_NEXA_FUNCTIONS)) {
    functions[name] = nelviNexaHandler(name, definition, host);
    functions[`nelvi::Try${name.slice('nelvi::'.length)}`] = nelviNexaTryHandler(name, definition, host);
  }
  return functions;
}

/** Event names a program may declare (`event nelvi::Name()`), by Core topic. */
export const nelviNexaEvents: readonly string[] = Object.values(NELVI_NEXA_EVENTS);
export const nelviNexaEventByTopic = (topic: string): string | undefined => NELVI_NEXA_EVENTS[topic];
