/** A random token also works on LAN HTTP origins where crypto.randomUUID is unavailable. */
export function createUniqueUploadToken(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
}

/** Returns a unique file path in the same (already-existing) parent directory.
 *  A filename's original extension is retained for NAR package inspection.
 *  No new directory needs to be created by the File Service.
 */
export function uniqueFileUploadPath(path: string, nonce: string): string {
  const cleanNonce = nonce.replace(/[^a-zA-Z0-9-]/g, '');
  if (!cleanNonce) throw new Error('Missing upload identifier');
  const separator = path.lastIndexOf('/');
  const basename = path.slice(separator + 1);
  if (!basename) throw new Error('Missing upload filename');
  return `${path.slice(0, separator + 1)}${cleanNonce}-${basename}`;
}
