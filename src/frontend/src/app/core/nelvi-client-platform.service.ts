import { Injectable, signal } from '@angular/core';
import { NELVI_UI_VERSION } from '../nelvi-version';
import { NELVI_BUILD_SERVER_URL } from '../nelvi-build-config';
import { NelviLocaleService } from './nelvi-locale.service';

const WEB_SESSION_KEY = 'nelvi.session';
/** Upper bound for small control-plane HTTP calls (session cookie, OAuth binding). */
export const CONTROL_FETCH_TIMEOUT_MS = 15_000;
const CLIENT_INSTANCE_KEY = 'nelvi.client.instanceId';

export type NelviClientKind = 'web' | 'desktop';

export interface NelviClientHelloInfo {
  name: string;
  version: string;
  platform: string;
  kind: NelviClientKind;
  installationId?: string;
  clientInstanceId: string;
}

/**
 * Versioned host contract for a future native desktop shell.
 *
 * The Angular app deliberately does not depend on Electron/Tauri APIs. A native
 * shell may expose this bridge before Angular boots and implement the credential
 * methods with the operating system credential vault/keychain.
 */
export interface NelviDesktopAppCacheKey {
  scope: string;
  appId: string;
  bundleVersion: string;
  resourceId: string;
}

export interface NelviDesktopBridgeV1 {
  version: 1;
  serverUrl: string;
  websocketUrl: string;
  installationId?: string;
  platform?: string;
  readSessionToken(): Promise<string | null>;
  writeSessionToken(token: string): Promise<void>;
  clearSessionToken(): Promise<void>;
  // Present exclusively in the build-locked native clientside mode.
  readAppResourceCache?(key: NelviDesktopAppCacheKey): Promise<unknown>;
  writeAppResourceCache?(key: NelviDesktopAppCacheKey, value: unknown): Promise<boolean>;
}

declare global {
  interface Window {
    __NELVI_DESKTOP_BRIDGE__?: NelviDesktopBridgeV1;
  }
}

@Injectable({ providedIn: 'root' })
export class NelviClientPlatformService {
  readonly kind = signal<NelviClientKind>('web');

  constructor(private readonly locale: NelviLocaleService) {
    this.kind.set(this.bridge() ? 'desktop' : 'web');
  }

  async readSessionToken(): Promise<string> {
    const bridge = this.bridge();
    if (bridge) return String((await bridge.readSessionToken()) || '').trim();
    // Old browser credentials are deliberately not migrated into JavaScript.
    localStorage.removeItem(WEB_SESSION_KEY);
    return '';
  }

  async writeSessionToken(token: string): Promise<void> {
    token = String(token || '').trim();
    const bridge = this.bridge();
    if (bridge) {
      await bridge.writeSessionToken(token);
      return;
    }
    throw new Error('Browser sessions must be established through the HttpOnly cookie exchange');
  }

  async establishWebSession(ticket: string): Promise<void> {
    if (this.bridge() || !/^[a-f0-9]{64}$/.test(ticket)) throw new Error('Invalid browser session ticket');
    // The one-time ticket from auth.login is exchanged for the HttpOnly
    // session cookie; JavaScript never holds the browser session token.
    // A bounded wait keeps a stalled proxy from hanging the login forever.
    const response = await fetch(this.serverHttpUrl('/_nelvi/auth/web-session'), {
      method: 'POST', credentials: 'same-origin', cache: 'no-store',
      headers: {'Content-Type': 'application/json'}, body: JSON.stringify({ticket}),
      signal: AbortSignal.timeout(CONTROL_FETCH_TIMEOUT_MS)
    });
    if (!response.ok) throw new Error(`Browser session exchange failed (${response.status})`);
  }

  async clearSessionToken(): Promise<void> {
    const bridge = this.bridge();
    if (bridge) {
      await bridge.clearSessionToken();
      return;
    }
    localStorage.removeItem(WEB_SESSION_KEY);
    try { await fetch(this.serverHttpUrl('/_nelvi/auth/web-session'), {method:'DELETE', credentials:'same-origin', cache:'no-store', signal: AbortSignal.timeout(CONTROL_FETCH_TIMEOUT_MS)}); } catch { /* server-side revocation remains authoritative */ }
  }

  websocketUrl(): string {
    const bridge = this.bridge();
    if (bridge) return this.validateWebSocketUrl(bridge.websocketUrl);
    if (NELVI_BUILD_SERVER_URL) {
      const url = new URL('/ws', NELVI_BUILD_SERVER_URL);
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
      return url.toString();
    }
    const url = new URL('ws', document.baseURI);
    url.protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    return url.toString();
  }

