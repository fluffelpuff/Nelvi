import { computed, Injectable, signal } from '@angular/core';
import { NelviRecoveryStateService } from './nelvi-recovery-state.service';
import { NelviLocaleService } from './nelvi-locale.service';
import { NelviDomainSaveState, NelviRecoverySyncState, NelviUnsavedContextState } from './nelvi-workspace.models';

export interface NelviUnsavedChangesRegistration {
  contextId: string;
  appInstanceId?: string;
  windowId?: string;
  label?: string;
  recoveryProviderIds?: readonly string[];
  save?: () => void | Promise<void>;
}

export interface NelviUnsavedChangesHandle {
  readonly contextId: string;
  markDirty(): void;
  markClean(): void;
  markSaving(): void;
  markSaveFailed(error?: unknown): void;
  setRecoveryProviderIds(providerIds: readonly string[]): void;
  save(): Promise<void>;
  flushRecovery(): Promise<void>;
  unregister(): void;
}

interface UnsavedEntry {
  readonly contextId: string;
  readonly appInstanceId?: string;
  readonly windowId?: string;
  readonly label?: string;
  readonly save?: () => void | Promise<void>;
  recoveryProviderIds: string[];
  domain: NelviDomainSaveState;
  dirtyGeneration: number;
  lastError: string;
  savePromise: Promise<void> | null;
}

/**
 * RC7.9 central domain-unsaved registry.
 *
 * This service intentionally never infers domain cleanliness from recovery ACKs.
 * Recovery state is only joined into the read model so destructive-action UX can
 * distinguish e.g. "dirty + recovery synced" from "dirty + recovery pending".
 */
@Injectable({ providedIn: 'root' })
export class NelviUnsavedChangesService {
  private readonly entries = new Map<string, UnsavedEntry>();
  private readonly revision = signal(0);

  readonly contexts = computed<readonly NelviUnsavedContextState[]>(() => {
    this.revision();
    const recoveryStates = this.recovery.providerStates();
    return [...this.entries.values()]
      .map(entry => this.snapshot(entry, recoveryStates))
      .sort((a, b) => (a.label || a.contextId).localeCompare(b.label || b.contextId));
  });
  readonly dirtyContexts = computed(() => this.contexts().filter(context => context.domain !== 'clean'));
  readonly hasUnsavedChanges = computed(() => this.dirtyContexts().length > 0);
  readonly savingCount = computed(() => this.contexts().filter(context => context.domain === 'saving').length);
  readonly saveFailedCount = computed(() => this.contexts().filter(context => context.domain === 'save-failed').length);
  readonly recoveryPendingCount = computed(() => this.contexts().filter(context => context.recovery !== 'synced').length);

  constructor(private readonly recovery: NelviRecoveryStateService, private readonly locale: NelviLocaleService) {}

  register(registration: NelviUnsavedChangesRegistration): NelviUnsavedChangesHandle {
    const contextId = this.stableId(registration.contextId, 'contextId');
    if (this.entries.has(contextId)) throw new Error(this.locale.t('unsaved.contextExists',{id:contextId}));
    const entry: UnsavedEntry = {
      contextId,
      appInstanceId: this.optionalStableId(registration.appInstanceId, 'appInstanceId'),
      windowId: this.optionalStableId(registration.windowId, 'windowId'),
      label: String(registration.label || '').trim().slice(0, 180) || undefined,
      save: registration.save,
      recoveryProviderIds: this.providerIds(registration.recoveryProviderIds || []),
      domain: 'clean',
      dirtyGeneration: 0,
      lastError: '',
      savePromise: null
    };
    this.entries.set(contextId, entry);
    this.touch();

    let active = true;
    return {
      contextId,
      markDirty: () => { if (active) this.markDirty(contextId); },
      markClean: () => { if (active) this.markClean(contextId); },
      markSaving: () => { if (active) this.markSaving(contextId); },
      markSaveFailed: error => { if (active) this.markSaveFailed(contextId, error); },
      setRecoveryProviderIds: ids => { if (active) this.setRecoveryProviderIds(contextId, ids); },
      save: async () => { if (active) await this.save(contextId); },
      flushRecovery: async () => { if (active) await this.flushRecovery(); },
      unregister: () => {
        if (!active) return;
        active = false;
        this.unregister(contextId);
      }
    };
  }

  context(contextId: string): NelviUnsavedContextState | undefined {
    const entry = this.entries.get(String(contextId || '').trim());
    return entry ? this.snapshot(entry, this.recovery.providerStates()) : undefined;
  }

  markDirty(contextId: string): void {
    const entry = this.require(contextId);
    entry.dirtyGeneration += 1;
    entry.domain = 'dirty';
    entry.lastError = '';
    this.touch();
  }

  markClean(contextId: string): void {
    const entry = this.require(contextId);
    entry.domain = 'clean';
    entry.lastError = '';
    this.touch();
  }

  /** For apps that run their own save flow rather than using this service's save() wrapper. */
  markSaving(contextId: string): void {
    const entry = this.require(contextId);
    entry.domain = 'saving';
    entry.lastError = '';
    this.touch();
  }

  markSaveFailed(contextId: string, error?: unknown): void {
    const entry = this.require(contextId);
    entry.domain = 'save-failed';
    entry.lastError = this.message(error);
    this.touch();
  }

