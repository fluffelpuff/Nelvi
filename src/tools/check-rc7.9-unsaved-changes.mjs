import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.9 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const service = read('frontend/src/app/core/nelvi-unsaved-changes.service.ts');
const models = read('frontend/src/app/core/nelvi-workspace.models.ts');
const recovery = read('frontend/src/app/core/nelvi-recovery-state.service.ts');
const appRuntime = read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');

expect(models.includes("export type NelviDomainSaveState = 'clean' | 'dirty' | 'saving' | 'save-failed';"), 'domain save states missing');
expect(models.includes("export type NelviRecoverySyncState = 'synced' | 'pending' | 'syncing' | 'failed';"), 'recovery sync states missing');
expect(models.includes('domain: NelviDomainSaveState;') && models.includes('recovery: NelviRecoverySyncState;'), 'combined unsaved read model missing');
expect(service.includes('export class NelviUnsavedChangesService'), 'central unsaved registry missing');
expect(service.includes("entry.domain = 'dirty'"), 'dirty transition missing');
expect(service.includes("entry.domain = 'saving'"), 'saving transition missing');
expect(service.includes("entry.domain = 'save-failed'"), 'save-failed transition missing');
expect(service.includes("entry.domain = entry.dirtyGeneration === saveGeneration ? 'clean' : 'dirty';"), 'save completion is not protected against edits during save');
expect(service.includes('dirtyGeneration += 1'), 'dirty generation fencing missing');
expect(service.includes('await this.recovery.flush();'), 'recovery flush barrier is not reused');
expect(!service.includes("recovery === 'synced' ? 'clean'") && !service.includes("syncState() === 'synced'"), 'recovery state is incorrectly clearing domain dirty state');
expect(service.includes("if (!providerIds.length) return 'synced';"), 'context recovery aggregation missing');
expect(service.includes("if (values.includes('failed')) return 'failed';"), 'recovery failure aggregation missing');
expect(service.includes('async saveAll('), 'save-all orchestration primitive missing');
expect(service.includes('UNSAVED_SAVE_UNAVAILABLE'), 'missing-save callback is not explicit');

expect(appRuntime.includes('registerUnsavedChangesContext('), 'AppRuntime unsaved boundary missing');
expect(appRuntime.includes('app-unsaved:${instanceId}:${scope}:${key}'), 'app unsaved context is not namespaced to stable identity');
expect(appRuntime.includes('`app-instance:${instanceId}`'), 'AppRuntime does not associate instance recovery state');
expect(appRuntime.includes('syncUnsavedDescriptorState'), 'legacy window dirty mirror is not synchronized from central registry');
expect(appRuntime.includes('unregisterUnsavedWindow(id)'), 'window teardown leaks unsaved contexts');
expect(appRuntime.includes('this.unregisterUnsavedInstance(instanceId)'), 'AppInstance teardown leaks unsaved contexts');
expect(runtime.includes('this.unsaved.reset();'), 'workspace/auth teardown does not clear unsaved registry');
expect(recovery.includes('Domain dirty/save state is') || recovery.includes('Domain dirty/save state is\n'), 'recovery coordinator separation invariant missing');
expect(!service.includes('setInterval(') && !appRuntime.includes('setInterval('), 'dirty registry must remain event-driven');

console.log('RC7.9 central dirty / unsaved-state contract OK');
