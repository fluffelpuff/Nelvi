import { computed, Injectable, signal } from '@angular/core';
import { NelviProtocolError, NelviWebSocketService } from './nelvi-websocket.service';
import { NelviLocaleService } from './nelvi-locale.service';
import {
  NelviRecoveryApplyRequest,
  NelviRecoveryApplyResult,
  NelviRecoveryProviderMutation,
  NelviRecoveryProviderState,
  NelviRecoverySyncState,
  NelviWorkspaceCheckpoint,
  NelviWorkspaceRecoverySnapshot
} from './nelvi-workspace.models';

export interface NelviRecoveryProvider<T = unknown> {
  id: string;
  kind: string;
  schemaVersion: number;
  snapshot: () => T;
}

export interface NelviRecoveryProviderHandle {
  readonly id: string;
  changed(): void;
  flush(): Promise<void>;
  unregister(): void;
}

interface RecoveryBatch {
  readonly sessionId: string;
  readonly leaseGeneration: number;
  readonly mutationId: string;
  readonly expectedRevision: number;
  readonly providerIds: readonly string[];
  readonly providers: readonly NelviRecoveryProviderMutation[];
}

const DEFAULT_DEBOUNCE_MS = 250;
const RECOVERY_BATCH_MAX_PROVIDERS = 32;
const RECOVERY_BATCH_MAX_BYTES = 512 * 1024;

/**
 * RC7.5 event-driven frontend recovery coordinator.
 *
 * Providers only report recoverable state changes. This service owns batching,
 * revision tracking, retry/idempotency and transport. Domain dirty/save state is
 * deliberately not part of this service.
 */
@Injectable({ providedIn: 'root' })
export class NelviRecoveryStateService {
  readonly syncState = signal<NelviRecoverySyncState>('synced');
  readonly serverRevision = signal<number | null>(null);
  readonly checkpointRevision = signal<number | null>(null);
  readonly lastError = signal<string>('');
  readonly providerStates = signal<Readonly<Record<string, NelviRecoverySyncState>>>({});
  readonly pendingCount = computed(() => Object.values(this.providerStates()).filter(state => state === 'pending' || state === 'failed').length);

  private readonly providers = new Map<string, NelviRecoveryProvider>();
  private readonly pending = new Set<string>();
  private readonly remoteProviders = new Map<string, NelviRecoveryProviderState>();
  private readonly ownershipBlockedProviders = new Set<string>();
  private activeSessionId = '';
  private activeLeaseGeneration = 0;
  private debounceTimer: number | null = null;
  private drainPromise: Promise<void> | null = null;
  private retryBatch: RecoveryBatch | null = null;
  private baselinePromise: Promise<void> | null = null;
  private retryAttempt = 0;

  constructor(private readonly websocket: NelviWebSocketService, private readonly locale: NelviLocaleService) {
    this.websocket.onConnection(state => {
      if (state !== 'connected') return;
      this.alignWorkspace();
      if (this.retryBatch || this.pending.size) this.schedule(0);
    });
    this.websocket.onWelcome(() => this.alignWorkspace());
  }

  registerProvider<T>(provider: NelviRecoveryProvider<T>): NelviRecoveryProviderHandle {
    const id = String(provider.id || '').trim();
    const kind = String(provider.kind || '').trim();
    const schemaVersion = Number(provider.schemaVersion || 0);
    if (!id) throw new Error('Recovery provider requires a stable id.');
    if (!kind) throw new Error(`Recovery provider '${id}' requires a kind.`);
    if (!Number.isSafeInteger(schemaVersion) || schemaVersion <= 0) throw new Error(`Recovery provider '${id}' requires a positive schemaVersion.`);
    if (this.providers.has(id)) throw new Error(`Recovery provider '${id}' is already registered.`);
    const normalized: NelviRecoveryProvider<T> = { ...provider, id, kind, schemaVersion };
    this.providers.set(id, normalized as NelviRecoveryProvider);
    this.setProviderState(id, 'synced');
    return {
      id,
      changed: () => this.markChanged(id),
      flush: async () => {
        this.markChanged(id);
        await this.flush();
      },
      unregister: () => this.unregisterProvider(id)
    };
  }

  markChanged(providerId: string): void {
    const id = String(providerId || '').trim();
    if (!this.providers.has(id)) return;
    this.alignWorkspace();
    if (this.ownershipBlockedProviders.has(id)) {
      this.setProviderState(id, 'failed');
      this.syncState.set('failed');
      if (!this.lastError()) this.lastError.set(this.ownershipChangeMessage());
      return;
    }
    this.pending.add(id);
    this.lastError.set('');
    this.setProviderState(id, 'pending');
    if (!this.retryBatch) this.syncState.set('pending');
    this.schedule(DEFAULT_DEBOUNCE_MS);
  }

