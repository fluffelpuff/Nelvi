import { computed, Injectable, signal } from '@angular/core';
import { NelviDialogChoice, NelviDialogService } from '../shell/dialog/nelvi-dialog.service';
import { NelviRecoveryStateService } from './nelvi-recovery-state.service';
import { NelviUnsavedChangesService } from './nelvi-unsaved-changes.service';
import { NelviUnsavedContextState } from './nelvi-workspace.models';
import { NelviLocaleService } from './nelvi-locale.service';

export type NelviDestructiveActionKind =
  | 'window-close'
  | 'app-close'
  | 'logout'
  | 'reload'
  | 'organization-switch'
  | 'session-end'
  | 'navigation'
  | 'critical-update'
  | 'other';

export type NelviRecoveryFlushPolicy = 'never' | 'when-dirty' | 'always';

export interface NelviDestructiveActionScope {
  /** Exact context ids take precedence over identity filters. */
  contextIds?: readonly string[];
  appInstanceId?: string;
  windowId?: string;
  /** Include AppInstance-wide contexts in addition to a window scope. */
  includeAppInstanceContexts?: boolean;
}

export interface NelviDestructiveActionRequest {
  kind: NelviDestructiveActionKind;
  scope?: NelviDestructiveActionScope;
  title?: string;
  message?: string;
  actionLabel?: string;
  /** Preserve an explicit confirmation even when there is no dirty state. */
  confirmWhenClean?: boolean;
  flushRecovery?: NelviRecoveryFlushPolicy;
}

/**
 * RC7.10 shared guard for actions that can destroy an editing context.
 *
 * Domain save state and recovery state remain independent: choosing "without
 * saving" skips the app-owned domain save but still gives the recovery pipeline
 * a chance to durably flush the latest working state before workspace-wide
 * destructive actions continue.
 */
@Injectable({ providedIn: 'root' })
export class NelviDestructiveActionService {
  readonly busy = signal(false);
  readonly lastError = signal('');
  readonly browserUnloadRisk = computed(() => this.unsaved.hasUnsavedChanges() || this.recovery.syncState() !== 'synced');

  private activeRequest = false;
  private unloadBypassArmed = false;
  private unloadBypassTimer: number | null = null;

  constructor(
    private readonly unsaved: NelviUnsavedChangesService,
    private readonly recovery: NelviRecoveryStateService,
    private readonly dialogs: NelviDialogService,
    private readonly locale:NelviLocaleService
  ) {
    window.addEventListener('beforeunload', event => this.beforeUnload(event));
  }

  async guard(request: NelviDestructiveActionRequest): Promise<boolean> {
    if (this.activeRequest) return false;
    this.activeRequest = true;
    this.busy.set(true);
    this.lastError.set('');
    try {
      const flushPolicy = request.flushRecovery || 'when-dirty';
      let hadDirtyState = false;

      while (true) {
        const dirty = this.contexts(request.scope).filter(context => context.domain !== 'clean');
        if (!dirty.length) break;
        hadDirtyState = true;

        const decision = await this.askDirtyDecision(request, dirty);
        if (!decision) return false;
        if (decision === 'discard') break;

        try {
          await this.unsaved.saveAll(dirty.map(context => context.contextId));
          this.lastError.set('');
        } catch (error) {
          this.lastError.set(this.message(error));
          // Re-open the central decision with save-failed details. The user can
          // retry, explicitly continue without a domain save, or cancel.
        }
      }

      if (!hadDirtyState && request.confirmWhenClean) {
        const confirmed = await this.dialogs.confirmWithOptions(
          request.title || this.defaultTitle(request.kind),
          request.message || this.defaultCleanMessage(request.kind),
          { confirmLabel: request.actionLabel || this.defaultActionLabel(request.kind), cancelLabel: this.locale.t('common.cancel'), tone: this.dangerous(request.kind) ? 'danger' : 'default' }
        );
        if (!confirmed) return false;
      }

      const checkpointRequired = this.requiresCheckpoint(request.kind);
      if (checkpointRequired || flushPolicy === 'always' || (flushPolicy === 'when-dirty' && hadDirtyState)) {
        if (!(await this.flushRecoveryBarrier(request, checkpointRequired))) return false;
      }
      return true;
    } finally {
      this.busy.set(false);
      this.activeRequest = false;
    }
  }

