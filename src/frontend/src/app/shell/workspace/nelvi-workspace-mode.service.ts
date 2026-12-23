import { computed, effect, Injectable, signal } from '@angular/core';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { reconcileWorkspaceMode, safeWorkspaceMode, showWorkspaceOverlay, shouldUseTouchProfile, workspaceIsPhone, resolveDesktopPresentation, type NelviInputProfile, type NelviWorkspaceMode } from './nelvi-workspace-mode-policy';

export interface NelviWorkspaceSettings {
  workspaceMode: string;
  workspaceDashboardWidgets?: readonly string[];
  workspaceAllowedModes: readonly string[];
  workspaceSingleAppId: string;
  organizationWorkspaceDefault: string;
  organizationWorkspaceAllowed: string;
  organizationSingleAppId: string;
  canManageOrganizationWorkspace: boolean;
}

@Injectable({ providedIn: 'root' })
export class NelviWorkspaceModeService {
  readonly mode = signal<NelviWorkspaceMode>('desktop');
  readonly policyReady = signal(false);
  readonly policyError = signal('');
  readonly allowedModes = signal<readonly NelviWorkspaceMode[]>(['desktop']);
  readonly singleAppId = signal('');
  readonly canManageOrganization = signal(false);
  readonly organizationDefault = signal<NelviWorkspaceMode>('desktop');
  readonly organizationAllowed = signal('desktop');
  readonly settingsModalOpen = signal(false);
  readonly inputProfile = signal<NelviInputProfile>('mouse');
  readonly phone = signal(false);
  readonly mobileHome = signal(true);
  readonly mobileSwitcher = signal(false);
  readonly dashboardHome = signal(true);
  readonly dashboardWidgets = signal<readonly string[]>(['apps','active','clock']);
  readonly showDashboardHome = computed(() => this.mode() === 'dashboard' && this.dashboardHome());
  readonly presentation = computed(() => resolveDesktopPresentation(this.mode(), this.phone()));
  readonly launcher = computed(() => this.presentation() === 'launcher');
  readonly singlePresentation = computed(() => this.mode() !== 'desktop' || this.launcher());
  readonly visibleWindow = computed(() => {
    const windows = this.windowManager.windows();
    return windows.find(item => item.active && !item.minimized) || windows.filter(item => !item.minimized).at(-1) || null;
  });
  readonly showMobileHome = computed(() => this.launcher() && (this.mobileHome() || !this.windowManager.windows().some(window => window.active && !window.minimized)));
  private identity = '';
  private generation = 0;
  private policyRequestSequence = 0;
  private lastTouchAt = Number.NEGATIVE_INFINITY;
  private modeUpdatePending = false;
  private modeMutationToken = 0;

