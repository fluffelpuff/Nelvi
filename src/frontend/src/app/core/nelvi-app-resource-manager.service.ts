import { effect, Injectable } from '@angular/core';
import { sha256 } from '@noble/hashes/sha256';
import { NelviCoreApiService } from './nelvi-core-api.service';
import { NelviClientPlatformService, type NelviDesktopAppCacheKey } from './nelvi-client-platform.service';
import { NelviRuntimeService } from './nelvi-runtime.service';
import {
  NelviAppResourceContent,
  NelviAppResourceManifest,
  NelviAppResourceMetadata,
  NelviRegisteredApp
} from './nelvi.models';

// Cache only immutable NAR client resources. Window state, workers, files and
// user data remain under their existing owners; this is NOT a second app runtime.
const MAX_CACHE_BYTES = 32 * 1024 * 1024;
const MAX_TEXT_BYTES = 512 * 1024;
const MAX_BINARY_BYTES = 1024 * 1024;
const MAX_LOCALE_KEYS = 4096;
const SHA256 = /^[0-9a-f]{64}$/;

/** A staged locale is not published to the active cache until every app is ready. */
export interface NelviPreparedLocale {
  readonly appId: string;
  readonly locale: string;
  readonly translations: Readonly<Record<string, string>>;
  readonly resourceId?: string;
  readonly content?: NelviAppResourceContent;
  readonly cacheEntry: CachedApp;
}

interface CachedApp {
  readonly id: string;
  manifest?: NelviAppResourceManifest;
  manifestPromise?: Promise<NelviAppResourceManifest>;
  readonly resources: Map<string, NelviAppResourceContent>;
  readonly pending: Map<string, Promise<NelviAppResourceContent>>;
  activeLocaleResource?: string;
  localeRequestGeneration: number;
  bundleVersion?: string;
  lastUsed: number;
}

/** Browser byte verification is independent of the server-side NAR signature. */
async function verifiedContent(content: NelviAppResourceContent, expected: NelviAppResourceMetadata): Promise<void> {
  if (content.encoding !== 'utf8' && content.encoding !== 'base64') throw new Error('Invalid app-resource encoding');
  let bytes: Uint8Array;
  if (content.encoding === 'utf8') {
    bytes = new TextEncoder().encode(content.content);
    if (bytes.byteLength > MAX_TEXT_BYTES) throw new Error('App text resource too large');
  } else {
    if (content.content.length > Math.ceil(MAX_BINARY_BYTES / 3) * 4 + 4 || !/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(content.content)) {
      throw new Error('Invalid app binary resource');
    }
    const decoded = atob(content.content);
    bytes = Uint8Array.from(decoded, char => char.charCodeAt(0));
    if (bytes.byteLength > MAX_BINARY_BYTES) throw new Error('App binary resource too large');
  }
  if (bytes.byteLength !== expected.size || content.size !== expected.size) throw new Error('App resource size mismatch');
  if (content.sha256.toLowerCase() !== expected.sha256.toLowerCase()) throw new Error('App resource hash mismatch');
  // Web Crypto requires ArrayBuffer-backed bytes with newer DOM typings.
  const digest = globalThis.crypto?.subtle
    ? new Uint8Array(await crypto.subtle.digest('SHA-256', new Uint8Array(bytes)))
    : sha256(bytes);
  const hash = Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, '0')).join('');
  if (hash !== expected.sha256.toLowerCase()) throw new Error('App resource integrity check failed');
}

@Injectable({ providedIn: 'root' })
export class NelviAppResourceManagerService {
  private readonly apps = new Map<string, CachedApp>();
  private scope = '';
  private lastUse = 0;

  constructor(private readonly api: NelviCoreApiService, private readonly runtime: NelviRuntimeService, private readonly platform: NelviClientPlatformService) {
    // Reuse canonical auth/org identity. Only the native *clientside* host
    // may persist verified resources; browser and serverside remain in-memory.
    effect(() => {
      this.runtime.authenticated();
      this.runtime.user()?.id;
      this.runtime.organization()?.id;
      this.synchronizeIdentity();
    });
  }

  /** Called from the existing AppRuntime's catalog update, not a parallel catalog fetch. */
  reconcileCatalog(apps: readonly NelviRegisteredApp[]): void {
    this.synchronizeIdentity();
    const versions = new Map(apps.filter(app => app.sourceKind === 'nar').map(app => [app.id, app.bundleVersion || '']));
    for (const [appId, entry] of this.apps) {
      const currentVersion = versions.get(appId);
      if (currentVersion === undefined || (entry.bundleVersion !== undefined && currentVersion && entry.bundleVersion !== currentVersion)) {
        this.apps.delete(appId);
      } else if (currentVersion) {
        entry.bundleVersion = currentVersion;
      }
    }
  }

