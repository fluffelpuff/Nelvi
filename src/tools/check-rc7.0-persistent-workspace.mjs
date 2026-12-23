import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.0 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const workspaceTypes = read('backend/internal/workspace/types.go');
const workspaceContracts = read('backend/internal/workspace/contracts.go');
const protocol = read('backend/internal/protocol/protocol.go');
const platform = read('frontend/src/app/core/nelvi-client-platform.service.ts');
const frontendModels = read('frontend/src/app/core/nelvi-workspace.models.ts');

expect(workspaceTypes.includes('type Session struct'), 'workspace Session domain type missing');
expect(workspaceTypes.includes('Generation       uint64'), 'lease fencing generation missing');
expect(workspaceTypes.includes('CheckpointRevision uint64'), 'checkpoint revision missing');
expect(!/dirty\s+bool/i.test(workspaceTypes), 'backend recovery domain must not contain dirty state');
expect(workspaceContracts.includes('ApplyRecovery(context.Context, ApplyInput)'), 'dedicated recovery store port missing');
expect(workspaceContracts.includes('AcquireLease(context.Context, AcquireLeaseInput)'), 'lease store port missing');
expect(protocol.includes('ClientInstanceID string `json:"clientInstanceId,omitempty"`'), 'protocol clientInstanceId missing');
expect(platform.includes("CLIENT_INSTANCE_KEY = 'nelvi.client.instanceId'"), 'client instance session key missing');
expect(platform.includes('sessionStorage.setItem(CLIENT_INSTANCE_KEY'), 'client instance identity must survive reload in sessionStorage');
expect(frontendModels.includes("NelviRecoverySyncState = 'synced' | 'pending' | 'syncing' | 'failed'"), 'recovery sync state contract missing');
expect(frontendModels.includes("NelviDomainSaveState = 'clean' | 'dirty' | 'saving' | 'save-failed'"), 'domain dirty state contract missing');

console.log('RC7.0 persistent workspace foundation contract OK');