  constructor(private readonly runtime: NelviRuntimeService, private readonly windowManager: NelviWindowManagerService) {
    this.refreshViewport();
    effect(() => {
      const user = this.runtime.authenticated() ? this.runtime.user()?.id || '' : '';
      const org = user ? this.runtime.organization()?.id || '' : '';
      const identity = user && org ? `${user}:${org}` : '';
      if (identity === this.identity) return;
      this.identity = identity;
      this.generation++;
      this.modeMutationToken++;
      this.modeUpdatePending = false;
      this.policyReady.set(false);
      this.policyError.set('');
      this.settingsModalOpen.set(false);
      this.mode.set('desktop');
      this.allowedModes.set(['desktop']);
      this.singleAppId.set('');
      this.mobileHome.set(true);
      this.dashboardHome.set(true);
      this.dashboardWidgets.set(['apps','active','clock']);
      this.mobileSwitcher.set(false);
      if (identity) void this.reloadPolicy();
    });
    effect(() => { this.windowManager.setPresentationOverride(this.singlePresentation()); });
    effect(() => { this.windowManager.setLauncherHome(showWorkspaceOverlay(this.mode(), this.phone(), this.showMobileHome(), this.mobileSwitcher(), this.dashboardHome())); });
    // React to policy changes without aggressive polling or redundant app catalog fetches.
    this.runtime.websocket.on('nelvi.workspace.policy.updated', () => { if (this.identity) void this.reloadPolicy(); });
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible' && this.identity) void this.reloadPolicy();
    });
  }

  async reloadPolicy(): Promise<void> {
    if (!this.identity) return;
    const generation = this.generation;
    const identity = this.identity;
    const requestSequence = ++this.policyRequestSequence;
    try {
      const payload = await this.runtime.websocket.request<NelviWorkspaceSettings>('settings.get', {});
      if (generation !== this.generation || identity !== this.identity || requestSequence !== this.policyRequestSequence) return;
      this.applySettings(payload);
      this.policyError.set('');
      this.policyReady.set(true);
    } catch (err) {
      if (generation !== this.generation || identity !== this.identity || requestSequence !== this.policyRequestSequence) return;
      this.policyError.set(err instanceof Error ? err.message : String(err));
      // Fail closed: do not expose a generic desktop when the policy is unknown.
      this.policyReady.set(false);
    }
  }
  applySettings(payload: NelviWorkspaceSettings): void {
    // Prevent slower WebSocket replies from replacing a newer organization policy.
    this.policyRequestSequence++;
    const resolved = reconcileWorkspaceMode(payload.workspaceAllowedModes, payload.workspaceMode, payload.organizationWorkspaceDefault);
    const safeAllowed = resolved.allowed;
    const defaultMode = safeWorkspaceMode(payload.organizationWorkspaceDefault);
    const previousMode = this.mode();
    const widgets = Array.isArray(payload.workspaceDashboardWidgets) ? payload.workspaceDashboardWidgets.filter((id): id is string => typeof id === 'string') : [];
    if (widgets.length && widgets.length <= 4 && new Set(widgets).size === widgets.length && widgets.every(id => ['apps','active','clock','account'].includes(id))) this.dashboardWidgets.set(widgets);
    this.allowedModes.set(safeAllowed);
    this.singleAppId.set(String(payload.workspaceSingleAppId || ''));
    this.canManageOrganization.set(payload.canManageOrganizationWorkspace === true);
    this.organizationDefault.set(defaultMode);
    this.organizationAllowed.set(String(payload.organizationWorkspaceAllowed || safeAllowed.join(',')));
    this.mode.set(resolved.mode);
    if (previousMode !== resolved.mode) {
      this.dashboardHome.set(true);
      this.mobileSwitcher.set(false);
      this.mobileHome.set(resolved.mode === 'desktop');
      if (previousMode === 'single') this.settingsModalOpen.set(false);
    }
    // Applying unrelated settings, e.g. theme or widget layout, must not
    // unexpectedly navigate an active phone user back to the launcher.
    this.windowManager.setPresentationOverride(this.singlePresentation());
    this.windowManager.setLauncherHome(showWorkspaceOverlay(this.mode(), this.phone(), this.showMobileHome(), this.mobileSwitcher(), this.dashboardHome()));
  }
  async setMode(requested: NelviWorkspaceMode): Promise<void> {
    if (!this.policyReady() || !this.runtime.authenticated() || !this.allowedModes().includes(requested)) return;
    if (this.mode() === requested) return;
    if (this.modeUpdatePending) return;
    this.modeUpdatePending = true;
    const mutationToken = ++this.modeMutationToken;
    const generation = this.generation;
    const identity = this.identity;
    const requestSequence = ++this.policyRequestSequence;
    try {
      const settings = await this.runtime.websocket.request<NelviWorkspaceSettings>('settings.update', { workspaceMode: requested });
      // A response from a previous login/org, or older than a fresh policy
      // push, must never replace the current tenant's workspace configuration.
      if (generation !== this.generation || identity !== this.identity || requestSequence !== this.policyRequestSequence) return;
      this.applySettings(settings);
    } finally {
      if (mutationToken === this.modeMutationToken) this.modeUpdatePending = false;
    }
  }
  refreshViewport(width: number = typeof window === 'undefined' ? 1024 : window.innerWidth): void {
    const wasPhone = this.phone();
    const isPhone = workspaceIsPhone(width);
    this.phone.set(isPhone);
    this.windowManager.setPresentationOverride(this.mode() !== 'desktop' || isPhone);
    // Preserve an in-progress desktop app on rotation/resize; show Home only
    // when there is no active window. Never launch or remount an application.
    if (!wasPhone && isPhone) {
      this.mobileHome.set(!this.windowManager.windows().some(window => window.active && !window.minimized));
    }
    // The mobile switcher is not part of desktop or tablet presentation.
    if (wasPhone && !isPhone) this.mobileSwitcher.set(false);
    this.windowManager.setLauncherHome(showWorkspaceOverlay(this.mode(), isPhone, this.showMobileHome(), this.mobileSwitcher(), this.dashboardHome()));
  }
  handlePointerDown(event: Pick<PointerEvent, 'pointerType' | 'isTrusted'>, now: number = performance.now()): void {
    if (!event.isTrusted) return;
    const next = shouldUseTouchProfile(event.pointerType, now - this.lastTouchAt);
    if (event.pointerType === 'touch') this.lastTouchAt = now;
    if (next && next !== this.inputProfile()) this.inputProfile.set(next);
  }
  activateWindow(id: string): void {
    if (this.mode() === 'single') return; // no app switcher in a managed single-app workspace
    if (!this.windowManager.windows().some(window => window.id === id)) return;
    this.mobileHome.set(false);
    this.mobileSwitcher.set(false);
    this.windowManager.focus(id);
  }
  showDashboard(): void { this.dashboardHome.set(true); }
  openDashboardWindow(id: string): void {
    if (this.mode() !== 'dashboard' || !this.windowManager.windows().some(w => w.id === id)) return;
    this.dashboardHome.set(false);
    this.windowManager.focus(id);
  }
  async saveDashboardWidgets(ids: readonly string[]): Promise<void> {
    if (this.mode() !== 'dashboard' || !this.policyReady() || !this.runtime.authenticated()) return;
    if (ids.length < 1 || ids.length > 4 || new Set(ids).size !== ids.length || !ids.every(id => ['apps','active','clock','account'].includes(id))) throw new Error('Invalid dashboard layout');
    const generation = this.generation;
    const identity = this.identity;
    const requestSequence = ++this.policyRequestSequence;
    const settings = await this.runtime.websocket.request<NelviWorkspaceSettings>('settings.update', {workspaceDashboardWidgets: ids});
    if (generation !== this.generation || identity !== this.identity || requestSequence !== this.policyRequestSequence) return;
    this.applySettings(settings);
  }
  openMobileHome(): void { this.mobileHome.set(true); this.mobileSwitcher.set(false); }
  toggleMobileSwitcher(): void { if (this.launcher()) this.mobileSwitcher.update(open => !open); }
}
