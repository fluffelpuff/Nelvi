import { Injectable, OnDestroy, computed, signal } from '@angular/core';
import { SwUpdate, VersionEvent } from '@angular/service-worker';
import { NelviLocaleService } from './nelvi-locale.service';
import { Subscription } from 'rxjs';
import { NELVI_UI_VERSION } from '../nelvi-version';
import { nelviStartupDiagnostics } from './nelvi-startup-diagnostics';

export type NelviPwaUpdatePolicy = 'normal' | 'critical';
export type NelviPwaUpdatePhase = 'disabled' | 'idle' | 'checking' | 'downloading' | 'ready' | 'activating' | 'activated' | 'failed' | 'unrecoverable';

export interface NelviPreparedPwaUpdate {
  hash: string;
  version: string;
  policy: NelviPwaUpdatePolicy;
  appData: Record<string, unknown>;
  detectedAt: string;
  readyAt: string;
}

interface NelviUpdateAppData {
  nelvi?: {
    version?: unknown;
    updatePolicy?: unknown;
  };
}

/**
 * RC7.12/RC7.13 PWA update foundation and activation primitive.
 *
 * Angular's service worker owns version discovery/download. Nelvi only adds a
 * bounded, event-driven scheduling layer and exposes the prepared version to
 * the Core. It never reloads a version by itself. RC7.13 exposes activation
 * only as a primitive consumed after Dirty/Recovery/Checkpoint orchestration.
 */
@Injectable({ providedIn: 'root' })
export class NelviPwaUpdateService implements OnDestroy {
  static readonly MAX_CHECK_INTERVAL_MS = 30 * 60 * 1000;

  readonly enabled = signal(false);
  readonly phase = signal<NelviPwaUpdatePhase>('disabled');
  readonly preparedUpdate = signal<NelviPreparedPwaUpdate | null>(null);
  readonly lastCheckedAt = signal<string | null>(null);
  readonly lastSuccessfulCheckAt = signal<string | null>(null);
  readonly lastError = signal('');
  readonly updateReady = computed(() => this.preparedUpdate() !== null);
  readonly criticalUpdateReady = computed(() => this.preparedUpdate()?.policy === 'critical');

  private started = false;
  private timer: number | null = null;
  private checkInFlight: Promise<boolean> | null = null;
  private readonly subscriptions = new Subscription();

  constructor(private readonly swUpdate: SwUpdate, private readonly locale:NelviLocaleService) {}

  start(): void {
    if (this.started) return;
    this.started = true;
    this.enabled.set(this.swUpdate.isEnabled);
    if (!this.swUpdate.isEnabled) {
      nelviStartupDiagnostics.record('pwa.disabled');
      this.phase.set('disabled');
      return;
    }

    this.phase.set('idle');
    nelviStartupDiagnostics.record('pwa.started');
    this.subscriptions.add(this.swUpdate.versionUpdates.subscribe(event => this.handleVersionEvent(event)));
    this.subscriptions.add(this.swUpdate.unrecoverable.subscribe(event => {
      this.phase.set('unrecoverable');
      if(event.reason)console.warn('Nelvi PWA unrecoverable:',event.reason);
      this.lastError.set(this.locale.t('update.unrecoverableFallback'));
    }));

    // Explicit startup check. Angular also checks on navigations; the timeout
    // below only provides the requested upper bound while the session stays open.
    void this.checkNow('startup');
  }

  stop(): void {
    this.started = false;
    if (this.timer !== null) window.clearTimeout(this.timer);
    this.timer = null;
  }

  /**
   * Activate exactly the version Nelvi has already prepared. This method never
   * reloads the page; RC7.13 requires callers to pass the destructive-action /
   * checkpoint barrier first and to reload immediately after successful activation.
   */
  async activatePreparedUpdate(expectedHash?: string): Promise<boolean> {
    if (!this.swUpdate.isEnabled) return false;
    const prepared = this.preparedUpdate();
    if (!prepared) return false;
    if (expectedHash && prepared.hash !== expectedHash) {
      throw new Error(this.locale.t('update.prepareChanged'));
    }
    this.phase.set('activating');
    this.lastError.set('');
    try {
      const activated = await this.swUpdate.activateUpdate();
      if (!activated) {
        this.phase.set('ready');
        return false;
      }
      this.phase.set('activated');
      return true;
    } catch (error) {
      console.warn('Nelvi PWA activation failed:',error);
      const localized=new Error(this.locale.t('update.activationFailed'));
      this.lastError.set(localized.message);
      this.phase.set('ready');
      throw localized;
    }
  }

