import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.4 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const contracts = read('backend/internal/workspace/contracts.go');
const mutation = read('backend/internal/workspace/mutation.go');
const local = read('backend/internal/workspace/local.go');
const postgres = read('backend/internal/postgresstate/workspace.go');
const postgresBackend = read('backend/internal/postgresstate/backend.go');
const server = read('backend/internal/server/workspace_sessions.go');
const methods = read('backend/internal/server/method_registry.go');
const frontendModels = read('frontend/src/app/core/nelvi-workspace.models.ts');

expect(contracts.includes('ErrMutationConflict'), 'mutation-id/content conflict is not modeled');
expect(contracts.includes('ErrRevisionConflict'), 'optimistic revision conflict is not modeled');
expect(mutation.includes('func MutationDigest'), 'idempotency mutation digest missing');
expect(local.includes('MutationHashes'), 'local backend does not persist mutation digests');
expect(local.includes('ErrRevisionExhausted'), 'local backend does not fail closed on revision exhaustion');
expect(postgres.includes('request_hash'), 'PostgreSQL replay path does not bind mutationId to content');
const schemaMatch = postgresBackend.match(/SchemaVersion\s*=\s*(\d+)/);
expect(schemaMatch && Number(schemaMatch[1]) >= 3, 'PostgreSQL schema must include RC7.4 v3 or a newer schema');
expect(postgresBackend.includes('ALTER TABLE nelvi_workspace_mutations ADD COLUMN IF NOT EXISTS request_hash'), 'request_hash migration missing');
expect(server.includes('case "workspace.recovery.snapshot"'), 'recovery snapshot protocol method missing');
expect(server.includes('case "workspace.recovery.apply"'), 'recovery apply protocol method missing');
expect(server.includes('SessionID:        grant.SessionID'), 'server does not inject workspace id from the active lease grant');
expect(server.includes('LeaseGeneration:  grant.Generation'), 'server does not inject the fencing generation');
expect(methods.includes('{Name: "workspace.recovery.snapshot", ConsumerAllowed: true, ReadOnly: true, AppCallable: false}'), 'snapshot method must be core-only/read-only');
expect(methods.includes('{Name: "workspace.recovery.apply", ConsumerAllowed: true, AppCallable: false}'), 'apply method must be core-only');
expect(frontendModels.includes('NelviRecoveryApplyRequest'), 'frontend recovery transport contract missing');
expect(!server.includes('time.NewTicker'), 'recovery backend must not add a polling ticker');

console.log('RC7.4 recovery backend contract OK');
