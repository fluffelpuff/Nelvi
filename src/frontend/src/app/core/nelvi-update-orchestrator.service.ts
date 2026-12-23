import { computed, Injectable, signal } from '@angular/core';
import { NelviDestructiveActionService } from './nelvi-destructive-action.service';
import { NelviRecoveryStateService } from './nelvi-recovery-state.service';
import { NelviPreparedPwaUpdate, NelviPwaUpdateService } from './nelvi-pwa-update.service';
import { NelviLocaleService } from './nelvi-locale.service';
import { NELVI_UI_VERSION } from '../nelvi-version';
import { nelviStartupDiagnostics } from './nelvi-startup-diagnostics';

/**
 * RC7.13 safe update orchestration with RC7.14 race hardening.
 *
 * Service-worker discovery/download remains owned by NelviPwaUpdateService.
 * This coordinator is the only path that may activate a prepared version, and
 * it does so only after the shared destructive-action guard has completed the
 * Dirty -> optional domain save -> Recovery flush -> Session checkpoint barrier.
 */
@Injectable({ providedIn: 'root' })
export class NelviUpdateOrchestratorService {
  readonly applying = signal(false);
  readonly lastError = signal('');
  readonly preparedUpdate = computed(() => this.pwa.preparedUpdate());
  readonly criticalUpdateReady = computed(() => this.preparedUpdate()?.policy === 'critical');
  readonly normalUpdateReady = computed(() => this.preparedUpdate()?.policy === 'normal');
  readonly unrecoverable = computed(() => this.pwa.phase() === 'unrecoverable');
  readonly noticeVisible = computed(() => !!this.preparedUpdate() || this.unrecoverable());
  private deployedVersionMonitor: number | null = null;
  private monitorInFlight = false;
  private declinedDeployedVersion = '';
  private readonly onVisibilityResume = (): void => {
    if (!document.hidden) void this.checkDeployedFrontendVersion();
  };


  constructor(
    readonly pwa: NelviPwaUpdateService,
    private readonly destructive: NelviDestructiveActionService,
    private readonly recovery: NelviRecoveryStateService,
    private readonly locale:NelviLocaleService
  ) {}

  private prebootInFlight: Promise<boolean> | null = null;
  private readonly prebootKey = 'nelvi.preboot.release.v2';

  /** Both gates use the same release authority and bounded recovery budget. */
  async ensureLatestBeforeDesktop(): Promise<boolean> {
    return this.ensureBeforeDesktop();
  }

  async ensureCompatibleBeforeDesktop(coreVersion: string): Promise<boolean> {
    const expected = String(coreVersion || '').trim();
    if (!expected) throw new Error('CORE_RELEASE_MISSING');
    return this.ensureBeforeDesktop(expected);
  }

  private async ensureBeforeDesktop(expected?: string): Promise<boolean> {
    // Core and frontend checks run sequentially; concurrent callers share the
    // same work, but still verify their own expected Core release afterwards.
    if (this.prebootInFlight) {
      const ready = await this.prebootInFlight;
      if (!ready || !expected || expected === NELVI_UI_VERSION) return ready;
    }
    const pending = this.runPreboot(expected);
    this.prebootInFlight = pending;
    try { return await pending; }
    catch (error) {
      // Record only the stable code, never the localized message.
      const code = error instanceof Error ? /\[([A-Z_]+)\]$/.exec(error.message)?.[1] : undefined;
      nelviStartupDiagnostics.record('preboot.version.failed', {code: code || 'RELEASE_CHECK_FAILED'});
      throw error;
    }
    finally { if (this.prebootInFlight === pending) this.prebootInFlight = null; }
  }

