import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.7 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const appRuntime = read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
const recovery = read('frontend/src/app/core/nelvi-recovery-state.service.ts');

expect(appRuntime.includes('export interface NelviAppRecoveryRegistration'), 'universal app recovery registration contract missing');
expect(appRuntime.includes('async registerRecoveryProvider<T>'), 'AppRuntime app recovery registration API missing');
expect(appRuntime.includes('app-recovery:${instanceId}:${scope}:${key}'), 'app recovery provider ids are not namespaced to stable app/window identity');
expect(appRuntime.includes("code:'APP_RECOVERY_SCHEMA_MISMATCH'"), 'schema/kind mismatch is not fail-closed');
expect(appRuntime.includes('this.hydrateInstanceState(id,app.id);'), 'AppInstance state is not hydrated before initial windows');
expect(appRuntime.indexOf('this.hydrateInstanceState(id,app.id);') < appRuntime.indexOf('this.openInitialWindows(id,parameters)'), 'AppInstance recovery must precede window startup');
expect(appRuntime.includes("remote.providerKind!=='app-instance-state'||remote.schemaVersion!==1"), 'AppInstance recovery contract validation missing');
expect(appRuntime.includes('instanceStateRecovered(instanceId:string)'), 'apps cannot observe whether AppInstance state was restored');



const unregisterBlock = recovery.slice(recovery.indexOf('private unregisterProvider'), recovery.indexOf('private schedule('));
expect(!unregisterBlock.includes('this.remoteProviders.delete(id)'), 'provider unregister must not erase the durable baseline cache');
expect(recovery.includes('this.remoteProviders.set(provider.providerId'), 'acknowledged provider payloads do not advance the durable baseline cache');

expect(!appRuntime.includes('setInterval('), 'RC7.7 app recovery must remain event-driven');

console.log('RC7.7 app recovery contract OK');