  /** After login/catalog update: synchronize authorized programs and assets.
   * Never start a second catalog/permission path or block the Workspace UI.
   * A later revision is obtained through the same manifest and digest checks. */
  async synchronizeClientResources(apps: readonly NelviRegisteredApp[]): Promise<void> {
    if (!this.platform.desktopAppCache()) return;
    this.synchronizeIdentity();
    const expectedScope = this.scope;
    if (!expectedScope) return;
    for (const app of apps) {
      if (this.scope !== expectedScope || !this.runtime.authenticated()) return;
      if (app.sourceKind !== 'nar') continue;
      try {
        const manifest = await this.manifest(app.id);
        if (this.scope !== expectedScope) return;
        for (const resource of manifest.resources) {
          if (this.scope !== expectedScope) return;
          // Only browser-accessible resources supplied by the authorized Core.
          // Programs, locales and their small dependent assets share the path.
          await this.resource(app.id, resource.id);
        }
      } catch { /* One unavailable app cannot block other app synchronization. */ }
    }
  }

  /** Registry/installation/permission events already travel through AppRuntime. */
  invalidateAll(): void { this.apps.clear(); }
  invalidateApp(appId: string): void { this.apps.delete(appId); }

  async manifest(appId: string): Promise<NelviAppResourceManifest> {
    const entry = this.entry(appId);
    if (entry.manifest) return entry.manifest;
    if (!entry.manifestPromise) {
      const pending = (async () => {
        const raw = await this.api.appResourceManifest(appId);
        this.assertCurrent(entry);
        const normalized = this.validateManifest(raw, appId);
        if (entry.bundleVersion && normalized.bundleVersion && entry.bundleVersion !== normalized.bundleVersion) {
          throw new Error('App resource version differs from catalog');
        }
        entry.bundleVersion ||= normalized.bundleVersion;
        entry.manifest = normalized;
        return normalized;
      })();
      entry.manifestPromise = pending;
      void pending.finally(() => { if (entry.manifestPromise === pending) entry.manifestPromise = undefined; }).catch(() => undefined);
    }
    return entry.manifestPromise;
  }

  async resource(appId: string, resourceId: string): Promise<NelviAppResourceContent> {
    const entry = this.entry(appId);
    const manifest = await this.manifest(appId);
    this.assertCurrent(entry);
    const info = manifest.resources.find(item => item.id === resourceId);
    if (!info) throw new Error('App resource not declared in authorized manifest');
    // A locale request selects exactly one language resource for this app.
    if (info.type === 'locale' && entry.activeLocaleResource !== resourceId) {
      entry.activeLocaleResource = resourceId;
      for (const [key, value] of entry.resources) if (value.type === 'locale' && key !== resourceId) entry.resources.delete(key);
    }
    const cached = entry.resources.get(resourceId);
    if (cached) return cached;
    const ongoing = entry.pending.get(resourceId);
    if (ongoing) return ongoing;
    const safe = await this.fetchVerified(entry, manifest, info);
    this.assertCurrent(entry);
    if (info.type !== 'locale' || entry.activeLocaleResource === resourceId) {
      entry.resources.set(resourceId, safe);
      this.trimCache(entry.id);
    }
    return safe;
  }

  /** The verified bytes of a binary resource, such as a compiled Nexa program. */
  async bytes(appId: string, resourceId: string): Promise<Uint8Array> {
    const resource = await this.resource(appId, resourceId);
    if (resource.encoding !== 'base64') throw new Error('App resource is not binary');
    return Uint8Array.from(atob(resource.content), char => char.charCodeAt(0));
  }

  async text(appId: string, resourceId: string): Promise<string> {
    const resource = await this.resource(appId, resourceId);
    if (resource.encoding !== 'utf8') throw new Error('App resource is not text');
    return resource.content;
  }

