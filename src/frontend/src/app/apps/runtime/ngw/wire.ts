/** Native Graphics v1: shared little-endian wire primitives. */
export const HEADER = 32;
export const NGS_MAX = 32 * 1024 * 1024;
export const NMS_MAX = 8192;
export const GRAPHICS_BUDGET = 128 * 1024 * 1024;
export class WireError extends Error { constructor() { super('NGW_MALFORMED'); } }
export function requireWire(value: unknown): asserts value { if (!value) throw new WireError(); }
export class Reader {
  private at = 0;
  private readonly view: DataView;
  constructor(readonly bytes: Uint8Array) { this.view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength); }
  get remaining() { return this.bytes.length - this.at; }
  private take(n: number) { requireWire(Number.isSafeInteger(n) && n >= 0 && n <= this.remaining); const p = this.at; this.at += n; return p; }
  u8() { return this.view.getUint8(this.take(1)); }
  u16() { return this.view.getUint16(this.take(2), true); }
  u32() { return this.view.getUint32(this.take(4), true); }
  i32() { return this.view.getInt32(this.take(4), true); }
  u64() { return this.view.getBigUint64(this.take(8), true); }
  raw(n: number) { const p = this.take(n); return this.bytes.subarray(p, p+n); }
  blob(max: number) { const n = this.u32(); requireWire(n <= max); return this.raw(n); }
  str(max = 1024) { const n = this.u16(); requireWire(n <= max); const b = this.raw(n); requireWire(!b.includes(0)); try { return new TextDecoder('utf-8', {fatal:true, ignoreBOM:true}).decode(b); } catch { throw new WireError(); } }
  end() { requireWire(this.remaining === 0); }
}
export interface Envelope { type: number; epoch: bigint; sequence: bigint; payload: Uint8Array; }
export function envelope(bytes: Uint8Array, protocol: 'NGS1'|'NMS1', headerOnly = false): Envelope & {length: number} {
  requireWire(bytes.length >= HEADER);
  const r = new Reader(bytes.subarray(0, HEADER));
  requireWire(String.fromCharCode(...r.raw(4)) === protocol && r.u16() === 1);
  const type = r.u16(); requireWire(r.u32() === 0);
  const length = r.u32(), epoch = r.u64(), sequence = r.u64();
  requireWire(length <= (protocol === 'NGS1' ? NGS_MAX : NMS_MAX) && (headerOnly || length === bytes.length-HEADER));
  requireWire((type >= 1 && type <= 5) || (type >= 16 && type <= (protocol === 'NGS1' ? 38 : 27)));
  requireWire(type === 1 ? epoch === 0n && sequence === 0n && (length === 8 || (protocol === "NGS1" && length === 20)) : epoch !== 0n && sequence !== 0n);
  requireWire(type !== 2 || (sequence === 1n && length === 8));
  requireWire((type !== 4 && type !== 5) || length === 8);
  return {type, epoch, sequence, length, payload:bytes.subarray(HEADER)};
}
export function message(protocol: 'NGS1'|'NMS1', type: number, epoch: bigint, seq: bigint, payload: Uint8Array): Uint8Array {
  requireWire(payload.length <= (protocol === 'NGS1' ? 65536-HEADER : NMS_MAX));
  const b = new Uint8Array(HEADER+payload.length), d = new DataView(b.buffer);
  for (let i=0;i<4;i++) b[i]=protocol.charCodeAt(i);
  d.setUint16(4,1,true); d.setUint16(6,type,true); d.setUint32(12,payload.length,true); d.setBigUint64(16,epoch,true); d.setBigUint64(24,seq,true); b.set(payload,HEADER);
  envelope(b,protocol); return b;
}
export function fields(ids: readonly bigint[]): Uint8Array { const b=new Uint8Array(ids.length*8), d=new DataView(b.buffer); ids.forEach((v,i)=>d.setBigUint64(i*8,v,true)); return b; }
export function hello(protocol: 'NGS1'|'NMS1', capabilities: number, viewport?:Uint8Array) { const b=new Uint8Array(viewport?20:8),d=new DataView(b.buffer); d.setUint16(0,1,true);d.setUint16(2,1,true);d.setUint32(4,capabilities,true);if(viewport){requireWire(protocol==="NGS1"&&viewport.length===12);b.set(viewport,8);}return message(protocol,1,0n,0n,b); }
/** Accounting for allocations owned by this receiver, not an app/container quota. */
export class PixelBudget {
  private used=0;
  get bytes() { return this.used; }
  constructor(readonly limit=GRAPHICS_BUDGET) { requireWire(Number.isSafeInteger(limit)&&limit>0&&limit<=GRAPHICS_BUDGET); }
  reserve(n:number) { requireWire(Number.isSafeInteger(n)&&n>=0&&n<=this.limit-this.used); this.used+=n; let live=true; return ()=>{ if(live){live=false;this.used-=n;} }; }
}