  /** Establish the durable revision baseline for the currently attached workspace. */
  async prepare(): Promise<void> {
    this.alignWorkspace();
    await this.ensureBaseline();
    if (this.retryBatch || this.pending.size) this.schedule(0);
  }

  /** Flush is a barrier for all changes known to the coordinator at this point. */
  async flush(): Promise<void> {
    this.clearDebounce();
    await this.drain(true);
  }

  /**
   * Force a complete provider snapshot and persist a server-side revision
   * barrier. If state changes while the checkpoint RPC is in flight, repeat the
   * cycle so the returned checkpoint is quiescent.
   */
  async checkpoint(): Promise<NelviWorkspaceCheckpoint | null> {
    if (!this.websocket.workspaceLease()) {
      if (this.pending.size || this.retryBatch || this.syncState() !== 'synced') {
        throw new Error(this.locale.t('recovery.checkpointLeaseMissingPending'));
      }
      this.checkpointRevision.set(null);
      return null;
    }
    const maxAttempts = 3;
    for (let attempt = 0; attempt < maxAttempts; attempt += 1) {
      this.queueAllProviders();
      await this.flush();
      if (this.syncState() === 'failed') throw new Error(this.lastError() || this.locale.t('recovery.syncFailed'));
      await this.ensureBaseline();

      const lease = this.websocket.workspaceLease();
      const revision = this.serverRevision();
      if (!lease || revision === null) throw new Error(this.locale.t('recovery.checkpointLeaseRequired'));

      let checkpoint: NelviWorkspaceCheckpoint;
      try {
        checkpoint = await this.websocket.request<NelviWorkspaceCheckpoint>('workspace.recovery.checkpoint', {
          expectedRevision: revision
        }, { timeoutMs: 30_000 });
      } catch (error) {
        if (error instanceof NelviProtocolError && error.code === 'WORKSPACE_REVISION_CONFLICT') {
          this.serverRevision.set(null);
          this.checkpointRevision.set(null);
          this.remoteProviders.clear();
          await this.ensureBaseline();
          continue;
        }
        throw error;
      }
      const currentLease = this.websocket.workspaceLease();
      if (!currentLease || currentLease.sessionId !== lease.sessionId || currentLease.generation !== lease.generation) {
        this.alignWorkspace();
        throw new Error(this.locale.t('recovery.checkpointOwnershipChanged'));
      }
      this.serverRevision.set(checkpoint.revision);
      this.checkpointRevision.set(checkpoint.checkpointRevision);

      // A provider may have changed while the checkpoint RPC was in flight. In
      // that case repeat from a fresh all-provider snapshot instead of claiming
      // a barrier that does not include the newest local state.
      if (!this.pending.size && !this.retryBatch && this.syncState() === 'synced') return checkpoint;
    }
    throw new Error(this.locale.t('recovery.checkpointStateChanged'));
  }

  /** Re-queue providers that are currently failed so an explicit destructive-action retry can make progress. */
  retryFailed(providerIds?: readonly string[]): void {
    const filter = providerIds ? new Set(providerIds.map(id => String(id || '').trim()).filter(Boolean)) : null;
    const states = this.providerStates();
    let changed = false;
    for (const [id, state] of Object.entries(states)) {
      if (state !== 'failed' || !this.providers.has(id) || this.ownershipBlockedProviders.has(id) || (filter && !filter.has(id))) continue;
      this.pending.add(id);
      this.setProviderState(id, 'pending');
      changed = true;
    }
    if (changed) {
      this.lastError.set('');
      this.syncState.set('pending');
      this.retryAttempt = 0;
    }
  }

  /** Latest durable provider payload observed while establishing the revision baseline. */
  remoteProvider<T = unknown>(providerId: string): NelviRecoveryProviderState<T> | undefined {
    return this.remoteProviders.get(providerId) as NelviRecoveryProviderState<T> | undefined;
  }

  reset(): void {
    this.clearDebounce();
    this.pending.clear();
    this.retryBatch = null;
    this.baselinePromise = null;
    this.retryAttempt = 0;
    this.remoteProviders.clear();
    this.ownershipBlockedProviders.clear();
    this.activeSessionId = '';
    this.activeLeaseGeneration = 0;
    this.serverRevision.set(null);
    this.checkpointRevision.set(null);
    this.lastError.set('');
    const states: Record<string, NelviRecoverySyncState> = {};
    for (const id of this.providers.keys()) states[id] = 'synced';
    this.providerStates.set(states);
    this.syncState.set('synced');
  }