  /** Download one effective dictionary into a temporary staging set, without
   * replacing the previous language. The existing RPC and SHA256 verification
   * are reused; a failed multi-app transition leaves the active cache intact. */
  async prepareLocale(appId: string, requestedLocale: string): Promise<NelviPreparedLocale> {
    const entry = this.entry(appId);
    const manifest = await this.manifest(appId);
    this.assertCurrent(entry);
    const locales = Object.entries(manifest.localeResources);
    const match = (value: string) => locales.find(([key]) => key.toLowerCase() === value.trim().toLowerCase());
    const selected = match(requestedLocale) || match(manifest.defaultLocale);
    if (!selected) return { appId, locale: '', translations: Object.freeze({}), cacheEntry: entry };
    const [locale, resourceId] = selected;
    const info = manifest.resources.find(item => item.id === resourceId && item.type === 'locale');
    if (!info) throw new Error('Invalid locale manifest');
    const cached = entry.resources.get(resourceId);
    const payload = cached || await this.fetchVerified(entry, manifest, info);
    if (payload.encoding !== 'utf8' || payload.type !== 'locale') throw new Error('Invalid app locale resource');
    let parsed: unknown;
    try { parsed = JSON.parse(payload.content); } catch { throw new Error('Invalid app locale JSON'); }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('Invalid app locale dictionary');
    const values = Object.entries(parsed as Record<string, unknown>);
    if (values.length > MAX_LOCALE_KEYS || values.some(([key, value]) => !key || typeof value !== 'string')) {
      throw new Error('Invalid app locale entries');
    }
    this.assertCurrent(entry);
    return { appId, locale, resourceId, content: payload,
      translations: Object.freeze(Object.fromEntries(values) as Record<string,string>), cacheEntry: entry };
  }

  /** Synchronous all-or-nothing publication of the already verified locale set. */
  commitPreparedLocales(prepared: readonly NelviPreparedLocale[]): void {
    this.ensureAuthenticated();
    for (const item of prepared) this.assertCurrent(item.cacheEntry);
    for (const item of prepared) {
      const entry = item.cacheEntry;
      entry.localeRequestGeneration++;
      for (const [key, value] of entry.resources) if (value.type === 'locale') entry.resources.delete(key);
      entry.activeLocaleResource = item.resourceId;
      if (item.resourceId && item.content) entry.resources.set(item.resourceId, item.content);
    }
    if (prepared.length) this.trimCache(prepared[prepared.length - 1].appId);
  }

  /** Normal app startup reuses the same validation path; only one locale is retained. */
  async locale(appId: string, requestedLocale: string): Promise<{locale:string;translations:Readonly<Record<string,string>>}> {
    const entry=this.entry(appId);
    const generation=++entry.localeRequestGeneration;
    const prepared = await this.prepareLocale(appId, requestedLocale);
    if(entry.localeRequestGeneration===generation)this.commitPreparedLocales([prepared]);
    return { locale: prepared.locale, translations: prepared.translations };
  }

  private async fetchVerified(entry: CachedApp, manifest: NelviAppResourceManifest, info: NelviAppResourceMetadata): Promise<NelviAppResourceContent> {
    const existing = entry.pending.get(info.id);
    if (existing) return existing;
    const pending = (async () => {
      const disk = this.platform.desktopAppCache();
      const scope = this.scope;
      const key: NelviDesktopAppCacheKey = {
        scope, appId: manifest.appId, bundleVersion: manifest.bundleVersion, resourceId: info.id
      };
      if (disk?.readAppResourceCache) {
        let stored: unknown = null;
        try { stored = await disk.readAppResourceCache(key); } catch { /* cache is best effort */ }
        this.assertCurrent(entry);
        if (stored && typeof stored === 'object') {
          const candidate = stored as NelviAppResourceContent;
          if (candidate.appId === manifest.appId && candidate.version === manifest.version &&
              candidate.bundleVersion === manifest.bundleVersion && candidate.resourceId === info.id &&
              candidate.type === info.type && candidate.mediaType === info.mediaType &&
              typeof candidate.content === 'string') {
            try {
              await verifiedContent(candidate, info);
              this.assertCurrent(entry);
              return Object.freeze({ ...candidate });
            } catch { /* stale/tampered resource: fetch and revalidate online */ }
          }
        }
      }
      const result = await this.api.appResourceGet(entry.id, info.id);
      this.assertCurrent(entry);
      if (!result || result.appId !== manifest.appId || result.version !== manifest.version ||
          result.bundleVersion !== manifest.bundleVersion || result.resourceId !== info.id ||
          result.type !== info.type || result.mediaType !== info.mediaType || typeof result.content !== 'string') {
        throw new Error('App resource does not match manifest');
      }
      await verifiedContent(result, info);
      this.assertCurrent(entry);
      if (disk?.writeAppResourceCache && scope === this.scope) {
        // Disk is an optimization, not a prerequisite for successful app loading.
        void disk.writeAppResourceCache(key, result).catch(() => undefined);
      }
      return Object.freeze({ ...result });
    })();
    entry.pending.set(info.id, pending);
    void pending.finally(() => { if (entry.pending.get(info.id) === pending) entry.pending.delete(info.id); }).catch(() => undefined);
    return pending;
  }

