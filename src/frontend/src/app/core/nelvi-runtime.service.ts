import { NELVI_COMPILED_DISTRIBUTION } from '../nelvi-distribution-config';
import { NELVI_UI_VERSION, NELVI_RELEASE_TYPE } from '../nelvi-version';
import { NELVI_BUILD_MODE } from '../nelvi-release-build';
import { matchesWorkspaceBuild } from '../release-implementation';
import { Injectable, signal } from '@angular/core';
import { NelviBootstrapPayload, NelviBranding, NelviOrganization, NelviOrganizationContext, NelviProtocolWelcome, NelviUser, NelviUserSettings } from './nelvi.models';
import { NelviThemeService } from './nelvi-theme.service';
import { NelviProtocolError, NelviWebSocketService } from './nelvi-websocket.service';
import { NelviClientPlatformService } from './nelvi-client-platform.service';
import { NelviCoreApiService } from './nelvi-core-api.service';
import { NelviWindowManagerService } from '../shell/window-manager/nelvi-window-manager.service';
import { NelviWorkspaceAttachment, NelviWorkspaceRestoreOption } from './nelvi-workspace.models';
import { NelviRecoveryStateService } from './nelvi-recovery-state.service';
import { NelviUnsavedChangesService } from './nelvi-unsaved-changes.service';
import { NelviDestructiveActionService } from './nelvi-destructive-action.service';
import { NelviUpdateOrchestratorService } from './nelvi-update-orchestrator.service';
import { NelviLocaleService } from './nelvi-locale.service';
import { NelviNexaVmService } from '../apps/nexa/nelvi-nexa-vm.service';

@Injectable({ providedIn: 'root' })
export class NelviRuntimeService {
  readonly ready = signal(false);
  readonly authenticated = signal(false);
  readonly setupRequired = signal(false);
  readonly user = signal<NelviUser | null>(null);
  readonly bootstrap = signal<NelviBootstrapPayload | null>(null);
  readonly branding = signal<NelviBranding>({ productName: 'System', organizationName: '', organizationLogoUrl: '', accentColor: '#6673ee', logoUrl: '', iconUrl: '', defaultTheme: 'system', defaultBackgroundColor: '#3157c8', defaultWallpaperId: 'silk' });
  readonly permissions = signal<readonly string[]>([]);
  readonly organization = signal<NelviOrganization | null>(null);
  readonly organizations = signal<readonly NelviOrganization[]>([]);
  readonly oauthLoginProviders = signal<readonly { id:string; name:string }[]>([]);
  readonly workspaceDomain = signal<{configured:boolean;accessKind?:string;hostname?:string;accessMode?:string;showOrganizationSelector?:boolean;branding?:{organizationName?:string;organizationLogoUrl?:string;accentColor?:string;defaultBackgroundColor?:string}} | null>(null);
  private domainSelectionResolved = false;
  readonly organizationSelectionRequired = signal(false);
  readonly error = signal('');
  readonly resuming = signal(false);
  readonly startupMessage = signal('');
  readonly transitionMessage = signal('');
  readonly bootTransitionLoading = signal(false);
  readonly workspacePresentationReady = signal(false);
  readonly workspaceRestoreOptions = signal<readonly NelviWorkspaceRestoreOption[]>([]);
  readonly workspaceRestoreSelectionRequired = signal(false);
  readonly minimumLoadingMs = signal(1500);
  private started = false;
  private initializing = false;
  private reconnecting = false;
  private sessionToken = '';
  private refreshTimer: number | null = null;