  serverHttpUrl(path: string): string {
    const bridge = this.bridge();
    const raw = String(path || '').trim();
    if (bridge) {
      const configured = new URL(bridge.serverUrl);
      const target = new URL(raw || '/', configured.origin);
      if (target.origin !== configured.origin) throw new Error(this.locale.t('platform.desktopResourceOrigin'));
      // Both native build modes use the same trusted custom origin and proxy.
      if (window.location.origin === configured.origin) return target.toString();
      return `nelvi://app${target.pathname}${target.search}`;
    }
    const url = new URL(this.websocketUrl());
    url.protocol = url.protocol === 'wss:' ? 'https:' : 'http:';
    url.username = '';
    url.password = '';
    const target = new URL(raw || '/', url.origin);
    if (target.origin !== url.origin) throw new Error(this.locale.t('platform.serverResourceOrigin'));
    return target.toString();
  }

  /** No mode switch is exposed to a user: native cache support is built in. */
  desktopAppCache(): Pick<NelviDesktopBridgeV1, 'readAppResourceCache' | 'writeAppResourceCache'> | null {
    const bridge = this.bridge();
    return bridge?.readAppResourceCache && bridge?.writeAppResourceCache ? bridge : null;
  }

  fileDataPlaneUrl(path: string): string {
    const raw = String(path || '').trim();
    const parsed = new URL(raw || '/', 'http://nelvi.invalid');
    if (!parsed.pathname.startsWith('/_nelvi/files/')) throw new Error(this.locale.t('platform.fileServiceUrlInvalid'));
    if (parsed.origin !== 'http://nelvi.invalid' || parsed.username || parsed.password || parsed.hash) throw new Error(this.locale.t('platform.fileTicketRelative'));
    return this.serverHttpUrl(`${parsed.pathname}${parsed.search}`);
  }

  clientInfo(): NelviClientHelloInfo {
    const bridge = this.bridge();
    if (bridge) {
      return {
        name: 'nelvi-desktop',
        version: NELVI_UI_VERSION,
        kind: 'desktop',
        platform: String(bridge.platform || navigator.userAgent || 'desktop').slice(0, 512),
        installationId: this.normalizeInstallationId(bridge.installationId),
        clientInstanceId: this.clientInstanceId()
      };
    }
    return {
      name: 'nelvi-web',
      version: NELVI_UI_VERSION,
      kind: 'web',
      platform: String(navigator.userAgent || 'browser').slice(0, 512),
      clientInstanceId: this.clientInstanceId()
    };
  }

  /**
   * Stable for one browser tab / desktop renderer across reconnects and reloads,
   * but distinct from installationId. RC7 leases will fence ownership with it.
   */
  clientInstanceId(): string {
    const existing = String(sessionStorage.getItem(CLIENT_INSTANCE_KEY) || '').trim();
    if (existing) return existing.slice(0, 160);
    const generated = typeof crypto?.randomUUID === 'function'
      ? `client-${crypto.randomUUID()}`
      : `client-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 14)}`;
    sessionStorage.setItem(CLIENT_INSTANCE_KEY, generated);
    return generated;
  }

  private bridge(): NelviDesktopBridgeV1 | null {
    const bridge = window.__NELVI_DESKTOP_BRIDGE__;
    if (!bridge) {
      if (window.location.protocol !== 'http:' && window.location.protocol !== 'https:') {
        throw new Error(this.locale.t('platform.desktopBridgeMissing'));
      }
      return null;
    }
    if (bridge.version !== 1 || typeof bridge.serverUrl !== 'string' || !bridge.serverUrl.trim() || typeof bridge.websocketUrl !== 'string' || !bridge.websocketUrl.trim()) {
      throw new Error(this.locale.t('platform.desktopBridgeInvalid'));
    }
    if (typeof bridge.readSessionToken !== 'function' || typeof bridge.writeSessionToken !== 'function' || typeof bridge.clearSessionToken !== 'function') {
      throw new Error(this.locale.t('platform.desktopBridgeCredentials'));
    }
    return bridge;
  }

  private validateWebSocketUrl(value: string): string {
    const url = new URL(String(value || '').trim());
    if (url.protocol !== 'ws:' && url.protocol !== 'wss:') throw new Error(this.locale.t('platform.desktopBridgeWsInvalid'));
    if (url.username || url.password || url.hash) throw new Error(this.locale.t('platform.serverAddressCredentials'));
    return url.toString();
  }

  private normalizeInstallationId(value: string | undefined): string | undefined {
    const normalized = String(value || '').trim();
    if (!normalized) return undefined;
    return normalized.slice(0, 160);
  }
}
