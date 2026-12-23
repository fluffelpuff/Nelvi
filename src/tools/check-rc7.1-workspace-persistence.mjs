import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.1 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const local = read('backend/internal/workspace/local.go');
const postgres = read('backend/internal/postgresstate/workspace.go');
const schema = read('backend/internal/postgresstate/backend.go');
const composition = read('backend/cmd/nelvi/persistence.go');
const infrastructure = read('backend/internal/server/infrastructure.go');

expect(local.includes('workspace-sessions'), 'dedicated local workspace directory missing');
expect(local.includes('ProviderHeads'), 'local crash-safe provider head metadata missing');
expect(!local.includes('persistMutationLocked'), 'workspace local store must not use monolithic state persistence');
expect(postgres.includes('var _ workspace.Store = (*Backend)(nil)'), 'PostgreSQL backend must implement workspace.Store');
expect(/SchemaVersion\s*=\s*[3-9][0-9]*/.test(schema) || schema.includes('SchemaVersion          = 2'), 'PostgreSQL schema must retain RC7.1 migration v2 or newer');
for (const table of ['nelvi_workspace_sessions', 'nelvi_workspace_recovery', 'nelvi_workspace_mutations']) {
  expect(schema.includes(table), `PostgreSQL workspace table ${table} missing`);
}
const projectionTables = schema.match(/func syncProjections[\s\S]*?tables := \[]string\{([^}]*)\}/)?.[1] ?? '';
expect(!projectionTables.includes('nelvi_workspace_'), 'workspace tables must not be part of monolithic projection sync');
expect(composition.includes('workspace.OpenLocal(cfg.DataDir)'), 'local workspace store is not wired at composition root');
expect(composition.includes('return s, backend, backend, nil'), 'PostgreSQL workspace store is not shared with the configured backend');
expect(infrastructure.includes('Workspace   workspace.Store'), 'workspace persistence port is not wired into server infrastructure');

console.log('RC7.1 workspace persistence contract OK');
