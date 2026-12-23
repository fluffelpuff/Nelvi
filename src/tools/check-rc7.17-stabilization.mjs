import { readFileSync, existsSync } from 'node:fs';

const read = p => readFileSync(p, 'utf8');
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const need = (s, t, m) => { if (!s.includes(t)) fail(m || `missing ${t}`); };
const forbid = (s, t, m) => { if (s.includes(t)) fail(m || `forbidden ${t}`); };

const version = read('../VERSION').trim();

for (const file of [
  '../.internal/documentation/archive/docs/RC7_STABILIZATION.md',
  'backend/internal/workspace/backup.go',
  'backend/internal/workspace/backup_local.go',
  'backend/internal/workspace/atomic_replace_windows.go',
  'backend/internal/postgresstate/workspace_backup.go',
]) {
  if (!existsSync(file)) fail(`RC7.17 stabilization artifact missing: ${file}`);
}

const pg = read('backend/internal/postgresstate/backend.go');
need(pg, 'ORDER BY version ASC', 'PostgreSQL migration startup must inspect complete ordered history');
need(pg, 'validateMigrationHistory(applied)', 'PostgreSQL migration history must be validated before migration');
need(pg, 'PostgreSQL schema migration history gap', 'migration history gaps must fail closed');

const backup = read('backend/internal/backup/backup.go');
need(backup, 'workspace/workspaces.json', 'Nelvi backup must include the portable workspace snapshot');
need(backup, 'NewWithWorkspace', 'backup manager must accept the existing workspace persistence port');
need(backup, 'RestoreWorkspaceBackup', 'restore must restore/reset workspace persistence');

const workspaceBackup = read('backend/internal/workspace/backup.go');
need(workspaceBackup, 'LastLeaseGeneration', 'workspace backup must preserve fencing history');
need(workspaceBackup, 'item.Session.Lease = nil', 'restored workspaces must not revive a live lease');
need(workspaceBackup, 'StatusSuspended', 'non-ended restored workspaces must be suspended');
forbid(workspaceBackup, 'ClientInstanceID string', 'portable workspace backup must not define a live client identity field');

const pgBackup = read('backend/internal/postgresstate/workspace_backup.go');
need(pgBackup, 'FOR SHARE', 'PostgreSQL workspace backup must stabilize session/provider reads');
need(pgBackup, 'DELETE FROM nelvi_workspace_sessions', 'workspace restore must replace the restored workspace set');

const local = read('backend/internal/workspace/backup_local.go');
need(local, 'recoverInterruptedLocalRestore', 'Local workspace store must recover interrupted restore swaps');
need(local, 'localRestoreStagePrefix', 'Local restore must be staged');
need(local, 'localRestoreOldPrefix', 'Local restore must retain previous complete tree during publication');

const windows = read('backend/internal/workspace/atomic_replace_windows.go');
need(windows, 'MoveFileExW', 'Windows local metadata replacement must use MoveFileExW');
need(windows, 'moveFileReplaceExisting|moveFileWriteThrough', 'Windows replacement must replace existing data and request write-through');

const localTests = read('backend/internal/workspace/local_test.go');
for (const token of [
  'TestLocalWorkspaceBackupRedactsLeaseAndRestoresGeneration',
  'TestOpenLocalRecoversInterruptedWorkspaceRestore',
  'TestOpenLocalUpgradeFromRC6LeavesLegacyStateUntouched',
  'TestLocalStoreLostAckReplaySurvivesReattachAndRestart',
]) need(localTests, token, `stabilization regression missing ${token}`);

const leaseTests = read('backend/internal/workspace/lease_manager_test.go');
need(leaseTests, 'TestLeaseManagerConcurrentMultiCoreClaimHasSingleWinner', 'concurrent multi-Core ownership race must be tested');

const backupTests = read('backend/internal/backup/backup_test.go');
need(backupTests, 'TestRestoreLegacyBackupWithoutWorkspaceEntryClearsRC7Workspaces', 'RC6 backup compatibility must be tested');

const docs = read('../.internal/documentation/archive/docs/RC7_STABILIZATION.md');
for (const token of ['RC6', 'workspace/workspaces.json', 'SUSPENDED', 'fencing', 'migration history']) {
  need(docs, token, `RC7.17 stabilization docs missing ${token}`);
}

console.log('RC7.17 stabilization contract OK');
