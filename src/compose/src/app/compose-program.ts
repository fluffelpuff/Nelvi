/** The bytes of a compiled Nexa program from an answer of the server; null if it is none. */
export function composeProgram(value: unknown): Uint8Array | null {
  if (typeof value !== 'string' || !value.startsWith('TlhCR')) return null; // "NXBF" in Base64
  try { return Uint8Array.from(atob(value), character => character.charCodeAt(0)); } catch { return null; }
}