  constructor(
    readonly websocket: NelviWebSocketService,
    private readonly theme: NelviThemeService,
    private readonly platform: NelviClientPlatformService,
    private readonly core: NelviCoreApiService,
    private readonly windows: NelviWindowManagerService,
    private readonly recovery: NelviRecoveryStateService,
    private readonly unsaved: NelviUnsavedChangesService,
    private readonly destructive: NelviDestructiveActionService,
    private readonly updates: NelviUpdateOrchestratorService,
    private readonly nexaVm: NelviNexaVmService,
    readonly locale: NelviLocaleService
  ) {
    this.theme.apply('system');
    this.loadDistributionBranding();
    this.locale.apply('en-US');
    this.startupMessage.set(this.locale.t('runtime.distribution'));
    this.websocket.onWelcome(welcome => {
      if (!this.started || this.initializing || this.reconnecting) return;
      void this.applyReconnectedWelcome(welcome);
    });
    this.websocket.on('protocol.replay.gap', () => {
      if (this.authenticated()) void this.refresh().catch(() => undefined);
    });
    this.websocket.on('nelvi.organization.branding.updated', data => {
      const organizationId = data && typeof data === 'object' ? String((data as Record<string,unknown>)['organizationId'] || '') : '';
      if (this.authenticated() && organizationId && organizationId === this.organization()?.id) void this.refresh().catch(() => undefined);
    });
  }

