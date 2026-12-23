import fs from 'node:fs';

const read = file => fs.readFileSync(file, 'utf8');
const must = (condition, message) => { if (!condition) throw new Error(message); };

const contracts = read('backend/internal/workspace/contracts.go');
const leaseManager = read('backend/internal/workspace/lease_manager.go');
const local = read('backend/internal/workspace/local.go');
const postgres = read('backend/internal/postgresstate/workspace.go');
const server = read('backend/internal/server/workspace_sessions.go');
const websocket = read('frontend/src/app/core/nelvi-websocket.service.ts');
const recovery = read('frontend/src/app/core/nelvi-recovery-state.service.ts');
const destructive = read('frontend/src/app/core/nelvi-destructive-action.service.ts');
const updates = read('frontend/src/app/core/nelvi-update-orchestrator.service.ts');

must(contracts.includes('type ReattachLeaseInput struct'), 'RC7.14: explicit lease reattach contract missing');
must(contracts.includes('ReattachLease(context.Context, ReattachLeaseInput)'), 'RC7.14: workspace store must expose atomic reattach');
must(leaseManager.includes('ConnectionID string    `json:"-"`'), 'RC7.14: lease grant must retain server-only connection fencing identity');
must(leaseManager.includes('m.store.ReattachLease'), 'RC7.14: reconnect must rotate ownership through ReattachLease');
must(leaseManager.includes('grant.ConnectionID != connectionID'), 'RC7.14: heartbeat renewal must reject stale websocket connection');

must(local.includes('func (s *LocalStore) ReattachLease'), 'RC7.14: Local workspace store reattach missing');
must(postgres.includes('func (b *Backend) ReattachLease'), 'RC7.14: PostgreSQL workspace reattach missing');
must(local.includes('leaseConnectionMatches(record.Session.Lease'), 'RC7.14: Local recovery/checkpoint paths must connection-fence writes');
must(postgres.includes('workspaceLeaseConnectionMatches(session.Lease'), 'RC7.14: PostgreSQL recovery/checkpoint paths must connection-fence writes');

must(server.includes('ConnectionID:     grant.ConnectionID'), 'RC7.14: server must inject concrete connection identity into workspace writes');
must(server.includes('func workspaceGrantOwnsSession'), 'RC7.14: current workspace reads need persisted ownership validation');
must(server.includes('lease.ConnectionID == grant.ConnectionID'), 'RC7.14: persisted lease and websocket grant must match connection identity');

must(/if \(this\.isTerminalWorkspaceError\(error\.code\)\) \{[\s\S]{0,300}?this\.clearWorkspaceLease\(\);[\s\S]{0,80}?pending\.reject\(error\);/.test(websocket), 'RC7.14: ordinary RPC fencing errors must clear stale browser grant');

must(recovery.includes('readonly leaseGeneration: number;'), 'RC7.14: recovery batches must carry lease generation epoch');
must(recovery.includes('private readonly ownershipBlockedProviders'), 'RC7.14: unsafe recovery carry-over must be blocked after ownership generation change');
must(recovery.includes('private batchStillOwned(batch: RecoveryBatch)'), 'RC7.14: stale async recovery ACK must verify current ownership epoch');
must(recovery.includes('currentLease.generation !== leaseGeneration'), 'RC7.14: baseline hydration must validate lease generation after async snapshot');
must(recovery.includes('sameSessionNewGeneration'), 'RC7.14: same-session generation change must be treated as a new fencing epoch');
must(recovery.includes('nicht automatisch in die neue Ownership übernommen'), 'RC7.14: unsent old-epoch recovery must fail closed');

must(destructive.includes('private unloadBypassArmed = false'), 'RC7.14: controlled unload bypass must be one-shot');
must(!destructive.includes('unloadBypassUntil'), 'RC7.14: time-window unload bypass must be removed');
must(destructive.includes('this.unloadBypassArmed = false;'), 'RC7.14: beforeunload must consume the bypass');

must(updates.includes('private freezeUserInput(): () => void'), 'RC7.14: final PWA activation needs an input-quiescence barrier');
must(updates.includes("root.setAttribute('data-nelvi-update-finalizing', 'true')"), 'RC7.14: update finalization marker missing');
const checkpointAt = updates.indexOf('await this.recovery.checkpoint();', updates.indexOf('private async activateAndReload'));
const activateAt = updates.indexOf('await this.pwa.activatePreparedUpdate(update.hash)', updates.indexOf('private async activateAndReload'));
must(checkpointAt >= 0 && activateAt > checkpointAt, 'RC7.14: final checkpoint must happen under quiescence before SW activation');
const firstHash = updates.indexOf('this.assertPreparedHash(update.hash)', updates.indexOf('private async activateAndReload'));
const secondHash = updates.indexOf('this.assertPreparedHash(update.hash)', firstHash + 1);
must(firstHash >= 0 && secondHash > checkpointAt && secondHash < activateAt, 'RC7.14: prepared update hash must be revalidated after final checkpoint');

must(!recovery.includes('setInterval('), 'RC7.14: failure hardening must not add recovery polling');
must(!leaseManager.includes('time.NewTicker'), 'RC7.14: lease hardening must not add heartbeat/polling worker');

console.log('RC7.14 failure/race hardening contracts: OK');