  private unregisterProvider(id: string): void {
    this.providers.delete(id);
    this.pending.delete(id);
    this.ownershipBlockedProviders.delete(id);
    if (this.retryBatch?.providerIds.includes(id)) {
      const remaining = this.retryBatch.providerIds.filter(providerId => providerId !== id && this.providers.has(providerId));
      for (const providerId of remaining) this.pending.add(providerId);
      this.retryBatch = null;
    }
    const states = { ...this.providerStates() } as Record<string, NelviRecoverySyncState>;
    delete states[id];
    this.providerStates.set(states);
    this.refreshOverallState();
  }

  private schedule(delayMs: number): void {
    if (this.debounceTimer !== null) window.clearTimeout(this.debounceTimer);
    this.debounceTimer = window.setTimeout(() => {
      this.debounceTimer = null;
      void this.drain(false).catch(() => undefined);
    }, Math.max(0, delayMs));
  }

  private scheduleRetry(): void {
    if (this.websocket.state() !== 'connected') return;
    this.retryAttempt += 1;
    const delay = Math.min(15_000, 1000 * 2 ** Math.min(this.retryAttempt - 1, 4));
    this.schedule(delay);
  }

  private clearDebounce(): void {
    if (this.debounceTimer !== null) window.clearTimeout(this.debounceTimer);
    this.debounceTimer = null;
  }

  private async drain(explicit: boolean): Promise<void> {
    if (this.drainPromise) {
      await this.drainPromise;
      if (!this.pending.size && !this.retryBatch) return;
    }
    const run = this.runDrain(explicit);
    this.drainPromise = run;
    try {
      await run;
    } finally {
      if (this.drainPromise === run) this.drainPromise = null;
    }
  }

  private async runDrain(explicit: boolean): Promise<void> {
    let revisionRebases = 0;
    this.alignWorkspace();
    if (!this.websocket.workspaceLease()) {
      if (!this.pending.size && !this.retryBatch) return;
      const error = new Error(this.locale.t('recovery.syncLeaseRequired'));
      this.fail(error, this.retryBatch?.providerIds || [...this.pending]);
      if (explicit) throw error;
      return;
    }

    try {
      await this.ensureBaseline();
      while (this.retryBatch || this.pending.size) {
        const batch = this.retryBatch || this.createBatch();
        if (!batch) break;
        this.retryBatch = batch;
        for (const id of batch.providerIds) this.setProviderState(id, 'syncing');
        this.syncState.set('syncing');

        try {
          const result = await this.websocket.request<NelviRecoveryApplyResult>('workspace.recovery.apply', {
            expectedRevision: batch.expectedRevision,
            mutationId: batch.mutationId,
            providers: batch.providers
          } satisfies NelviRecoveryApplyRequest, { timeoutMs: 30_000 });
          if (!this.batchStillOwned(batch)) {
            this.alignWorkspace();
            return;
          }
          this.serverRevision.set(result.revision);
          this.retryBatch = null;
          this.retryAttempt = 0;
          const updatedAt = new Date().toISOString();
          for (const provider of batch.providers) {
            this.remoteProviders.set(provider.providerId, {
              providerId: provider.providerId,
              providerKind: provider.providerKind,
              schemaVersion: provider.schemaVersion,
              revision: result.revision,
              payload: this.cloneJson(provider.payload),
              updatedAt
            });
          }
          for (const id of batch.providerIds) {
            if (this.pending.has(id)) this.setProviderState(id, 'pending');
            else this.setProviderState(id, 'synced');
          }
          this.lastError.set('');
          this.refreshOverallState();
        } catch (error) {
          if (!this.batchStillOwned(batch)) {
            this.alignWorkspace();
            return;
          }
          if (error instanceof NelviProtocolError && error.code === 'WORKSPACE_REVISION_CONFLICT' && revisionRebases < 1) {
            revisionRebases += 1;
            for (const id of batch.providerIds) if (this.providers.has(id)) this.pending.add(id);
            this.retryBatch = null;
            this.serverRevision.set(null);
            this.remoteProviders.clear();
            await this.ensureBaseline();
            continue;
          }
          this.fail(error, batch.providerIds);
          if (this.isRetryable(error)) {
            if (explicit) throw error;
            this.scheduleRetry();
            return;
          }
          this.retryBatch = null;
          if (explicit) throw error;
          return;
        }
      }
      this.refreshOverallState();
    } catch (error) {
      const ids = this.retryBatch?.providerIds || [...this.pending];
      this.fail(error, ids);
      if (explicit) throw error;
      if (this.isRetryable(error)) this.scheduleRetry();
    }
  }

