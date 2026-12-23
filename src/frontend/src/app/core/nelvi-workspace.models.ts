/** RC7 persistent-workspace contracts. Auth sessions and workspace sessions are separate identities. */
export type NelviWorkspaceSessionStatus = 'ACTIVE' | 'SUSPENDED' | 'ENDED';

export interface NelviWorkspaceLease {
  clientInstanceId: string;
  connectionId?: string;
  generation: number;
  expiresAt: string;
}

export interface NelviWorkspaceSession {
  accessScope?: string; // Opaque, not a client authorization claim.
  id: string;
  userId: string;
  organizationId?: string;
  status: NelviWorkspaceSessionStatus;
  revision: number;
  checkpointRevision: number;
  lease?: NelviWorkspaceLease;
  createdAt: string;
  updatedAt: string;
  endedAt?: string;
}

export interface NelviRecoveryProviderState<T = unknown> {
  providerId: string;
  providerKind: string;
  schemaVersion: number;
  revision: number;
  payload: T;
  updatedAt: string;
}

export interface NelviWorkspaceRecoverySnapshot {
  session: NelviWorkspaceSession;
  providers: readonly NelviRecoveryProviderState[];
}

export interface NelviWorkspaceLeaseGrant {
  sessionId: string;
  clientInstanceId: string;
  generation: number;
  expiresAt: string;
  renewAt: string;
}

export interface NelviWorkspaceAttachment {
  session: NelviWorkspaceSession;
  lease: NelviWorkspaceLeaseGrant;
  resumed?: boolean;
}

export interface NelviWorkspaceRestoreOption {
  id: string;
  status: NelviWorkspaceSessionStatus;
  revision: number;
  checkpointRevision: number;
  createdAt: string;
  updatedAt: string;
  leaseExpiresAt?: string;
  recoverable: boolean;
  locked: boolean;
}

export type NelviRecoverySyncState = 'synced' | 'pending' | 'syncing' | 'failed';
export type NelviDomainSaveState = 'clean' | 'dirty' | 'saving' | 'save-failed';

/**
 * Deliberately separate from recovery state. A context can be dirty while its
 * latest recovery representation is fully synchronized.
 */
export interface NelviUnsavedContextState {
  contextId: string;
  appInstanceId?: string;
  windowId?: string;
  label?: string;
  domain: NelviDomainSaveState;
  recovery: NelviRecoverySyncState;
  dirty: boolean;
  saving: boolean;
  saveFailed: boolean;
  canSave: boolean;
  recoveryProviderIds: readonly string[];
  lastError?: string;
}


export interface NelviRecoveryProviderMutation<T = unknown> {
  providerId: string;
  providerKind: string;
  schemaVersion: number;
  payload: T;
}

export interface NelviRecoveryApplyRequest {
  expectedRevision: number;
  mutationId: string;
  providers: readonly NelviRecoveryProviderMutation[];
}

export interface NelviRecoveryApplyResult {
  revision: number;
  replayed?: boolean;
}

export interface NelviWorkspaceCheckpoint {
  sessionId: string;
  revision: number;
  checkpointRevision: number;
  createdAt: string;
}
