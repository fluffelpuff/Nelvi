import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.5 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const recovery = read('frontend/src/app/core/nelvi-recovery-state.service.ts');
const appRuntime = read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');
const models = read('frontend/src/app/core/nelvi-workspace.models.ts');

expect(recovery.includes('export class NelviRecoveryStateService'), 'central frontend recovery coordinator missing');
expect(recovery.includes('registerProvider<T>'), 'provider registry missing');
expect(recovery.includes('DEFAULT_DEBOUNCE_MS = 250'), 'event debounce boundary missing');
expect(recovery.includes('private drainPromise: Promise<void> | null'), 'single-flight drain guard missing');
expect(recovery.includes('private retryBatch: RecoveryBatch | null'), 'lost-ack retry batch is not retained');
expect(recovery.includes("'workspace.recovery.snapshot'"), 'durable revision baseline is not loaded');
expect(recovery.includes("'workspace.recovery.apply'"), 'recovery changes are not sent through RC7.4 transport');
expect(recovery.includes("error.code === 'WORKSPACE_REVISION_CONFLICT'"), 'revision conflict rebase missing');
expect(recovery.includes('async flush(): Promise<void>'), 'explicit frontend recovery flush missing');
expect(recovery.includes("readonly syncState = signal<NelviRecoverySyncState>('synced')"), 'global recovery status missing');
expect(recovery.includes('providerStates = signal'), 'per-provider recovery status missing');
expect(recovery.includes('this.scheduleRetry()'), 'bounded retry path missing');
expect(recovery.includes('Math.min(15_000'), 'retry deadline must be bounded');
expect(!recovery.includes('setInterval('), 'frontend recovery must not poll');
expect(!recovery.includes('dirty = false'), 'recovery coordinator must not clear domain dirty state');
expect(appRuntime.includes("kind:'app-instance-state'"), 'AppRuntime is not registered as a recovery provider');
expect(appRuntime.includes('this.ensureInstanceRecoveryProvider(instanceId).changed()'), 'AppInstance state changes do not emit recovery changes');
expect(runtime.includes('await this.recovery.prepare()'), 'workspace attach does not establish recovery revision baseline');
expect(runtime.includes('this.recovery.reset()'), 'workspace/logout boundaries do not reset recovery context');
expect(models.includes("export type NelviRecoverySyncState = 'synced' | 'pending' | 'syncing' | 'failed'"), 'recovery status contract changed unexpectedly');

console.log('RC7.5 frontend recovery coordinator contract OK');