  private async readPublishedVersion(): Promise<string> {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 8000);
    try {
      const response = await fetch('/nelvi-frontend-version.json?check=' + Date.now(), {
        cache: 'no-store', headers: {Accept: 'application/json', 'ngsw-bypass': 'true'}, signal: controller.signal
      });
      if (!response.ok) throw new Error(this.locale.t('update.releaseUnavailable')+' [FRONTEND_RELEASE_HTTP_FAILED]');
      const data: unknown = await response.json();
      const version = data && typeof data === 'object' && 'version' in data ? String(data.version || '').trim() : '';
      if (!/^\d{2}\.\d{2}\.\d+\.\d{6}[1-9]\d*$/.test(version)) throw new Error(this.locale.t('update.releaseUnavailable')+' [FRONTEND_RELEASE_INVALID]');
      return version;
    } finally { window.clearTimeout(timer); }
  }

  private async waitForPrepared(target: string, reason: 'startup' | 'manual'): Promise<NelviPreparedPwaUpdate | null> {
    this.pwa.start();
    if (!this.pwa.enabled()) return null;
    // VERSION_READY is asynchronous and can be missed after navigation. A
    // missing event is not a permanent failure, nor permission to boot old UI.
    void this.pwa.checkNow(reason);
    const deadline = Date.now() + 12000;
    do {
      const prepared = this.pwa.preparedUpdate();
      if (prepared?.version === target) return prepared;
      if (this.pwa.phase() === 'unrecoverable') return null;
      await new Promise<void>(resolve => window.setTimeout(resolve, 250));
    } while (Date.now() < deadline);
    return null;
  }

  private async networkReleaseURL(target: string): Promise<URL> {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 8000);
    try {
      if (await this.readPublishedVersion() !== target) throw new Error(this.locale.t('update.releaseUnavailable')+' [FRONTEND_RELEASE_CHANGED]');
      // A network navigation is allowed only with matching deployment proof.
      // Hashed Angular assets ensure an old SW cannot substitute old bundles.
      if (this.pwa.enabled()) {
        const response = await fetch('/ngsw.json?check=' + Date.now(), {
          cache: 'no-store', headers: {Accept: 'application/json', 'ngsw-bypass': 'true'}, signal: controller.signal
        });
        if (!response.ok) throw new Error(this.locale.t('update.releaseUnavailable')+' [FRONTEND_WORKER_MANIFEST_UNAVAILABLE]');
        const manifest = await response.json() as {appData?: {nelvi?: {version?: string}}; index?: string; hashTable?: Record<string, string>};
        if (manifest.appData?.nelvi?.version !== target || manifest.index !== '/index.html' || !manifest.hashTable?.['/index.html']) {
          throw new Error(this.locale.t('update.releaseUnavailable')+' [FRONTEND_WORKER_MANIFEST_MISMATCH]');
        }
      }
      const url = new URL(window.location.href);
      url.searchParams.set('ngsw-bypass', 'true');
      return url;
    } finally { window.clearTimeout(timer); }
  }

  private prebootAttempts(target: string): Array<'worker' | 'network'> {
    try {
      const saved = JSON.parse(sessionStorage.getItem(this.prebootKey) || 'null') as {target: string; at: number; attempts: Array<'worker' | 'network'>} | null;
      if (saved?.target === target && Date.now() - saved.at < 120000 && Array.isArray(saved.attempts)) {
        return saved.attempts.filter(a => a === 'worker' || a === 'network');
      }
    } catch { /* malformed historical retry record: initialize current budget */ }
    return [];
  }

  private recordPrebootAttempt(target: string, attempts: Array<'worker' | 'network'>, mode: 'worker' | 'network'): void {
    if (attempts.includes(mode) || attempts.length >= 2) throw new Error(this.locale.t('update.releaseRecoveryExhausted')+' [FRONTEND_RELEASE_RECOVERY_EXHAUSTED]');
    attempts.push(mode);
    // Persist BEFORE navigation; if storage is unavailable, fail closed.
    sessionStorage.setItem(this.prebootKey, JSON.stringify({target, at: Date.now(), attempts}));
  }

  private async runPreboot(expected?: string): Promise<boolean> {
    const target = await this.readPublishedVersion();
    if (expected && expected !== target) throw new Error(this.locale.t('update.releaseMismatch')+' [CORE_FRONTEND_RELEASE_MISMATCH]');
    nelviStartupDiagnostics.record('preboot.version.checked', {state: target === NELVI_UI_VERSION ? 'MATCH' : 'MISMATCH'});
    if (target === NELVI_UI_VERSION) {
      sessionStorage.removeItem(this.prebootKey);
      sessionStorage.removeItem('nelvi.preboot.frontend.target');
      sessionStorage.removeItem('nelvi.preboot.update.target');
      const url = new URL(window.location.href);
      if (url.searchParams.has('ngsw-bypass')) {
        url.searchParams.delete('ngsw-bypass');
        window.history.replaceState(window.history.state, '', url.href);
      }
      return true;
    }
    const attempts = this.prebootAttempts(target);
    if (attempts.length >= 2) throw new Error(this.locale.t('update.releaseRecoveryExhausted')+' [FRONTEND_RELEASE_RECOVERY_EXHAUSTED]');
    const update = await this.waitForPrepared(target, 'startup');
    if (update && !attempts.includes('worker')) {
      this.recordPrebootAttempt(target, attempts, 'worker');
      try {
        // Preboot has no desktop/dirty state yet. Live activation below still
        // requires the normal destructive-action and checkpoint barriers.
        const activated = await Promise.race([this.pwa.activatePreparedUpdate(update.hash),
          new Promise<boolean>(resolve => window.setTimeout(() => resolve(false), 8000))]);
        if (activated) { window.location.reload(); return false; }
      } catch { /* network recovery is separately verified and bounded */ }
    }
    if (attempts.includes('network')) throw new Error(this.locale.t('update.releaseRecoveryExhausted')+' [FRONTEND_RELEASE_RECOVERY_EXHAUSTED]');
    const url = await this.networkReleaseURL(target);
    this.recordPrebootAttempt(target, attempts, 'network');
    window.location.replace(url.href);
    return false;
  }

  /** Live server revision watcher: a host live-update reloads nginx and Core,
   * not existing browser tabs. Use the same PWA/Dirty/Recovery/Checkpoint
   * transaction already used for user-initiated updates, never force reload.
   * The descriptor is served by the upgraded frontend (not by Core) and is
   * deliberately fetched outside any immutable application asset cache.
   */
  startDeployedVersionMonitor(): void {
    if (this.deployedVersionMonitor !== null) return;
    document.addEventListener('visibilitychange', this.onVisibilityResume);
    this.deployedVersionMonitor = window.setInterval(() => {
      if (!document.hidden) void this.checkDeployedFrontendVersion();
    }, 15_000);
  }

  stopDeployedVersionMonitor(): void {
    if (this.deployedVersionMonitor !== null) window.clearInterval(this.deployedVersionMonitor);
    this.deployedVersionMonitor = null;
    document.removeEventListener('visibilitychange', this.onVisibilityResume);
  }

  async checkDeployedFrontendVersion(): Promise<boolean> {
    if (document.hidden || this.monitorInFlight || this.applying()) return false;
    this.monitorInFlight = true;
    try {
      let target: string;
      try { target = await this.readPublishedVersion(); } catch { return false; }
      if (target === NELVI_UI_VERSION) {
        this.declinedDeployedVersion = '';
        return true;
      }
      // A declined Dirty/Recovery prompt must not reappear every 15 seconds.
      // The existing update notice remains available for manual installation.
      if (this.declinedDeployedVersion === target) return false;
      const prepared = await this.waitForPrepared(target, 'manual');
      const networkURL = !prepared ? await this.networkReleaseURL(target) : null;
      if (this.applying()) return false;
      this.applying.set(true);
      try {
        const allowed = await this.destructive.guard({
          kind:'reload',
          title:this.locale.t('update.installTitle'),
          message:this.locale.t('update.installMessage',{version:target}),
          actionLabel:this.locale.t('update.install'),
          flushRecovery:'always'
        });
        if (!allowed) {this.declinedDeployedVersion = target;return false;}
        if (prepared && prepared.version === target) return await this.activateAndReload(prepared);
        // Verify network metadata before freezing input and checkpointing.
        if (!networkURL) throw new Error(this.locale.t("update.releaseUnavailable")+" [FRONTEND_RELEASE_RECOVERY_UNAVAILABLE]");
        const verifiedURL = await this.networkReleaseURL(target);
        const releaseInput = this.freezeUserInput();
        let started = false;
        try {
          await this.recovery.checkpoint();
          if (this.recovery.syncState() !== 'synced') throw Error(this.locale.t('update.recoveryNotSynced'));
          const attempts = this.prebootAttempts(target);
          this.recordPrebootAttempt(target, attempts, 'network');
          this.destructive.allowNextUnload();
          window.location.replace(verifiedURL.href);
          started = true;
          return true;
        } finally {if (!started) releaseInput();}
      } catch(error) {
        this.lastError.set(this.message(error));
        return false;
      } finally {this.applying.set(false);}
    } catch (error) {
      this.lastError.set(this.message(error));
      return false;
    } finally {this.monitorInFlight = false;}
  }

  /** User-triggered installation of the currently prepared update. Never auto-reloads. */
  async installPreparedUpdate(): Promise<boolean> {
    if (this.applying()) return false;
    const update = this.preparedUpdate();
    if (!update) return false;

    this.applying.set(true);
    this.lastError.set('');
    try {
      const critical = update.policy === 'critical';
      const allowed = await this.destructive.guard({
        kind: critical ? 'critical-update' : 'reload',
        title: critical ? this.locale.t('update.installCriticalTitle') : this.locale.t('update.installTitle'),
        message: critical
          ? this.locale.t('update.installCriticalMessage',{version:this.versionLabel(update)})
          : this.locale.t('update.installMessage',{version:this.versionLabel(update)}),
        actionLabel: this.locale.t('update.install'),
        flushRecovery: 'always'
      });
      if (!allowed) return false;

      return await this.activateAndReload(update);
    } finally {
      // On a real successful reload this page is leaving. In tests or when the
      // browser refuses navigation, make the UI usable again.
      this.applying.set(false);
    }
  }

  /**
   * Controlled reload entry point. If a normal/critical version is already
   * prepared, the same guarded reload activates it first. Otherwise this falls
   * back to the regular RC7.10/7.11 reload path.
   */
  async reloadPage(): Promise<boolean> {
    const update = this.preparedUpdate();
    if (update) return this.installPreparedUpdate();
    return this.destructive.reloadPage();
  }

  /** Safe recovery path for Angular service-worker unrecoverable-state events. */
  async reloadUnrecoverable(): Promise<boolean> {
    if (this.applying()) return false;
    this.applying.set(true);
    this.lastError.set('');
    try {
      const allowed = await this.destructive.guard({
        kind: 'reload',
        title: this.locale.t('update.reloadRequiredTitle'),
        message: this.pwa.lastError() || this.locale.t('update.reloadRequiredMessage'),
        actionLabel: this.locale.t('update.safeReload'),
        flushRecovery: 'always'
      });
      if (!allowed) return false;

      const releaseInput = this.freezeUserInput();
      let reloadStarted = false;
      try {
        await this.recovery.checkpoint();
        this.destructive.allowNextUnload();
        reloadStarted = true;
        window.location.reload();
        return true;
      } catch (error) {
        this.lastError.set(this.message(error));
        return false;
      } finally {
        if (!reloadStarted) releaseInput();
      }
    } finally {
      this.applying.set(false);
    }
  }

  async checkNow(): Promise<boolean> {
    if (this.applying()) return false;
    this.lastError.set('');
    return this.pwa.checkNow('manual');
  }

  private async activateAndReload(update: NelviPreparedPwaUpdate): Promise<boolean> {
    const releaseInput = this.freezeUserInput();
    let reloadStarted = false;
    try {
      this.assertPreparedHash(update.hash);

      // The shared guard already checkpointed once. Re-check under an input
      // quiescence lock because service-worker activation is asynchronous and
      // must not race a last keystroke after the user's confirmation dialog.
      await this.recovery.checkpoint();
      if (this.recovery.syncState() !== 'synced') {
        throw new Error(this.recovery.lastError() || this.locale.t('update.recoveryNotSynced'));
      }
      this.assertPreparedHash(update.hash);

      const activated = await this.pwa.activatePreparedUpdate(update.hash);
      if (!activated) throw new Error(this.locale.t('update.activationFailed'));
      this.destructive.allowNextUnload();
      reloadStarted = true;
      window.location.reload();
      return true;
    } catch (error) {
      this.lastError.set(this.message(error));
      return false;
    } finally {
      if (!reloadStarted) releaseInput();
    }
  }

  private assertPreparedHash(expectedHash: string): void {
    const current = this.preparedUpdate();
    if (!current || current.hash !== expectedHash) {
      throw new Error(this.locale.t('update.hashChanged'));
    }
  }

  private freezeUserInput(): () => void {
    const body = document.body as HTMLElement & { inert: boolean };
    const previousInert = body.inert === true;
    const root = document.documentElement;
    const previousMarker = root.getAttribute('data-nelvi-update-finalizing');
    let released = false;
    let failsafe: number | null = null;
    body.inert = true;
    root.setAttribute('data-nelvi-update-finalizing', 'true');
    const release = () => {
      if (released) return;
      released = true;
      if (failsafe !== null) window.clearTimeout(failsafe);
      body.inert = previousInert;
      if (previousMarker === null) root.removeAttribute('data-nelvi-update-finalizing');
      else root.setAttribute('data-nelvi-update-finalizing', previousMarker);
    };
    // A reload normally destroys the page before this fires. If navigation is
    // blocked by the browser/test harness, never leave Nelvi permanently inert.
    failsafe = window.setTimeout(release, 5000);
    return release;
  }

  private versionLabel(update: NelviPreparedPwaUpdate): string {
    return update.version || update.hash.slice(0, 12);
  }

  private message(error: unknown): string {
    return error instanceof Error ? error.message : String(error || this.locale.t('update.genericFailed'));
  }
}
