import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.2 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const manager = read('backend/internal/workspace/lease_manager.go');
const contracts = read('backend/internal/workspace/contracts.go');
const local = read('backend/internal/workspace/local.go');
const postgres = read('backend/internal/postgresstate/workspace.go');
const config = read('backend/internal/config/config.go');
const server = read('backend/internal/server/server.go');

expect(manager.includes('type LeaseManager struct'), 'Core lease manager missing');
expect(manager.includes('RenewIfDue'), 'event-driven lease renewal gate missing');
expect(!manager.includes('time.NewTicker'), 'workspace lease manager must not create a polling/heartbeat ticker');
expect(manager.includes('Generation       uint64'), 'lease grant fencing generation missing');
expect(manager.includes('m.store.RenewLease'), 'generation-protected reattach/renew path missing');
expect(manager.includes('m.store.AcquireLease'), 'fresh acquisition path missing');
expect(contracts.includes('ErrLeaseGenerationExhausted'), 'generation exhaustion must fail closed');
expect(local.includes('return Session{}, ErrLeaseHeld') && !local.includes('Reattach/reconnect by the same client keeps'), 'local store must not reattach from clientInstanceId alone');
expect(postgres.includes('FOR UPDATE'), 'PostgreSQL workspace ownership must use row-level serialization');
expect(postgres.includes('workspace.MaxLeaseGeneration'), 'PostgreSQL generation must not wrap or exceed BIGINT');
expect(config.includes('NELVI_WORKSPACE_LEASE_TTL'), 'workspace lease TTL config missing');
expect(config.includes('NELVI_WORKSPACE_LEASE_RENEW_BEFORE'), 'workspace lease renewal window config missing');
expect(server.includes('workspaceLeases      *workspace.LeaseManager'), 'lease manager not owned by Nelvi Core');
expect(server.includes('workspace.NewLeaseManager'), 'lease manager not initialized in composition');

console.log('RC7.2 workspace lease contract OK');
