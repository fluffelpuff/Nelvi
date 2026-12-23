import fs from 'node:fs';
import assert from 'node:assert/strict';

const read = name => fs.readFileSync(name, 'utf8');
const cfg = read('backend/internal/config/config.go');
const server = read('backend/internal/server/server.go');
const handlers = read('backend/internal/server/workspace_sessions.go');
const local = read('backend/internal/workspace/local.go');
const pg = read('backend/internal/postgresstate/workspace.go');
const manager = read('backend/internal/workspace/lease_manager.go');
const docs = read('../docs/public/CONFIGURATION.md');
const tests = read('backend/internal/workspace/lifecycle_test.go');
const env = read('../.env.example');

for (const [name, condition] of [
  ['development env parity', ['NELVI_WS_HEARTBEAT_INTERVAL=30s','NELVI_WORKSPACE_LEASE_TTL=120s','NELVI_WORKSPACE_RECOVERY_RETENTION=24h'].every(v => env.includes(v))],
  ['30s heartbeat default', cfg.includes('"NELVI_WS_HEARTBEAT_INTERVAL", 30*time.Second')],
  ['120s lease default', cfg.includes('defaultWorkspaceLeaseTTL := 120 * time.Second')],
  ['24h recovery retention', cfg.includes('"NELVI_WORKSPACE_RECOVERY_RETENTION", 24*time.Hour')],
  ['core startup + scheduled maintenance', server.includes('s.cleanupWorkspaceLifecycle()') && server.includes('workspaceTicker := time.NewTicker(30 * time.Second)')],
  ['local cleanup', local.includes('func (s *LocalStore) Cleanup(') && local.includes('os.RemoveAll(dir)')],
  ['PostgreSQL cleanup', pg.includes('func (b *Backend) Cleanup(') && pg.includes('DELETE FROM nelvi_workspace_sessions') && pg.includes('lease_expires_at<=$1')],
  ['reject expired restore attempts', manager.includes('RecoveryRetention') && manager.includes('ErrNotFound')],
  ['refresh lease on each heartbeat', manager.includes('func (m *LeaseManager) RenewOnHeartbeat(') && handlers.includes('s.workspaceLeases.RenewOnHeartbeat(')],
  ['exclude expired restore options', handlers.includes('session.UpdatedAt.After(now.Add(-s.cfg.WorkspaceRecoveryRetention))')],
  ['public operator documentation', docs.includes('120 Sekunden') && docs.includes('24 Stunden')],
  ['regression tests', tests.includes('TestLifecycleExpiresLeaseAt120SecondsAndFencesStaleOwner') && tests.includes('TestLifecycleKeepsRecoveryForOneDayThenDeletesProviders') && tests.includes('TestLifecycleRejectsExpiredRecoveryEvenBeforeCleanup')],
]) assert.ok(condition, `Workspace lifecycle contract violated: ${name}`);
console.log('OK Nelvi 1.0.0 workspace lifecycle: heartbeat, lease, retention, dual persistence, recovery and fencing contracts');
