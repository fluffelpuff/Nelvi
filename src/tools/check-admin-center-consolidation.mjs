// Permanent, nonvisual contract: one Admin Center owns all System and Test
// Center functions.  Diagnostic execution remains Core-owned and root-only.
import assert from 'node:assert/strict';
import {readFileSync,existsSync} from 'node:fs';
const read=path=>readFileSync(path,'utf8');
const source='apps/admin-center/';
const app=JSON.parse(read(source+'app.json'));
const ui=read(source+'ui/admin-center.nxsh');
const system=['system','system-records','system-runtimes','system-tests'].map(name=>read(`${source}ui/${name}.nxsh`)).join('\n');
const nexa=ui+'\n'+system+'\n'+read(source+'ui/services.nxsh');
assert.equal(app.id,'nelvi.admin-center');
for(const retired of ['system-information','test-center']) assert.equal(existsSync('apps/'+retired),false,retired+' was reintroduced');
for(const id of ['nelvi.system','nelvi.test-center']){
  for(const dist of ['nelvi','nelvi-minimal','nelvi-phase6-smoke']){
    const m=JSON.parse(read('distributions/'+dist+'/distribution.json'));
    assert.equal(m.artifacts.some(x=>x.path==='artifacts/'+id+'.napp'),false,'duplicate '+id);
  }
}
for(const event of ['JobUpdated','ClusterNodeUpdated','RuntimeProviderUpdated','RuntimeSessionUpdated','NetworkAuditCreated','AddonAuditCreated','AuditCommandCreated'])
  assert.ok(system.includes(`subscribeHost(nelvi::${event},`),'lost event subscription '+event);
for(const call of ['TrySystemActivity','TryProbeSystemHealth','TryTestCatalog','TryRunTest','TryListServices'])
  assert.ok(nexa.includes(`nelvi::${call}(`),'lost existing Core path '+call);
for(const section of ['overview','jobs','runtimes','network','addons','nodes','audit','tests'])
  assert.ok(ui.includes(`section == "system-${section}"`),'missing section '+section);
for(const [call,flag] of [['TryCancelJob','canCancel'],['TryRetryJob','canRetry'],['TryRemoveJob','canRemove']]){
  assert.ok(system.includes(`nelvi::${call}(selected)`),'lost job action '+call);
  assert.ok(system.includes(`${flag} = manage && job.${flag};`)&&system.includes(`<if when={${flag}`),'job action is not gated by '+flag);
}
assert.ok(system.includes('nelvi::TryClearTerminalJobs(')&&system.includes('<if when={clearable'),'clearing finished jobs must stay gated');
assert.ok(ui.includes('<if when={caps.systemTests}>')&&ui.includes('return caps.systemTests;'),'system tests must stay capability-gated');
for(const permission of ['nelvi.system.read','nelvi.jobs.read','nelvi.jobs.manage','nelvi.runtime.use','nelvi.network.read','nelvi.addons.read','nelvi.audit.read'])assert.ok(app.permissions.includes(permission));
const backend=read('backend/internal/server/system_test_center.go');
assert.ok(backend.includes('const testCenterAppID = "nelvi.admin-center"'));
assert.ok(backend.includes('testCenterAccess(user)')&&backend.includes('platformRootAdmin(user)'));
assert.ok(backend.includes('request.Context.AppID != testCenterAppID'));
const production=JSON.parse(read('distributions/nelvi/distribution.json'));
// The Core embeds the Admin Center; the distribution must not ship a second copy.
assert.ok(read('backend/internal/coreapps/registry/registry.go').includes('"nelvi.admin-center"'));
for(const retired of ['nelvi.admin-center','nelvi.apps','nelvi.performance','nelvi.users']) {
  assert.equal(production.artifacts.some(x=>x.path===`artifacts/${retired}.napp`),false,`Core-owned or retired app ${retired} is distributed`);
}
console.log('OK Admin Center is the single managed System/Tests surface; existing Core functions and root-only diagnostic boundary retained');