  async start(): Promise<void> {
    const loadingStartedAt = performance.now();
    this.workspacePresentationReady.set(false);
    this.started = true;
    this.domainSelectionResolved = false;
    this.workspaceDomain.set(null);
    this.initializing = true;
    this.ready.set(false);
    this.error.set('');
    this.startupMessage.set(this.locale.t('runtime.distribution'));
    try {
      this.loadDistributionBranding();
      this.startupMessage.set(this.locale.t('runtime.sessionCheck'));
      const token = await this.platform.readSessionToken();
      this.sessionToken = token;
      this.websocket.setSessionToken(token);
      this.startupMessage.set(this.locale.t('runtime.connecting'));
      // Establish an HttpOnly, same-origin browser binding before WS login.
      // OAuth app tickets can then be redeemed only by this same browser.
      // Do not block legacy local login if this optional endpoint is absent.
      if (globalThis.location?.protocol !== 'http:') { try { await this.core.initializeOAuthBrowserBinding(); } catch {} }
      const welcome = await this.websocket.connect();
      if (welcome.session.authenticated && this.platform.kind() === 'web') this.sessionToken = 'browser-cookie';
      if (!await this.updates.ensureCompatibleBeforeDesktop(welcome.server.version)) return;
      this.requireWorkspaceBuild(welcome);
      await this.loadWorkspaceDomainInfo();
      try {
        const providers = await this.websocket.request<{ providers: { id:string; name:string }[] }>('auth.oauth2.providers', {});
        this.oauthLoginProviders.set(Array.isArray(providers.providers) ? providers.providers : []);
      } catch { this.oauthLoginProviders.set([]); }
      // The callback fragment contains only a one-use 90-second exchange grant,
      // never the IdP access token or a Nelvi session token. Strip it immediately.
      const fragment = window.location.hash.startsWith('#nelvi_oidc_grant=') ? window.location.hash.substring(1) : '';
      if (fragment) {
        window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search);
        const grant = new URLSearchParams(fragment).get('nelvi_oidc_grant') || '';
        if (!grant) throw new Error('OIDC-Anmeldebestätigung fehlt');
        const result = await this.websocket.request<{token?:string;webSessionTicket?:string; user:NelviUser; session?:{expiresAt?:string}; organization?:NelviOrganizationContext}>('auth.oidc.exchange', {grant});
        try { await this.persistSessionCredential(result); }
        catch (error) { try { await this.websocket.request('auth.logout'); } catch {} throw error; }
        this.setupRequired.set(false);
        this.applyOrganizationContext(result.organization);
        if (!this.organizationSelectionRequired()) { const attached = await this.ensureWorkspaceAttached(); if (attached) await this.loadBootstrap(); }
        this.scheduleSessionRefresh(result.session?.expiresAt);
        return;
      }
      if (window.location.hash.startsWith('#nelvi_oauth_connected=')) {
        window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search);
      }
      if (welcome.session.authenticated) {
        this.startupMessage.set(this.locale.t('runtime.workspaceLoading'));
        this.setupRequired.set(false);
        if (await this.ensureOrganizationSelected()) { const attached = await this.ensureWorkspaceAttached(); if (attached) await this.loadBootstrap(); }
        this.scheduleSessionRefresh(welcome.session.expiresAt);
      } else if (this.sessionToken) {
        await this.clearLocalSession();
        this.startupMessage.set(this.locale.t('runtime.loginPreparing'));
        await this.loadSetupStatus();
      } else {
        this.startupMessage.set(this.locale.t('runtime.loginPreparing'));
        await this.loadSetupStatus();
      }
    } catch (error) {
      this.error.set(this.message(error));
    } finally {
      await this.waitForMinimumLoading(loadingStartedAt);
      this.initializing = false;
      this.startupMessage.set(this.locale.t('runtime.ready'));
      // A restore choice (or a failed attach) must never display the desktop
      // without an owned lease and a completed bootstrap.
      if (this.authenticated() && this.websocket.workspaceLease() && !this.workspaceRestoreSelectionRequired() && !this.error()) {
        this.workspacePresentationReady.set(true);
      }
      this.ready.set(true);
    }
  }

  stop(): void {
    this.started = false;
    this.clearRefreshTimer();
    this.websocket.disconnect();
  }

  async login(username: string, password: string): Promise<void> {
    const loadingStartedAt = performance.now();
    this.error.set('');
    this.workspacePresentationReady.set(false);
    this.bootTransitionLoading.set(true);
    this.startupMessage.set(this.locale.t('runtime.loginChecking'));
    try {
      const loginWelcome = await this.websocket.connect();
      if (!await this.updates.ensureCompatibleBeforeDesktop(loginWelcome.server.version)) return;
      const result = await this.websocket.request<{ token?: string; webSessionTicket?:string; user: NelviUser; session?: { expiresAt?: string }; organization?: NelviOrganizationContext }>('auth.login', { username, password });
      try {
        await this.persistSessionCredential(result);
      } catch (error) {
        try { await this.websocket.request('auth.logout'); } catch { /* best effort */ }
        throw error;
      }
      this.applyOrganizationContext(result.organization);
      if (!this.organizationSelectionRequired()) { const attached = await this.ensureWorkspaceAttached(); if (attached) await this.loadBootstrap(); }
      this.setupRequired.set(false);
      this.scheduleSessionRefresh(result.session?.expiresAt);
      await this.waitForMinimumLoading(loadingStartedAt);
      if (this.authenticated()) this.workspacePresentationReady.set(true);
    } finally {
      this.bootTransitionLoading.set(false);
    }
  }

  readonly setupOrganizationRequired = signal(false);
  readonly setupTokenRequired = signal(false);

  async completeSetup(username: string, displayName: string, password: string, organizationName = '', setupToken = ''): Promise<void> {
    const loadingStartedAt = performance.now();
    this.error.set('');
    this.workspacePresentationReady.set(false);
    this.bootTransitionLoading.set(true);
    this.startupMessage.set(this.locale.t('runtime.installing'));
    try {
      const setupWelcome = await this.websocket.connect();
      if (!await this.updates.ensureCompatibleBeforeDesktop(setupWelcome.server.version)) return;
      const result = await this.websocket.request<{ token?: string; webSessionTicket?:string; user: NelviUser; session?: { expiresAt?: string }; organization?: NelviOrganizationContext }>('system.setup.complete', {
        username,
        displayName,
        password,
        organizationName,
        setupToken
      });
      try {
        await this.persistSessionCredential(result);
      } catch (error) {
        try { await this.websocket.request('auth.logout'); } catch { /* best effort */ }
        throw error;
      }
      this.setupRequired.set(false);
      this.applyOrganizationContext(result.organization);
      const attached = await this.ensureWorkspaceAttached();
      if (attached) await this.loadBootstrap();
      this.scheduleSessionRefresh(result.session?.expiresAt);
      await this.waitForMinimumLoading(loadingStartedAt);
      if (this.authenticated()) this.workspacePresentationReady.set(true);
    } finally {
      this.bootTransitionLoading.set(false);
    }
  }

  async logout(): Promise<void> {
    const allowed = await this.destructive.guard({
      kind: 'logout',
      title: this.locale.t('destructive.logoutTitle'),
      message: this.locale.t('destructive.logoutMessage',{product:this.branding().productName}),
      actionLabel: this.locale.t('start.logout'),
      confirmWhenClean: true,
      flushRecovery: 'always'
    });
    if (!allowed) return;
    this.transitionMessage.set(this.locale.t('runtime.loggingOut'));
    try { await this.websocket.request('auth.logout'); } catch { /* local logout must still work */ }
    try { await this.clearLocalSession(); } finally { this.transitionMessage.set(''); }
  }

  /** Controlled reload path. Manual browser reload/close is protected by beforeunload in the destructive-action coordinator. */
  async reload(): Promise<boolean> { return this.updates.reloadPage(); }

  async refresh(): Promise<void> {
    await this.loadBootstrap();
  }

  private async loadBootstrap(): Promise<void> {
    const bootstrap = await this.websocket.request<NelviBootstrapPayload>('system.bootstrap', {}, {
      timeoutMs: 30_000,
      onProgress: progress => {
        if (progress.message && this.resuming()) this.error.set('');
      }
    });
    this.bootstrap.set(bootstrap);
    this.user.set(bootstrap.user);
    this.applyOrganizationContext(bootstrap.organization);
    const organizationBranding = this.resolveBrandingUrls(bootstrap.branding);
    // Distribution identity comes from compiled assets, never Core HTTP.
    // Only organization-specific presentation is overlaid at runtime.
    const branding: NelviBranding = {
      ...this.branding(),
      organizationName: organizationBranding.organizationName,
      organizationLogoUrl: organizationBranding.organizationLogoUrl,
      accentColor: organizationBranding.accentColor,
      defaultBackgroundColor: organizationBranding.defaultBackgroundColor
    };
    this.branding.set(branding);
    this.permissions.set(bootstrap.permissions || []);
    this.authenticated.set(true);
    // Every login path (password, OIDC, resumed session, organization switch)
    // ends here. Load and prepare the Nexa VM now, in the background, so the
    // first app window does not wait for it. Runs once per page load.
    void this.nexaVm.preload();
    this.locale.apply(bootstrap.locale?.preference || bootstrap.settings.locale || 'auto', bootstrap.locale?.resolved || bootstrap.settings.resolvedLocale, bootstrap.locale?.available);
    this.theme.apply(bootstrap.settings.theme || branding.defaultTheme, bootstrap.settings.backgroundColor || branding.defaultBackgroundColor, bootstrap.settings.wallpaperId || branding.defaultWallpaperId, bootstrap.settings.wallpaperAccentColor, bootstrap.settings.wallpaperAngle, bootstrap.settings.wallpaperSource || 'nelvi',bootstrap.settings.accentColor);
    this.theme.applyGlass(bootstrap.settings.glassClarity ?? 60,bootstrap.settings.glassContrast ?? false);
    if ((bootstrap.settings.wallpaperSource || 'nelvi') === 'unsplash') { this.startupMessage.set(this.locale.t('runtime.wallpaperLoading')); await this.theme.prepareExternalWallpaper(bootstrap.settings.wallpaperExternal); }
    this.applyProductIdentity(branding);
  }

  private async loadWorkspaceDomainInfo(): Promise<void> {
    const domain = await this.websocket.request<{configured:boolean;recognized:boolean;accessKind?:string;hostname?:string;accessMode?:string;showOrganizationSelector?:boolean;branding?:{organizationName?:string;organizationLogoUrl?:string;accentColor?:string;defaultBackgroundColor?:string}}>('workspace.domain.info');
    this.workspaceDomain.set(domain);
    if (!domain.configured || !domain.branding) return;
    const overlay = domain.branding;
    const next: NelviBranding = {
      ...this.branding(),
      organizationName: overlay.organizationName || '',
      organizationLogoUrl: overlay.organizationLogoUrl || '',
      accentColor: overlay.accentColor || this.branding().accentColor,
      defaultBackgroundColor: overlay.defaultBackgroundColor || this.branding().defaultBackgroundColor
    };
    this.branding.set(next);
    this.applyProductIdentity(next);
  }

  private loadDistributionBranding(): void {
    const compiled = NELVI_COMPILED_DISTRIBUTION;
    this.minimumLoadingMs.set(Math.max(0, Math.min(10000, Math.round(compiled.minimumLoadingMs))));
    const branding: NelviBranding = {
      productName: compiled.productName,
      organizationName: '', organizationLogoUrl: '',
      accentColor: compiled.accentColor,
      logoUrl: compiled.logoUrl, iconUrl: compiled.iconUrl,
      defaultTheme: compiled.defaultTheme,
      defaultBackgroundColor: compiled.defaultBackgroundColor,
      defaultWallpaperId: compiled.defaultWallpaperId
    };
    this.branding.set(branding);
    this.theme.apply(branding.defaultTheme, branding.defaultBackgroundColor, branding.defaultWallpaperId);
    this.applyProductIdentity(branding);
  }

  private resolveBrandingUrls(branding: NelviBranding): NelviBranding {
    return {
      ...branding,
      logoUrl: branding.logoUrl ? this.platform.serverHttpUrl(branding.logoUrl) : '',
      iconUrl: branding.iconUrl ? this.platform.serverHttpUrl(branding.iconUrl) : '',
      organizationLogoUrl: branding.organizationLogoUrl?.startsWith('data:') ? branding.organizationLogoUrl : (branding.organizationLogoUrl ? this.platform.serverHttpUrl(branding.organizationLogoUrl) : '')
    };
  }

  private applyProductIdentity(branding: NelviBranding): void {
    this.theme.setBrandingAccentColor(branding.accentColor);
    document.title = branding.organizationName ? `${branding.productName} · ${branding.organizationName}` : branding.productName;
    let icon = document.querySelector<HTMLLinkElement>('link[data-nelvi-distribution-icon]');
    if (!icon) {
      icon = document.createElement('link');
      icon.rel = 'icon';
      icon.setAttribute('data-nelvi-distribution-icon', 'true');
      document.head.appendChild(icon);
    }
    if (branding.iconUrl) icon.href = branding.iconUrl;
    let themeColor = document.querySelector<HTMLMetaElement>('meta[name=theme-color]');
    if (!themeColor) {
      themeColor = document.createElement('meta');
      themeColor.name = 'theme-color';
      document.head.appendChild(themeColor);
    }
    themeColor.content = branding.accentColor || '#6673ee';
  }

  private async loadSetupStatus(): Promise<void> {
    const result = await this.websocket.request<{ required: boolean; setupAllowed?: boolean; organizationRequired?: boolean; setupTokenRequired?: boolean }>('system.setup.status');
    this.setupRequired.set(!!result.required && result.setupAllowed !== false);
    this.setupOrganizationRequired.set(!!result.organizationRequired);
    this.setupTokenRequired.set(!!result.setupTokenRequired);
  }

  private requireWorkspaceBuild(welcome: NelviProtocolWelcome): void {
    if (this.platform.kind() === 'web' &&
        !matchesWorkspaceBuild(welcome.server, NELVI_RELEASE_TYPE, NELVI_BUILD_MODE)) {
      throw new Error('WORKSPACE_BUILD_CONTRACT_MISMATCH');
    }
  }

  private async applyReconnectedWelcome(welcome: NelviProtocolWelcome): Promise<void> {
    if (!this.sessionToken) return;
    if (!welcome.session.authenticated) {
      await this.clearLocalSession();
      this.error.set(this.locale.t('errors.sessionExpired',{product:this.branding().productName}));
      return;
    }
    this.reconnecting = true;
    this.resuming.set(true);
    try {
      // During a live Core restart, existing tabs may hold unsaved data.
      // Use the guarded version watcher instead of preboot's direct reload.
      await this.updates.checkDeployedFrontendVersion();
      if (welcome.server.version !== NELVI_UI_VERSION) {
        this.workspacePresentationReady.set(false);
        return;
      }
      this.requireWorkspaceBuild(welcome);
      if (await this.ensureOrganizationSelected()) {
        const attached = await this.ensureWorkspaceAttached();
        if (attached) {
          await this.loadBootstrap();
          this.workspacePresentationReady.set(true);
        }
      }
      this.error.set('');
      this.scheduleSessionRefresh(welcome.session.expiresAt);
    } catch (error) {
      // The welcome already authenticated this session. A temporary restore,
      // bootstrap or transport failure is NOT an auth revocation. Keep local
      // credentials and unsaved recovery state for an explicit retry.
      this.workspacePresentationReady.set(false);
      this.error.set(this.message(error));
    } finally {
      this.resuming.set(false);
      this.reconnecting = false;
    }
  }

  hasReconnectableSession(): boolean { return !!this.sessionToken; }

  async retryWorkspaceConnection(): Promise<void> {
    const welcome = this.websocket.welcome();
    if (welcome?.session.authenticated && this.sessionToken) {
      await this.applyReconnectedWelcome(welcome);
      return;
    }
    await this.start();
  }

  private async persistSessionCredential(result:{token?:string;webSessionTicket?:string}):Promise<void> {
    if (this.platform.kind() === 'web') {
      if (!result.webSessionTicket) throw new Error('Browser session ticket missing');
      await this.platform.establishWebSession(result.webSessionTicket);
      this.sessionToken = 'browser-cookie';
      this.websocket.clearSessionToken();
      return;
    }
    if (!result.token) throw new Error('Desktop session token missing');
    await this.platform.writeSessionToken(result.token);
    this.sessionToken = result.token;
    this.websocket.setSessionToken(result.token);
  }

  private async clearLocalSession(): Promise<void> {
    this.clearRefreshTimer();
    this.sessionToken = '';
    try { await this.platform.clearSessionToken(); } catch { /* logout must still clear in-memory auth */ }
    this.websocket.clearSessionToken();
    this.websocket.clearWorkspaceLease();
    this.recovery.reset();
    this.unsaved.reset();
    this.authenticated.set(false);
    this.workspacePresentationReady.set(false);
    this.bootTransitionLoading.set(false);
    this.user.set(null);
    this.bootstrap.set(null);
    this.permissions.set([]);
    this.organization.set(null);
    this.organizations.set([]);
    this.organizationSelectionRequired.set(false);
    this.theme.clearPersonalAccent();
    this.workspaceRestoreOptions.set([]);
    this.workspaceRestoreSelectionRequired.set(false);
  }


  async selectOrganization(id: string): Promise<void> {
    const targetId = String(id || '').trim();
    const currentOrganizationId = this.organization()?.id || '';
    if (this.authenticated() && currentOrganizationId && targetId && targetId !== currentOrganizationId) {
      const allowed = await this.destructive.guard({
        kind: 'organization-switch',
        title: this.locale.t('destructive.organizationSwitchTitle'),
        message: this.locale.t('destructive.organizationSwitchMessage'),
        actionLabel: this.locale.t('destructive.organizationSwitchAction'),
        flushRecovery: 'always'
      });
      if (!allowed) return;
    }
    const bootTransition = !this.authenticated();
    const loadingStartedAt = performance.now();
    this.startupMessage.set(this.locale.t('runtime.organizationOpening'));
    if (bootTransition) {
      this.workspacePresentationReady.set(false);
      this.bootTransitionLoading.set(true);
    } else {
      this.transitionMessage.set(this.locale.t('runtime.organizationSwitching'));
    }
    try {
      const result = await this.websocket.request<{ organization:NelviOrganization; user:NelviUser }>('organizations.select', { id: targetId });
      this.websocket.clearWorkspaceLease();
      this.recovery.reset();
      this.unsaved.reset();
      this.domainSelectionResolved = true;
      this.organization.set(result.organization);
      this.organizationSelectionRequired.set(false);
      this.workspacePresentationReady.set(false);
      this.workspaceRestoreOptions.set([]);
      this.workspaceRestoreSelectionRequired.set(false);
      this.windows.closeAll();
      const attached = await this.ensureWorkspaceAttached();
      if (attached) {
        await this.loadBootstrap();
        if (bootTransition) await this.waitForMinimumLoading(loadingStartedAt);
        this.workspacePresentationReady.set(true);
      }
    } finally {
      this.bootTransitionLoading.set(false);
      this.transitionMessage.set('');
    }
  }

  async switchOrganization(id: string): Promise<void> { await this.selectOrganization(id); }

  private async ensureWorkspaceAttached(): Promise<boolean> {
    const handshakeError = this.websocket.welcome()?.workspace?.error;
    if (handshakeError?.retryable) throw new NelviProtocolError(handshakeError);
    if (this.websocket.workspaceLease()) {
      this.workspaceRestoreOptions.set([]);
      this.workspaceRestoreSelectionRequired.set(false);
      await this.recovery.prepare();
      return true;
    }

    const options = await this.loadWorkspaceRestoreOptions();
    if (this.prioritizeWorkspaceOptions(options).length) {
      this.workspaceRestoreOptions.set(this.prioritizeWorkspaceOptions(options));
      this.workspaceRestoreSelectionRequired.set(true);
      this.workspacePresentationReady.set(false);
      return false;
    }

    await this.createAndPrepareWorkspace();
    return true;
  }

  // Show at most one currently active workspace. Expired/suspended recovery
  // points remain under retention but never block a fresh login.
  private prioritizeWorkspaceOptions(options: NelviWorkspaceRestoreOption[]): NelviWorkspaceRestoreOption[] {
    const current = options.find(option => option.locked);
    return current ? [current] : [];
  }

  private async loadWorkspaceRestoreOptions(): Promise<NelviWorkspaceRestoreOption[]> {
    const result = await this.websocket.request<{sessions: NelviWorkspaceRestoreOption[]}>('workspace.session.restore-options');
    return Array.isArray(result.sessions) ? result.sessions : [];
  }

  /** Re-read lease state while the selection screen is visible. A different
   * client may release its lease, crash, or take over after the initial list.
   * Never apply a response for an earlier organization or after attachment. */
  async refreshWorkspaceRestoreOptions(): Promise<void> {
    if (!this.workspaceRestoreSelectionRequired() || this.websocket.workspaceLease()) return;
    const organizationId = this.organization()?.id;
    const options = await this.loadWorkspaceRestoreOptions();
    if (!this.workspaceRestoreSelectionRequired() || this.websocket.workspaceLease() || this.organization()?.id !== organizationId) return;
    this.workspaceRestoreOptions.set(this.prioritizeWorkspaceOptions(options));
    if (this.prioritizeWorkspaceOptions(options).length===0) { await this.finishWorkspaceSelection(() => this.createAndPrepareWorkspace()); }
  }

  async continueWorkspaceSession(sessionId: string): Promise<void> {
    const id = String(sessionId || '').trim();
    if (!id || !this.workspaceRestoreOptions().some(option => option.id === id && option.recoverable && !option.locked)) return;
    try {
      await this.finishWorkspaceSelection(async () => {
        const attachment = await this.websocket.request<NelviWorkspaceAttachment>('workspace.session.attach', {sessionId: id});
        this.websocket.acceptWorkspaceAttachment(attachment);
        await this.recovery.prepare();
      });
    } catch (error) {
      // A previously available recovery point can be claimed or removed by
      // another client before the click reaches Core. Keep the selection open
      // and fetch the authoritative status rather than retaining stale buttons.
      if (error instanceof NelviProtocolError &&
          ['WORKSPACE_LEASE_HELD', 'WORKSPACE_LEASE_LOST', 'WORKSPACE_NOT_FOUND', 'WORKSPACE_ENDED'].includes(error.code)) {
        await this.refreshWorkspaceRestoreOptions().catch(() => undefined);
      }
      throw error;
    }
  }

  async takeoverWorkspaceSession(sessionId:string):Promise<void> {
    const id=String(sessionId||'').trim();
    if(!id||!this.workspaceRestoreOptions().some(option=>option.id===id))return;
    try {
      await this.finishWorkspaceSelection(async()=>{
        const attachment=await this.websocket.request<NelviWorkspaceAttachment>('workspace.session.takeover',{sessionId:id});
        this.websocket.acceptWorkspaceAttachment(attachment);
        await this.recovery.prepare();
      });
    }catch(error){
      await this.refreshWorkspaceRestoreOptions().catch(()=>undefined);
      throw error;
    }
  }

  async startNewWorkspaceSession(): Promise<void> {
    await this.finishWorkspaceSelection(async()=>{
      const attachment=await this.websocket.request<NelviWorkspaceAttachment>('workspace.session.close-and-create');
      this.websocket.acceptWorkspaceAttachment(attachment);
      await this.recovery.prepare();
    });
  }

  private async createAndPrepareWorkspace(): Promise<void> {
    const attachment = await this.websocket.request<NelviWorkspaceAttachment>('workspace.session.create');
    this.websocket.acceptWorkspaceAttachment(attachment);
    await this.recovery.prepare();
  }

  private async finishWorkspaceSelection(attach: () => Promise<void>): Promise<void> {
    const loadingStartedAt = performance.now();
    this.error.set('');
    this.bootTransitionLoading.set(true);
    this.workspacePresentationReady.set(false);
    this.startupMessage.set(this.locale.t('runtime.sessionRestoring'));
    try {
      await attach();
      this.workspaceRestoreOptions.set([]);
      this.workspaceRestoreSelectionRequired.set(false);
      await this.loadBootstrap();
      await this.waitForMinimumLoading(loadingStartedAt);
      this.workspacePresentationReady.set(true);
    } finally {
      this.bootTransitionLoading.set(false);
    }
  }

  private async ensureOrganizationSelected(): Promise<boolean> {
    const ctx = await this.websocket.request<NelviOrganizationContext>('organizations.me');
    this.applyOrganizationContext(ctx);
    return !this.organizationSelectionRequired();
  }

  private applyOrganizationContext(ctx: NelviOrganizationContext | undefined): void {
    if (!ctx) return;
    this.organizations.set(ctx.organizations || []);
    this.organization.set(ctx.current || null);
    const requiresSelection = !!ctx.selectionRequired || (!this.domainSelectionResolved && !!this.workspaceDomain()?.showOrganizationSelector && (ctx.organizations?.length || 0) > 1);
    this.organizationSelectionRequired.set(requiresSelection);
    if (requiresSelection) this.authenticated.set(false);
  }


  private scheduleSessionRefresh(expiresAt: string | undefined): void {
    this.clearRefreshTimer();
    if (!this.started || !this.sessionToken || !expiresAt) return;
    const expires = Date.parse(expiresAt);
    if (!Number.isFinite(expires)) return;
    const remaining = expires - Date.now();
    if (remaining <= 0) return;
    const lead = Math.min(15 * 60_000, Math.max(30_000, Math.floor(remaining / 4)));
    const delay = Math.max(5_000, Math.min(2_000_000_000, remaining - lead));
    this.refreshTimer = window.setTimeout(() => void this.rotateSession(), delay);
  }

  private async rotateSession(): Promise<void> {
    this.refreshTimer = null;
    if (!this.started || !this.sessionToken || !this.authenticated()) return;
    try {
      const result = await this.websocket.request<{ token?:string;webSessionTicket?:string; session:{ expiresAt?:string } }>('auth.refresh');
      try {
        await this.persistSessionCredential(result);
      } catch (error) {
        try { await this.websocket.request('auth.logout'); } catch { /* best effort */ }
        await this.clearLocalSession();
        this.error.set(this.message(error));
        return;
      }
      this.scheduleSessionRefresh(result.session?.expiresAt);
    } catch (error) {
      if (!this.started || !this.sessionToken) return;
      if (error instanceof NelviProtocolError && error.category === 'authentication') {
        await this.clearLocalSession();
        this.error.set(this.locale.t('errors.sessionExpired',{product:this.branding().productName}));
        return;
      }
      this.error.set(this.message(error));
      this.refreshTimer = window.setTimeout(() => void this.rotateSession(), 60_000);
    }
  }

  private clearRefreshTimer(): void {
    if (this.refreshTimer !== null) window.clearTimeout(this.refreshTimer);
    this.refreshTimer = null;
  }

  private async waitForMinimumLoading(startedAt: number): Promise<void> {
    const minimum = this.minimumLoadingMs();
    if (minimum <= 0) return;
    const elapsed = performance.now() - startedAt;
    const remaining = Math.ceil(minimum - elapsed);
    if (remaining > 0) await new Promise<void>(resolve => window.setTimeout(resolve, remaining));
  }

  can(permission: string): boolean {
    const values=this.permissions();
    return values.includes('*') || values.includes(permission);
  }
  private message(error: unknown): string {
    return error instanceof Error ? error.message : String(error || this.locale.t('errors.unknown',{product:this.branding().productName}));
  }
}