  async checkNow(_reason: 'startup' | 'scheduled' | 'manual' = 'manual'): Promise<boolean> {
    if (!this.swUpdate.isEnabled) return false;
    if (this.checkInFlight) return this.checkInFlight;

    if (!this.preparedUpdate()) this.phase.set('checking');
    this.lastCheckedAt.set(new Date().toISOString());
    nelviStartupDiagnostics.record('pwa.check.start');
    this.checkInFlight = this.swUpdate.checkForUpdate()
      .then(found => {
        nelviStartupDiagnostics.record('pwa.check.complete',{status:found?1:0});
        this.lastSuccessfulCheckAt.set(new Date().toISOString());
        this.lastError.set('');
        if (!found && !this.preparedUpdate()) this.phase.set('idle');
        return found;
      })
      .catch(error => {
        nelviStartupDiagnostics.record('pwa.check.failed',{code:'CHECK_FAILED'});
        console.warn('Nelvi PWA update check failed:',error);
        this.lastError.set(this.locale.t('update.checkFailed'));
        if (!this.preparedUpdate()) this.phase.set('failed');
        return false;
      })
      .finally(() => {
        this.checkInFlight = null;
        this.scheduleNextCheck();
      });
    return this.checkInFlight;
  }

  ngOnDestroy(): void {
    this.stop();
    this.subscriptions.unsubscribe();
  }

  private handleVersionEvent(event: VersionEvent): void {
    switch (event.type) {
      case 'VERSION_DETECTED':
        if (!this.preparedUpdate()) this.phase.set('downloading');
        break;
      case 'VERSION_READY': {
        const metadata = this.metadata(event.latestVersion.appData);
        const now = new Date().toISOString();
        // A freshly built service-worker hash is not a user-visible Nelvi update
        // when its release version is exactly the version already running. This
        // can happen after rebuilding/redeploying the same RC. Keep the update
        // notice quiet instead of asking the user to install the same version.
        if (this.isCurrentVersion(metadata.version)) {
          if (this.preparedUpdate()?.version === metadata.version) this.preparedUpdate.set(null);
          this.lastSuccessfulCheckAt.set(now);
          this.lastError.set('');
          if (!this.preparedUpdate()) this.phase.set('idle');
          break;
        }
        this.preparedUpdate.set({
          hash: event.latestVersion.hash,
          version: metadata.version,
          policy: metadata.policy,
          appData: metadata.appData,
          detectedAt: now,
          readyAt: now
        });
        this.phase.set('ready');
        this.lastError.set('');
        break;
      }
      case 'VERSION_INSTALLATION_FAILED':
        if(event.error)console.warn('Nelvi PWA installation failed:',event.error);
        this.lastError.set(this.locale.t('update.prepareFailed'));
        if (!this.preparedUpdate()) this.phase.set('failed');
        break;
      case 'NO_NEW_VERSION_DETECTED':
        this.lastSuccessfulCheckAt.set(new Date().toISOString());
        if (!this.preparedUpdate()) this.phase.set('idle');
        break;
    }
  }

  private isCurrentVersion(version: string): boolean {
    const candidate = version.trim();
    return candidate.length > 0 && candidate === NELVI_UI_VERSION;
  }

  private metadata(raw: object | undefined): { version: string; policy: NelviPwaUpdatePolicy; appData: Record<string, unknown> } {
    const appData = raw && typeof raw === 'object' ? raw as Record<string, unknown> : {};
    const nelvi = (appData as NelviUpdateAppData).nelvi;
    const version = typeof nelvi?.version === 'string' ? nelvi.version.trim().slice(0, 80) : '';
    const policy: NelviPwaUpdatePolicy = nelvi?.updatePolicy === 'critical' ? 'critical' : 'normal';
    return { version, policy, appData };
  }

  private scheduleNextCheck(): void {
    if (!this.started || !this.swUpdate.isEnabled) return;
    if (this.timer !== null) window.clearTimeout(this.timer);
    this.timer = window.setTimeout(() => {
      this.timer = null;
      void this.checkNow('scheduled');
    }, NelviPwaUpdateService.MAX_CHECK_INTERVAL_MS);
  }

}