  setRecoveryProviderIds(contextId: string, providerIds: readonly string[]): void {
    const entry = this.require(contextId);
    entry.recoveryProviderIds = this.providerIds(providerIds);
    this.touch();
  }

  /**
   * Execute the app-owned domain save callback. A successful recovery sync is
   * irrelevant here. If new edits arrive while save() is in flight, the context
   * remains dirty after the older save completes.
   */
  async save(contextId: string): Promise<void> {
    const entry = this.require(contextId);
    if (entry.savePromise) return entry.savePromise;
    if (!entry.save) throw Object.assign(new Error(this.locale.t('unsaved.saveUnavailable',{context:entry.contextId})), { code: 'UNSAVED_SAVE_UNAVAILABLE' });
    if (entry.domain === 'clean') return;

    const saveGeneration = entry.dirtyGeneration;
    entry.domain = 'saving';
    entry.lastError = '';
    this.touch();

    const operation = Promise.resolve()
      .then(() => entry.save!())
      .then(() => {
        // Never erase edits that happened while the older domain save was running.
        entry.domain = entry.dirtyGeneration === saveGeneration ? 'clean' : 'dirty';
        entry.lastError = '';
        this.touch();
      })
      .catch(error => {
        entry.domain = 'save-failed';
        entry.lastError = this.message(error);
        this.touch();
        throw error;
      })
      .finally(() => {
        if (entry.savePromise === operation) entry.savePromise = null;
      });
    entry.savePromise = operation;
    return operation;
  }

  /** Best-effort save of every dirty context that explicitly provides save(). */
  async saveAll(contextIds?: readonly string[]): Promise<void> {
    const filter = contextIds ? new Set(contextIds.map(id => String(id || '').trim())) : null;
    const candidates = [...this.entries.values()].filter(entry => entry.domain !== 'clean' && !!entry.save && (!filter || filter.has(entry.contextId)));
    const failures: unknown[] = [];
    for (const entry of candidates) {
      try { await this.save(entry.contextId); } catch (error) { failures.push(error); }
    }
    if (failures.length) throw new AggregateError(failures, this.locale.t('unsaved.saveManyFailed', { count: failures.length }));
  }

  /** Recovery is a separate barrier; flushing it never marks a context clean. */
  async flushRecovery(): Promise<void> {
    await this.recovery.flush();
  }

  unregister(contextId: string): void {
    if (this.entries.delete(String(contextId || '').trim())) this.touch();
  }

  unregisterWindow(windowId: string): void {
    const id = String(windowId || '').trim();
    if (!id) return;
    let changed = false;
    for (const [contextId, entry] of [...this.entries]) if (entry.windowId === id) { this.entries.delete(contextId); changed = true; }
    if (changed) this.touch();
  }

  unregisterAppInstance(appInstanceId: string): void {
    const id = String(appInstanceId || '').trim();
    if (!id) return;
    let changed = false;
    for (const [contextId, entry] of [...this.entries]) if (entry.appInstanceId === id) { this.entries.delete(contextId); changed = true; }
    if (changed) this.touch();
  }

  reset(): void {
    if (!this.entries.size) return;
    this.entries.clear();
    this.touch();
  }

  private snapshot(entry: UnsavedEntry, recoveryStates: Readonly<Record<string, NelviRecoverySyncState>>): NelviUnsavedContextState {
    const recovery = this.aggregateRecovery(entry.recoveryProviderIds, recoveryStates);
    return {
      contextId: entry.contextId,
      appInstanceId: entry.appInstanceId,
      windowId: entry.windowId,
      label: entry.label,
      domain: entry.domain,
      recovery,
      dirty: entry.domain !== 'clean',
      saving: entry.domain === 'saving',
      saveFailed: entry.domain === 'save-failed',
      canSave: !!entry.save,
      recoveryProviderIds: [...entry.recoveryProviderIds],
      lastError: entry.lastError || undefined
    };
  }

  private aggregateRecovery(providerIds: readonly string[], states: Readonly<Record<string, NelviRecoverySyncState>>): NelviRecoverySyncState {
    if (!providerIds.length) return 'synced';
    const values = providerIds.map(id => states[id] || 'pending');
    if (values.includes('failed')) return 'failed';
    if (values.includes('syncing')) return 'syncing';
    if (values.includes('pending')) return 'pending';
    return 'synced';
  }

  private require(contextId: string): UnsavedEntry {
    const id = String(contextId || '').trim();
    const entry = this.entries.get(id);
    if (!entry) throw new Error(this.locale.t('unsaved.contextMissing',{id}));
    return entry;
  }

  private stableId(value: string | undefined, field: string): string {
    const id = String(value || '').trim();
    if (!id || id.length > 300 || !/^[A-Za-z0-9._:-]+$/.test(id)) throw new Error(this.locale.t('unsaved.idInvalid',{field}));
    return id;
  }

  private optionalStableId(value: string | undefined, field: string): string | undefined {
    const id = String(value || '').trim();
    return id ? this.stableId(id, field) : undefined;
  }

  private providerIds(values: readonly string[]): string[] {
    return [...new Set(values.map(value => this.stableId(String(value || ''), 'recoveryProviderId')))];
  }

  private message(error: unknown): string {
    if (error instanceof Error) return error.message;
    return String(error || this.locale.t('unsaved.saveFailed'));
  }

  private touch(): void { this.revision.update(value => value + 1); }
}