  private entry(appId: string): CachedApp {
    this.ensureAuthenticated();
    if (!appId || appId.length > 256) throw new Error('Invalid app identifier');
    let entry = this.apps.get(appId);
    if (!entry) {
      entry = { id: appId, resources: new Map(), pending: new Map(), lastUsed: 0, localeRequestGeneration: 0 };
      this.apps.set(appId, entry);
    }
    entry.lastUsed = ++this.lastUse;
    return entry;
  }

  private synchronizeIdentity(): void {
    const userId = this.runtime.authenticated() ? this.runtime.user()?.id || '' : '';
    const orgId = this.runtime.authenticated() ? this.runtime.organization()?.id || '' : '';
    const current = userId ? JSON.stringify([userId, orgId]) : '';
    if (this.scope !== current) {
      this.invalidateAll();
      this.scope = current;
    }
  }

  private ensureAuthenticated(): void {
    this.synchronizeIdentity();
    if (!this.scope) throw new Error('Workspace app resources require an authenticated user');
  }

  private assertCurrent(entry: CachedApp): void {
    this.ensureAuthenticated();
    if (this.apps.get(entry.id) !== entry) throw new Error('App resources invalidated during request');
  }

  private validateManifest(raw: NelviAppResourceManifest, appId: string): NelviAppResourceManifest {
    if (!raw || raw.appId !== appId || typeof raw.version !== 'string' || !raw.version || typeof raw.bundleVersion !== 'string' ||
        !Array.isArray(raw.resources) || raw.resources.length > 4096 || typeof raw.localeResources !== 'object' || !raw.localeResources ||
        Array.isArray(raw.localeResources) || typeof raw.defaultLocale !== 'string') throw new Error('Invalid app resource manifest');
    const ids = new Set<string>();
    const resources = raw.resources.map(item => {
      if (!item || typeof item.id !== 'string' || !item.id || ids.has(item.id) || typeof item.type !== 'string' ||
          typeof item.mediaType !== 'string' || typeof item.sha256 !== 'string' || !SHA256.test(item.sha256.toLowerCase()) ||
          !Number.isSafeInteger(item.size) || item.size < 0 ||
          item.size > (['locale','svg'].includes(item.type) ? MAX_TEXT_BYTES : MAX_BINARY_BYTES)) throw new Error('Invalid app resource metadata');
      ids.add(item.id);
      return Object.freeze({ ...item });
    });
    const byId = new Map(resources.map(item => [item.id, item]));
    const localeResources: Record<string, string> = Object.create(null);
    if (Object.keys(raw.localeResources).length > 1024) throw new Error('Too many app locales');
    for (const [locale, resourceId] of Object.entries(raw.localeResources)) {
      if (!/^[a-zA-Z]{2,8}(?:-[a-zA-Z0-9]{1,8})*$/.test(locale) || typeof resourceId !== 'string' || byId.get(resourceId)?.type !== 'locale') {
        throw new Error('Invalid app locale resource declaration');
      }
      localeResources[locale] = resourceId;
    }
    return Object.freeze({ appId: raw.appId, version: raw.version, bundleVersion: raw.bundleVersion,
      resources: Object.freeze(resources), localeResources: Object.freeze(localeResources), defaultLocale: raw.defaultLocale });
  }

  private trimCache(protectedId: string): void {
    const bytes = () => Array.from(this.apps.values()).reduce((sum, entry) => sum +
      Array.from(entry.resources.values()).reduce((part, item) => part + item.size, 0), 0);
    if (bytes() <= MAX_CACHE_BYTES) return;
    // Evict only inactive app resources; retain pending operations and the app
    // that just loaded. No special-case per-app, per-window or per-language cache.
    const candidates = Array.from(this.apps.values()).filter(entry => entry.id !== protectedId && !entry.pending.size)
      .sort((a, b) => a.lastUsed - b.lastUsed);
    for (const entry of candidates) {
      this.apps.delete(entry.id);
      if (bytes() <= MAX_CACHE_BYTES) break;
    }
  }
}