  private queueAllProviders(): void {
    this.alignWorkspace();
    for (const id of this.providers.keys()) {
      this.pending.add(id);
      this.setProviderState(id, 'pending');
    }
    if (this.pending.size) {
      this.lastError.set('');
      if (!this.retryBatch) this.syncState.set('pending');
    }
    this.clearDebounce();
  }

  private createBatch(): RecoveryBatch | null {
    const lease = this.websocket.workspaceLease();
    const revision = this.serverRevision();
    if (!lease || revision === null) return null;
    const ids = [...this.pending].filter(id => this.providers.has(id));
    if (!ids.length) return null;

    const mutations: NelviRecoveryProviderMutation[] = [];
    const includedIds: string[] = [];
    let payloadBytes = 0;
    for (const id of ids) {
      const provider = this.providers.get(id);
      if (!provider) continue;
      try {
        const encoded = JSON.stringify(provider.snapshot());
        if (encoded === undefined) throw new Error(`Recovery provider '${id}' payload must be JSON-serializable.`);
        const mutation: NelviRecoveryProviderMutation = {
          providerId: provider.id,
          providerKind: provider.kind,
          schemaVersion: provider.schemaVersion,
          payload: JSON.parse(encoded) as unknown
        };

        // changed() is intentionally cheap and may be emitted redundantly by UI
        // boundaries. Compare against the last durable provider baseline before
        // creating a server mutation so semantic no-ops do not advance the
        // workspace revision or write PostgreSQL/Local recovery state.
        if (this.providerMatchesRemote(mutation, encoded)) {
          this.pending.delete(id);
          this.setProviderState(id, 'synced');
          continue;
        }

        const bytes = this.utf8Bytes(encoded);
        const batchFull = mutations.length >= RECOVERY_BATCH_MAX_PROVIDERS || (mutations.length > 0 && payloadBytes + bytes > RECOVERY_BATCH_MAX_BYTES);
        if (batchFull) break;
        mutations.push(mutation);
        includedIds.push(id);
        payloadBytes += bytes;
      } catch (error) {
        // A broken provider snapshot must fail once, not remain pending and spin
        // through the single-flight drain loop indefinitely.
        this.pending.delete(id);
        this.fail(error, [id]);
      }
    }
    for (const id of includedIds) this.pending.delete(id);
    if (!mutations.length) return null;
    return {
      sessionId: lease.sessionId,
      leaseGeneration: lease.generation,
      mutationId: this.nextMutationId(),
      expectedRevision: revision,
      providerIds: includedIds,
      providers: mutations
    };
  }

  private providerMatchesRemote(mutation: NelviRecoveryProviderMutation, encodedPayload: string): boolean {
    const remote = this.remoteProviders.get(mutation.providerId);
    if (!remote || remote.providerKind !== mutation.providerKind || remote.schemaVersion !== mutation.schemaVersion) return false;
    try {
      return JSON.stringify(remote.payload) === encodedPayload;
    } catch {
      return false;
    }
  }

  private utf8Bytes(value: string): number {
    return typeof TextEncoder !== 'undefined' ? new TextEncoder().encode(value).byteLength : value.length;
  }

  private async ensureBaseline(): Promise<void> {
    const lease = this.websocket.workspaceLease();
    if (!lease) throw new Error(this.locale.t('recovery.baselineLeaseRequired'));
    if (this.activeSessionId === lease.sessionId && this.activeLeaseGeneration === lease.generation && this.serverRevision() !== null) return;
    if (this.baselinePromise) return this.baselinePromise;

    const sessionId = lease.sessionId;
    const leaseGeneration = lease.generation;
    const load = (async () => {
      const snapshot = await this.websocket.request<NelviWorkspaceRecoverySnapshot>('workspace.recovery.snapshot');
      const currentLease = this.websocket.workspaceLease();
      if (!currentLease || currentLease.sessionId !== sessionId || currentLease.generation !== leaseGeneration) {
        this.alignWorkspace();
        throw new Error(this.locale.t('recovery.baselineOwnershipChanged'));
      }
      this.activeSessionId = sessionId;
      this.activeLeaseGeneration = leaseGeneration;
      this.serverRevision.set(snapshot.session.revision);
      this.checkpointRevision.set(snapshot.session.checkpointRevision);
      this.remoteProviders.clear();
      for (const provider of snapshot.providers || []) this.remoteProviders.set(provider.providerId, provider);
    })();
    this.baselinePromise = load;
    try {
      await load;
    } finally {
      if (this.baselinePromise === load) this.baselinePromise = null;
    }
  }

