/**
 * xterm 5.5.x and addon-fit 0.10.x ship UMD/CommonJS bundles. Depending on
 * the Angular/esbuild interop wrapper, the constructor may appear as a named
 * export or below one (or more) default wrappers. Do not assume a successful
 * dynamic import implies an instantiable named export.
 *
 * Keep the search small and explicit: never use window globals or eval.
 */
export function resolveXtermConstructor<T>(namespace: unknown, exportName: 'Terminal' | 'FitAddon'): T {
  let value: unknown = namespace;
  for (let depth = 0; depth < 3; depth++) {
    if ((typeof value !== 'object' || value === null) && typeof value !== 'function') break;
    const record = value as Record<string, unknown>;
    const named = record[exportName];
    if (typeof named === 'function' && named.prototype) return named as T;
    if (typeof value === 'function' && value.prototype) return value as T;
    value = record['default'];
  }
  throw new Error(`${exportName} is not available as a constructor in the loaded xterm module`);
}
