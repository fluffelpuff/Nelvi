import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.11 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const server = read('backend/internal/server/workspace_sessions.go');
const workspaceContracts = read('backend/internal/workspace/contracts.go');
const localStore = read('backend/internal/workspace/local.go');
const pgStore = read('backend/internal/postgresstate/workspace.go');
const models = read('frontend/src/app/core/nelvi-workspace.models.ts');
const recovery = read('frontend/src/app/core/nelvi-recovery-state.service.ts');
const destructive = read('frontend/src/app/core/nelvi-destructive-action.service.ts');

expect(workspaceContracts.includes('Checkpoint(context.Context, CheckpointInput) (Checkpoint, error)'), 'workspace persistence port lacks checkpoint primitive');
expect(localStore.includes('func (s *LocalStore) Checkpoint(') && localStore.includes('CheckpointRevision = record.Session.Revision'), 'local workspace store checkpoint is not durable');
expect(pgStore.includes('func (b *Backend) Checkpoint(') && pgStore.includes('SET checkpoint_revision=revision'), 'PostgreSQL workspace store checkpoint is not durable/atomic');

expect(server.includes('case "workspace.recovery.checkpoint":'), 'core checkpoint RPC missing');
expect(server.includes('checkpointClientWorkspaceRecovery('), 'server checkpoint orchestration missing');
expect(server.includes('ClientInstanceID: grant.ClientInstanceID') && server.includes('LeaseGeneration:  grant.Generation'), 'checkpoint ownership is not injected from server-side lease grant');
expect(server.includes('ExpectedRevision: expectedRevision'), 'checkpoint does not fence the expected recovery revision');
expect(server.includes('currentRevision') && server.includes('checkpointRevision'), 'checkpoint revision conflict lacks authoritative revision details');

expect(models.includes('export interface NelviWorkspaceCheckpoint'), 'frontend checkpoint contract missing');
expect(recovery.includes('readonly checkpointRevision = signal<number | null>(null);'), 'frontend durable checkpoint revision signal missing');
expect(recovery.includes('async checkpoint(): Promise<NelviWorkspaceCheckpoint | null>'), 'frontend checkpoint barrier missing');
expect(recovery.includes('this.queueAllProviders();'), 'checkpoint does not force a complete provider snapshot');
expect(recovery.includes('await this.flush();'), 'checkpoint does not drain the normal recovery pipeline first');
expect(recovery.includes("'workspace.recovery.checkpoint'"), 'frontend checkpoint RPC call missing');
expect(recovery.includes('expectedRevision: revision'), 'checkpoint request is not revision fenced');
expect(recovery.includes('if (!this.pending.size && !this.retryBatch && this.syncState() === \'synced\') return checkpoint;'), 'checkpoint can acknowledge while newer local state remains pending');
expect(recovery.includes('maxAttempts = 3'), 'checkpoint quiescence loop must fail closed instead of looping forever');
expect(recovery.includes("error.code === 'WORKSPACE_REVISION_CONFLICT'"), 'checkpoint does not recover from an authoritative revision conflict');
expect(!recovery.includes('setInterval('), 'checkpoint path must remain event-driven');

expect(destructive.includes('checkpointRequired = this.requiresCheckpoint(request.kind)'), 'destructive coordinator does not select checkpoint boundaries');
expect(destructive.includes('await this.recovery.checkpoint();'), 'workspace-wide destructive actions do not wait for the checkpoint ACK');
expect(destructive.includes("kind === 'reload'") && destructive.includes("kind === 'logout'") && destructive.includes("kind === 'organization-switch'") && destructive.includes("kind === 'session-end'") && destructive.includes("kind === 'critical-update'"), 'workspace-wide checkpoint action set incomplete');
expect(!destructive.match(/requiresCheckpoint[\s\S]{0,400}window-close/) && !destructive.match(/requiresCheckpoint[\s\S]{0,400}app-close/), 'window/app close must not create a full session checkpoint');
expect(destructive.includes("this.locale.t('destructive.checkpointFailedTitle')"), 'checkpoint failure is not surfaced fail-closed');


console.log('RC7.11 explicit session checkpoint contract OK');