  private alignWorkspace(): void {
    const lease = this.websocket.workspaceLease();
    const sessionId = lease?.sessionId || '';
    const generation = lease?.generation || 0;
    if (sessionId === this.activeSessionId && generation === this.activeLeaseGeneration) return;
    if (!this.activeSessionId && this.activeLeaseGeneration === 0 && this.serverRevision() === null && !sessionId) return;

    const sameSessionNewGeneration = !!sessionId && sessionId === this.activeSessionId && this.activeLeaseGeneration > 0 && generation > 0 && generation !== this.activeLeaseGeneration;
    const affected = sameSessionNewGeneration
      ? new Set<string>([...this.pending, ...(this.retryBatch?.providerIds || [])].filter(id => this.providers.has(id)))
      : new Set<string>();

    this.clearDebounce();
    this.pending.clear();
    this.retryBatch = null;
    this.baselinePromise = null;
    this.retryAttempt = 0;
    this.remoteProviders.clear();
    this.activeSessionId = sessionId;
    this.activeLeaseGeneration = generation;
    this.serverRevision.set(null);
    this.checkpointRevision.set(null);

    // A new fencing generation for the same durable session can only be issued
    // after the previous lease expired. Another client may have owned and
    // modified the session in between. Never carry unsent/retry state across
    // that boundary automatically; doing so could overwrite newer recovery.
    if (sameSessionNewGeneration && (affected.size || this.ownershipBlockedProviders.size)) {
      for (const id of affected) this.ownershipBlockedProviders.add(id);
      const states: Record<string, NelviRecoverySyncState> = {};
      for (const id of this.providers.keys()) states[id] = this.ownershipBlockedProviders.has(id) ? 'failed' : 'synced';
      this.providerStates.set(states);
      this.lastError.set(this.ownershipChangeMessage());
      this.syncState.set('failed');
      return;
    }

    if (!sameSessionNewGeneration) this.ownershipBlockedProviders.clear();
    this.lastError.set('');
    const states: Record<string, NelviRecoverySyncState> = {};
    for (const id of this.providers.keys()) states[id] = this.ownershipBlockedProviders.has(id) ? 'failed' : 'synced';
    this.providerStates.set(states);
    this.refreshOverallState();
  }

  private batchStillOwned(batch: RecoveryBatch): boolean {
    const lease = this.websocket.workspaceLease();
    return !!lease && lease.sessionId === batch.sessionId && lease.generation === batch.leaseGeneration;
  }

  private ownershipChangeMessage(): string {
    // RC7.14 fail-closed invariant: old-epoch recovery is nicht automatisch in die neue Ownership übernommen.
    return this.locale.t('recovery.ownershipChanged');
  }

  private fail(error: unknown, providerIds: readonly string[]): void {
    const message = error instanceof Error ? error.message : String(error || this.locale.t('recovery.syncFailed'));
    this.lastError.set(message);
    for (const id of providerIds) {
      if (this.providers.has(id)) this.setProviderState(id, 'failed');
    }
    this.syncState.set('failed');
  }

  private refreshOverallState(): void {
    if (this.retryBatch) {
      this.syncState.set(this.providerStates()[this.retryBatch.providerIds[0] || ''] === 'failed' ? 'failed' : 'syncing');
      return;
    }
    const values = Object.values(this.providerStates());
    if (values.includes('failed')) this.syncState.set('failed');
    else if (values.includes('syncing')) this.syncState.set('syncing');
    else if (values.includes('pending') || this.pending.size) this.syncState.set('pending');
    else this.syncState.set('synced');
  }

  private setProviderState(id: string, state: NelviRecoverySyncState): void {
    if (this.providerStates()[id] === state) return;
    this.providerStates.update(current => ({ ...current, [id]: state }));
  }

  private isRetryable(error: unknown): boolean {
    return error instanceof NelviProtocolError ? error.retryable : this.websocket.state() !== 'connected';
  }

  private cloneJson<T>(value: T): T {
    const encoded = JSON.stringify(value);
    if (encoded === undefined) throw new Error('Recovery provider payload must be JSON-serializable.');
    return JSON.parse(encoded) as T;
  }

  private nextMutationId(): string {
    const random = globalThis.crypto?.randomUUID?.() || `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
    return `recovery-${random}`;
  }
}
