/**
 * Converts between the JSON of the Core API and typed Nexa values.
 *
 * Nexa is not changed for Nelvi: its strict decoding never sees server data.
 * This module reads the wire type a program declared for a host function and
 * builds the value from the JSON the Core sent. Fields the program does not
 * declare are dropped, fields the Core did not send get their zero value and
 * a null becomes the zero value, so an added or missing field never breaks an
 * application.
 */
import type { Value, ValueData } from '@nexa/web';

export type NexaType =
  | { readonly kind: 'int' | 'bool' | 'string' | 'error' | 'byte' | 'float' }
  | { readonly kind: 'array' | 'optional'; readonly item: NexaType }
  | { readonly kind: 'fixed'; readonly length: number; readonly item: NexaType }
  | { readonly kind: 'map'; readonly key: NexaType; readonly item: NexaType }
  | { readonly kind: 'struct'; readonly name: string; readonly fields: readonly { readonly name: string; readonly type: NexaType }[] }
  | { readonly kind: 'tuple'; readonly items: readonly NexaType[] }
  | { readonly kind: 'enum'; readonly name: string; readonly base: 'byte' | 'int'; readonly members: readonly { readonly name: string; readonly value: bigint }[] };

const MAX_DEPTH = 32;
const NAME = /^[A-Za-z_][A-Za-z0-9_]*/;

/** Parses the canonical text of a wire type, for example `[]struct(User,id:string,tags:[]string)`. */
export function parseNexaType(text: string): NexaType {
  let i = 0;
  const take = (token: string): boolean => { if (!text.startsWith(token, i)) return false; i += token.length; return true; };
  const need = (token: string): void => { if (!take(token)) throw new Error(`Nexa type: expected ${token} at ${i} in ${text}`); };
  const name = (): string => { const m = NAME.exec(text.slice(i)); if (!m) throw new Error(`Nexa type: expected a name at ${i} in ${text}`); i += m[0].length; return m[0]; };
  const parse = (depth: number): NexaType => {
    if (depth > MAX_DEPTH) throw new Error('Nexa type: too deeply nested');
    let base: NexaType;
    if (take('?')) return { kind: 'optional', item: parse(depth + 1) };
    if (take('[]')) return { kind: 'array', item: parse(depth + 1) };
    if (take('map[')) { const key = parse(depth + 1); need(']'); return { kind: 'map', key, item: parse(depth + 1) }; }
    if (take('[')) {
      const m = /^\d{1,5}/.exec(text.slice(i)); if (!m) throw new Error('Nexa type: array length expected');
      i += m[0].length; need(']'); return { kind: 'fixed', length: Number(m[0]), item: parse(depth + 1) };
    }
    if (take('enum(')) {
      const enumName = name(); need(','); const baseName = name();
      if (baseName !== 'byte' && baseName !== 'int') throw new Error('Nexa type: invalid enum base');
      const members: { name: string; value: bigint }[] = [];
      while (take(',')) { const memberName = name(); need(':'); const m = /^-?\d{1,19}/.exec(text.slice(i)); if (!m) throw new Error('Nexa type: enum value expected'); i += m[0].length; members.push({ name: memberName, value: BigInt(m[0]) }); }
      need(')'); base = { kind: 'enum', name: enumName, base: baseName, members };
    } else if (take('struct(')) {
      const structName = name(); const fields: { name: string; type: NexaType }[] = [];
      while (take(',')) { const fieldName = name(); need(':'); fields.push({ name: fieldName, type: parse(depth + 1) }); }
      need(')'); base = { kind: 'struct', name: structName, fields };
    } else if (take('(')) {
      const items: NexaType[] = [parse(depth + 1)];
      while (take(',')) items.push(parse(depth + 1));
      need(')'); base = { kind: 'tuple', items };
    } else {
      const n = name();
      if (n === 'int' || n === 'bool' || n === 'string' || n === 'error' || n === 'byte') base = { kind: n };
      else if (/^float(8|16|32|64|128|256|512)$/.test(n)) base = { kind: 'float' };
      else throw new Error(`Nexa type: unknown type ${n}`);
    }
    return base;
  };
  const type = parse(0);
  if (i !== text.length) throw new Error(`Nexa type: trailing text at ${i} in ${text}`);
  return type;
}

const bytesOf = (s: string): Uint8Array => new TextEncoder().encode(s);
function compareBytes(a: Uint8Array, b: Uint8Array): number {
  const n = Math.min(a.length, b.length);
  for (let i = 0; i < n; i++) if (a[i] !== b[i]) return a[i] - b[i];
  return a.length - b.length;
}
const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

function toBigint(json: unknown): bigint {
  if (typeof json === 'bigint') return json;
  if (typeof json === 'number' && Number.isFinite(json)) return BigInt(Math.trunc(json));
  if (typeof json === 'string' && /^-?\d{1,19}$/.test(json)) return BigInt(json);
  if (typeof json === 'boolean') return json ? 1n : 0n;
  return 0n;
}
function toText(json: unknown): string {
  if (typeof json === 'string') return json;
  if (json === null || json === undefined) return '';
  // Free-form data the Core does not type travels as JSON text.
  return JSON.stringify(json) ?? '';
}