  /** Controlled reload path for future shell/PWA callers. Manual browser reloads use beforeunload below. */
  async reloadPage(): Promise<boolean> {
    const allowed = await this.guard({
      kind: 'reload',
      title: this.locale.t('destructive.reloadTitle'),
      message: this.locale.t('destructive.reloadMessage'),
      actionLabel: this.locale.t('destructive.reloadAction'),
      flushRecovery: 'always'
    });
    if (!allowed) return false;
    this.allowNextUnload();
    window.location.reload();
    return true;
  }

  /** Used by the later critical-update flow after its own checkpoint barrier. */
  allowNextUnload(): void {
    this.unloadBypassArmed = true;
    if (this.unloadBypassTimer !== null) window.clearTimeout(this.unloadBypassTimer);
    // One-shot only: if navigation/reload does not actually happen, restore the
    // browser protection instead of leaving a ten-second unsafe window.
    this.unloadBypassTimer = window.setTimeout(() => {
      this.unloadBypassArmed = false;
      this.unloadBypassTimer = null;
    }, 3000);
  }

  private contexts(scope?: NelviDestructiveActionScope): readonly NelviUnsavedContextState[] {
    const contexts = this.unsaved.contexts();
    if (!scope) return contexts;

    const exact = new Set((scope.contextIds || []).map(id => String(id || '').trim()).filter(Boolean));
    if (exact.size) return contexts.filter(context => exact.has(context.contextId));

    const appInstanceId = String(scope.appInstanceId || '').trim();
    const windowId = String(scope.windowId || '').trim();
    if (windowId) {
      return contexts.filter(context => context.windowId === windowId || (
        !!scope.includeAppInstanceContexts && !!appInstanceId && context.appInstanceId === appInstanceId && !context.windowId
      ));
    }
    if (appInstanceId) return contexts.filter(context => context.appInstanceId === appInstanceId);
    return contexts;
  }

  private async askDirtyDecision(request: NelviDestructiveActionRequest, dirty: readonly NelviUnsavedContextState[]): Promise<'save' | 'discard' | null> {
    const canSave = dirty.some(context => context.canSave);
    const choices: NelviDialogChoice[] = [];
    if (canSave) {
      const saveable = dirty.filter(context => context.canSave).length;
      choices.push({
        id: 'save',
        label: this.locale.t('destructive.saveContinue'),
        description: saveable === dirty.length
          ? this.locale.t('destructive.saveAllDescription')
          : this.locale.t('destructive.saveSomeDescription',{saveable,total:dirty.length})
      });
    }
    choices.push({
      id: 'discard',
      label: this.locale.t('destructive.discardContinue'),
      description: this.locale.t('destructive.discardDescription')
    });

    const selected = await this.dialogs.choose(
      request.title || this.defaultTitle(request.kind),
      this.dirtyMessage(request, dirty),
      choices,
      { selectedId: canSave ? 'save' : 'discard', confirmLabel: request.actionLabel || this.locale.t('destructive.continue'), cancelLabel: this.locale.t('common.cancel'), tone: 'danger' }
    );
    return selected === 'save' || selected === 'discard' ? selected : null;
  }

  private dirtyMessage(request: NelviDestructiveActionRequest, dirty: readonly NelviUnsavedContextState[]): string {
    const labels = dirty.slice(0, 6).map(context => {
      const label = context.label || context.contextId;
      const domain = context.domain === 'saving' ? this.locale.t('destructive.domainSaving') : context.domain === 'save-failed' ? this.locale.t('destructive.domainSaveFailed') : this.locale.t('destructive.domainUnsaved');
      const recovery = context.recovery === 'synced' ? this.locale.t('destructive.recoverySynced') : context.recovery === 'failed' ? this.locale.t('destructive.recoveryFailed') : this.locale.t('destructive.recoveryPending');
      return `${label} (${domain}, ${recovery})`;
    });
    if (dirty.length > labels.length) labels.push(this.locale.t('destructive.more',{count:dirty.length-labels.length}));
    const error = this.lastError() ? `\n\n${this.locale.t('destructive.lastSaveError',{error:this.lastError()})}` : '';
    const intro = request.message || (dirty.length===1 ? this.locale.t('destructive.unsavedOne') : this.locale.t('destructive.unsavedMany',{count:dirty.length}));
    return `${intro}\n\n${labels.join('\n')}${error}`;
  }

