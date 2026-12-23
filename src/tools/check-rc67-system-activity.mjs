import fs from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => fs.readFileSync(file,'utf8');

const doc=read('../.internal/documentation/archive/docs/architecture/reactive-ui-state.md');
for(const token of ['Snapshot -> Events -> granular state patches','Manual Refresh buttons are not part of normal live-system UX','upsert','prepend','stable entity identities']) if(!doc.includes(token)) fail(`reactive UI architecture missing ${token}`);
ok('reactive UI state contract is documented');


const system=['system','system-records','system-runtimes'].map(name=>read(`apps/admin-center/ui/${name}.nxsh`)).join('\n');
if(!system.includes('nelvi::TrySystemActivity()')) fail('System Activity Center does not load the activity snapshot');
for(const event of ['JobUpdated','ClusterNodeUpdated','RuntimeProviderUpdated','RuntimeProviderRemoved','RuntimeSessionUpdated','NetworkAuditCreated','AddonAuditCreated','AuditCommandCreated']) if(!system.includes(`subscribeHost(nelvi::${event},`)) fail(`System Activity Center missing event ${event}`);
ok('Admin Center loads the snapshot and follows every live event');

const shell=read('apps/admin-center/ui/admin-center.nxsh');
for(const token of ['<searchField value={search}','target == "back"','target == "forward"','history = append(kept, next)','variant="content-wide"']) if(!shell.includes(token)) fail(`Admin Center navigation missing ${token}`);
ok('Admin Center offers a searchable sidebar with navigation history');


const manifest=JSON.parse(read('apps/admin-center/app.json'));
if(manifest.name!=='Admin Center') fail('the merged System interface must belong to the Admin Center');
for(const permission of ['nelvi.system.read','nelvi.jobs.read','nelvi.jobs.manage','nelvi.runtime.use','nelvi.network.read','nelvi.addons.read','nelvi.audit.read']) if(!manifest.permissions.includes(permission)) fail(`System app missing permission ${permission}`);

const methods=read('backend/internal/server/method_registry.go');
if(!methods.includes('system.activity.snapshot')) fail('system.activity.snapshot is not registered');
const snapshot=read('backend/internal/server/system_activity.go');
for(const token of ['jobs','providers','sessions','networkAudit','addonAudit','commandAudit','cluster']) if(!snapshot.includes(`"${token}"`)) fail(`system activity snapshot missing ${token}`);

for(const [file,topic] of [['network','nelvi.network.audit.created'],['addons','nelvi.addon.audit.created'],['command_transaction','nelvi.audit.command.created']])
  if(!read(`backend/internal/store/${file}.go`).includes(`enqueueOutboxScopedLocked(entry.OrganizationID, "${topic}"`)) fail(`transactional event outbox missing ${topic}`);
const providerHttp=read('backend/internal/server/runtime_provider_http.go');
const providerRuntime=read('backend/internal/server/runtime_provider.go');
const provider=providerHttp+'\n'+providerRuntime;
for(const topic of ['nelvi.runtime.provider.updated','nelvi.runtime.provider.removed','nelvi.runtime.session.updated']) if(!provider.includes(topic)) fail(`runtime provider live event missing ${topic}`);
const server=read('backend/internal/server/server.go');
if(!server.includes('nelvi.cluster.node.updated')) fail('cluster heartbeat must publish granular node updates');
const appRuntime=read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
if(!appRuntime.includes("app.id==='nelvi.admin-center' ? item.events.includes(topic)")) fail('Admin Center must receive organization job updates from other apps');
if(!provider.includes('broadcastRuntimeProviderUpdated')) fail('runtime provider events must preserve active session counts');

ok('backend emits granular System Activity Center events');

const distribution=JSON.parse(read('distributions/nelvi/distribution.json'));
const paths=new Set(distribution.artifacts.map(x=>x.path));
for(const retired of ['artifacts/nelvi.addons.napp','artifacts/nelvi.background.napp','artifacts/nelvi.network.napp']) if(paths.has(retired)) fail(`${retired} must no longer be selected by the default distribution`);
if(!read('backend/internal/coreapps/registry/registry.go').includes('"nelvi.admin-center"')) fail('central Admin Center must remain a Core-owned app');
if(paths.has('artifacts/nelvi.admin-center.napp')) fail('Core-owned Admin Center must not be duplicated in the distribution');
const upgradeTests=read('backend/internal/server/system_nar_test.go');
if(!upgradeTests.includes('TestRC67SystemActivityConsolidationPrunesLegacyStatusApps')) fail('RC6.7 distribution upgrade must regression-test pruning legacy status apps');
ok('default distribution consolidates System/Tests into Admin Center');

console.log('Nelvi RC6.7 SYSTEM & ACTIVITY CENTER CHECK OK');