/** The zero value of a type: what a null or missing field becomes. */
export function zeroData(type: NexaType): ValueData {
  switch (type.kind) {
    case 'int': return 0n;
    case 'bool': return false;
    case 'string': return '';
    case 'error': return null;
    case 'byte': return 0;
    case 'float': return 0;
    case 'optional': return null;
    case 'array': case 'map': return [];
    case 'fixed': return Array.from({ length: type.length }, () => zeroData(type.item));
    case 'struct': return type.fields.map(f => zeroData(f.type));
    case 'tuple': return type.items.map(zeroData);
    case 'enum': return type.base === 'byte' ? Number(type.members[0]?.value ?? 0n) : (type.members[0]?.value ?? 0n);
  }
}

/** Builds the value of a declared type from JSON. */
export function fromJson(type: NexaType, json: unknown, depth = 0): ValueData {
  if (depth > MAX_DEPTH) throw new Error('JSON value is nested too deeply');
  switch (type.kind) {
    case 'int': return toBigint(json);
    case 'bool': return json === true || json === 'true' || json === 1;
    case 'string': return toText(json);
    case 'error': return typeof json === 'string' && json ? json : null;
    case 'byte': return Math.min(255, Math.max(0, Math.trunc(Number(json) || 0)));
    case 'float': { const n = Number(json); return Number.isFinite(n) ? n : 0; }
    case 'optional': return json === null || json === undefined ? null : { some: fromJson(type.item, json, depth + 1) };
    case 'array': return Array.isArray(json) ? json.map(item => fromJson(type.item, item, depth + 1)) : [];
    case 'fixed': return Array.from({ length: type.length }, (_, i) => Array.isArray(json) && i < json.length ? fromJson(type.item, json[i], depth + 1) : zeroData(type.item));
    case 'struct': {
      const object = isObject(json) ? json : {};
      return type.fields.map(f => {
        const key = Object.hasOwn(object, f.name) ? f.name : Object.hasOwn(object, f.name.replace(/_$/, '')) ? f.name.replace(/_$/, '') : null;
        return key === null || object[key] === null || object[key] === undefined ? zeroData(f.type) : fromJson(f.type, object[key], depth + 1);
      });
    }
    case 'tuple': return type.items.map((item, i) => Array.isArray(json) && i < json.length ? fromJson(item, json[i], depth + 1) : zeroData(item));
    case 'map': {
      const entries: [ValueData, ValueData][] = [];
      if (isObject(json)) for (const [k, v] of Object.entries(json)) entries.push([fromJson(type.key, k, depth + 1), fromJson(type.item, v, depth + 1)]);
      // Nexa requires strictly ascending keys.
      // Keys are of one type: text by its UTF-8 bytes, integers, bytes and bools by value.
      const order = <T extends bigint | number>(a: T, b: T): number => a < b ? -1 : a > b ? 1 : 0;
      entries.sort(([a], [b]) => typeof a === 'string' && typeof b === 'string' ? compareBytes(bytesOf(a), bytesOf(b))
        : typeof a === 'bigint' && typeof b === 'bigint' ? order(a, b)
        : typeof a === 'number' && typeof b === 'number' ? order(a, b)
        : typeof a === 'boolean' && typeof b === 'boolean' ? Number(a) - Number(b) : 0);
      return entries.filter(([k], i) => i === 0 || k !== entries[i - 1][0]);
    }
    case 'enum': {
      const wanted = typeof json === 'string' ? type.members.find(m => m.name === json)?.value : toBigint(json);
      const found = type.members.find(m => m.value === wanted)?.value ?? type.members[0]?.value ?? 0n;
      return type.base === 'byte' ? Number(found) : found;
    }
  }
}

/** Reads a value a program passed to the host into JSON for the Core API. */
export function toJson(type: NexaType, data: ValueData, depth = 0): unknown {
  if (depth > MAX_DEPTH) throw new Error('Nexa value is nested too deeply');
  switch (type.kind) {
    case 'int': return typeof data === 'bigint' ? (data >= BigInt(Number.MIN_SAFE_INTEGER) && data <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(data) : data.toString()) : 0;
    case 'bool': return data === true;
    case 'string': return typeof data === 'string' ? data : '';
    case 'error': return typeof data === 'string' ? data : null;
    case 'byte': case 'float': return typeof data === 'number' ? data : 0;
    case 'optional': return data !== null && typeof data === 'object' && !Array.isArray(data) && !(data instanceof Uint8Array) && 'some' in data ? toJson(type.item, (data as { some: ValueData }).some, depth + 1) : null;
    case 'array': case 'fixed': return Array.isArray(data) ? (data as readonly ValueData[]).map(item => toJson(type.item, item, depth + 1)) : [];
    case 'struct': {
      const out: Record<string, unknown> = {};
      const items = Array.isArray(data) ? (data as readonly ValueData[]) : [];
      type.fields.forEach((f, i) => { out[f.name.replace(/_$/, '')] = toJson(f.type, items[i] ?? zeroData(f.type), depth + 1); });
      return out;
    }
    case 'tuple': return Array.isArray(data) ? (data as readonly ValueData[]).map((item, i) => toJson(type.items[i], item, depth + 1)) : [];
    case 'map': {
      const out: Record<string, unknown> = {};
      for (const entry of Array.isArray(data) ? (data as readonly ValueData[]) : []) if (Array.isArray(entry)) out[String(toJson(type.key, entry[0], depth + 1))] = toJson(type.item, entry[1], depth + 1);
      return out;
    }
    case 'enum': { const member = type.members.find(m => m.value === (typeof data === 'bigint' ? data : BigInt(Number(data) || 0))); return member ? member.name : null; }
  }
}

/** A typed result for a host function: the declared type text and the value. */
export function resultValue(typeText: string, json: unknown): Value {
  return { type: typeText, value: fromJson(parseNexaType(typeText), json) };
}