  private async flushRecoveryBarrier(request: NelviDestructiveActionRequest, checkpointRequired: boolean): Promise<boolean> {
    while (true) {
      try {
        this.recovery.retryFailed();
        if (checkpointRequired) {
          await this.recovery.checkpoint();
        } else {
          await this.recovery.flush();
        }
        if (this.recovery.syncState() === 'failed') throw new Error(this.recovery.lastError() || this.locale.t('destructive.recoverySyncFailed'));
        this.lastError.set('');
        return true;
      } catch (error) {
        const message = this.message(error);
        this.lastError.set(message);
        const retry = await this.dialogs.confirmWithOptions(
          checkpointRequired ? this.locale.t('destructive.checkpointFailedTitle') : this.locale.t('destructive.recoverySaveFailedTitle'),
          `${message}\n\n${this.locale.t('destructive.notExecuted',{title:this.defaultTitle(request.kind)})}`,
          { confirmLabel: this.locale.t('destructive.retry'), cancelLabel: this.locale.t('common.cancel'), tone: 'danger' }
        );
        if (!retry) return false;
      }
    }
  }

  private requiresCheckpoint(kind: NelviDestructiveActionKind): boolean {
    return kind === 'reload' || kind === 'logout' || kind === 'organization-switch' || kind === 'session-end' || kind === 'critical-update';
  }

  private beforeUnload(event: BeforeUnloadEvent): void {
    if (this.unloadBypassArmed) {
      this.unloadBypassArmed = false;
      if (this.unloadBypassTimer !== null) window.clearTimeout(this.unloadBypassTimer);
      this.unloadBypassTimer = null;
      return;
    }
    if (!this.browserUnloadRisk()) return;
    event.preventDefault();
    event.returnValue = '';
  }

  private defaultTitle(kind: NelviDestructiveActionKind): string {
    switch (kind) {
      case 'window-close': return this.locale.t('destructive.windowCloseTitle');
      case 'app-close': return this.locale.t('destructive.appCloseTitle');
      case 'logout': return this.locale.t('destructive.logoutTitle');
      case 'reload': return this.locale.t('destructive.reloadTitle');
      case 'organization-switch': return this.locale.t('destructive.organizationSwitchTitle');
      case 'session-end': return this.locale.t('destructive.sessionEndTitle');
      case 'critical-update': return this.locale.t('destructive.criticalUpdateTitle');
      case 'navigation': return this.locale.t('destructive.navigationTitle');
      default: return this.locale.t('destructive.genericTitle');
    }
  }

  private defaultCleanMessage(kind: NelviDestructiveActionKind): string {
    switch (kind) {
      case 'logout': return this.locale.t('destructive.logoutCleanMessage');
      case 'session-end': return this.locale.t('destructive.sessionEndMessage');
      default: return this.locale.t('destructive.genericMessage');
    }
  }

  private defaultActionLabel(kind: NelviDestructiveActionKind): string {
    switch (kind) {
      case 'logout': return this.locale.t('start.logout');
      case 'reload': return this.locale.t('destructive.reloadAction');
      case 'window-close': return this.locale.t('common.close');
      case 'app-close': return this.locale.t('destructive.appCloseAction');
      case 'organization-switch': return this.locale.t('destructive.organizationSwitchAction');
      case 'session-end': return this.locale.t('destructive.sessionEndAction');
      default: return this.locale.t('destructive.continue');
    }
  }

  private dangerous(kind: NelviDestructiveActionKind): boolean {
    return kind === 'logout' || kind === 'session-end' || kind === 'app-close' || kind === 'window-close' || kind === 'critical-update';
  }

  private message(error: unknown): string {
    if (error instanceof AggregateError) return error.errors.map(item => this.message(item)).filter(Boolean).join('; ') || error.message;
    return error instanceof Error ? error.message : String(error || this.locale.t('destructive.unknownError'));
  }
}
