import { readFileSync } from 'node:fs';

const read = p => readFileSync(p, 'utf8');
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const need = (s, t, m) => { if (!s.includes(t)) fail(m || `missing ${t}`); };
const forbid = (s, t, m) => { if (s.includes(t)) fail(m || `forbidden ${t}`); };


const recovery = read('frontend/src/app/core/nelvi-recovery-state.service.ts');
for (const token of [
  'RECOVERY_BATCH_MAX_PROVIDERS = 32',
  'RECOVERY_BATCH_MAX_BYTES = 512 * 1024',
  'providerMatchesRemote(',
  "this.pending.delete(id);",
  'payloadBytes + bytes > RECOVERY_BATCH_MAX_BYTES',
  'mutations.length >= RECOVERY_BATCH_MAX_PROVIDERS'
]) need(recovery, token, `Recovery performance contract missing ${token}`);
need(recovery, "JSON.stringify(remote.payload) === encodedPayload", 'semantic no-op suppression missing');
need(recovery, 'A broken provider snapshot must fail once', 'snapshot failure hot-loop guard missing');

const lease = read('backend/internal/workspace/lease_manager.go');
need(lease, 'UserID         string `json:"-"`', 'server-only lease user authorization context missing');
need(lease, 'OrganizationID string `json:"-"`', 'server-only lease organization context missing');
forbid(lease, 'time.NewTicker', 'Workspace lease manager must remain timer-free');

const sessions = read('backend/internal/server/workspace_sessions.go');
const applyStart = sessions.indexOf('func (s *Server) applyClientWorkspaceRecovery(');
const checkpointStart = sessions.indexOf('func (s *Server) checkpointClientWorkspaceRecovery(', applyStart);
const createStart = sessions.indexOf('func (s *Server) createClientWorkspace(', checkpointStart);
if (applyStart < 0 || checkpointStart < 0 || createStart < 0) fail('cannot isolate Workspace recovery server functions');
forbid(sessions.slice(applyStart, checkpointStart), 's.workspace.GetSession(', 'Recovery apply reintroduced redundant Workspace Store read');
forbid(sessions.slice(checkpointStart, createStart), 's.workspace.GetSession(', 'Checkpoint reintroduced redundant Workspace Store read');
for (const token of [
  'nelvi_workspace_recovery_batches_total',
  'nelvi_workspace_recovery_batch_providers',
  'nelvi_workspace_recovery_batch_bytes',
  'nelvi_workspace_lease_renewals_total'
]) need(sessions, token, `Workspace performance metric missing ${token}`);

const pg = read('backend/internal/postgresstate/workspace.go');
need(pg, 'workspaceMutationPruneEvery = 64', 'PostgreSQL mutation pruning cadence missing');
need(pg, 'if nextRevision%workspaceMutationPruneEvery == 0', 'PostgreSQL mutation prune still runs every Recovery commit');
need(pg, 'if session.CheckpointRevision != session.Revision', 'PostgreSQL redundant checkpoint write elision missing');

const local = read('backend/internal/workspace/local.go');
need(local, 'if record.Session.CheckpointRevision != record.Session.Revision', 'Local redundant checkpoint write elision missing');

const config = read('backend/internal/config/config.go');
need(config, 'workspaceLeaseTTL/3', 'default Workspace lease renewal window is not one-third TTL');
const server = read('backend/internal/server/server.go');
need(server, 'cfg.WorkspaceLeaseTTL / 3', 'server fallback Workspace lease renewal window is not one-third TTL');
const env = read('../.env.example');
need(env, 'NELVI_WORKSPACE_LEASE_RENEW_BEFORE=40s', 'documented default Workspace lease renewal window must be one-third of 120s TTL');

// RC7 performance work must retain the RC6.43/RC6.44 idle architecture.
const eventbus = read('backend/internal/eventbus/redis.go');
need(eventbus, '"BLOCK", strconv.FormatInt(block.Milliseconds(), 10)', 'Redis EventBus lost blocking read');
need(eventbus, 'nextClaimAt := time.Time{}', 'Redis EventBus auto-claim cadence guard missing');
const worker = read('backend/internal/worker/engine.go');
need(worker, 'e.queue.(interface{ ClaimBlocks() bool })', 'worker lost blocking Redis queue awareness');
forbid(worker, 'ticker := time.NewTicker(e.cfg.PollInterval)', 'worker polling ticker returned');

console.log('RC7.15 performance contract OK');
