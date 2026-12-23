import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const base='frontend/src/app/core/';
const diag=await import('../frontend/src/app/core/nelvi-startup-diagnostics.ts');
const {NelviStartupDiagnostics,safeDiagnosticFields,diagnosticResourceCategory}=diag;
class FakeStorage {
  #s=new Map();
  getItem(k){return this.#s.get(k)??null;}
  setItem(k,v){this.#s.set(k,String(v));}
  removeItem(k){this.#s.delete(k);}
}
const storage=new FakeStorage();
globalThis.sessionStorage=storage;
globalThis.location={href:'http://localhost:8080/?nelvi-diag=1'};
const log=new NelviStartupDiagnostics();
assert.equal(log.enabled,true);
log.record('ws.welcome',{attached:true,sessionId:'session-secret',userId:'admin',token:'private',generation:5,code:'WORKSPACE_LEASE_LOST'});
log.record('workspace.fenced',{code:'WORKSPACE_LEASE_LOST',source:'protocol',generation:5});
for(let i=0;i<180;i++)log.record('navigation.timing',{httpStatus:504, durationMs:i});
let result=JSON.parse(storage.getItem('nelvi.diagnostics.events'));
assert.equal(result.length,120);
assert.equal(result.at(-1).event,'navigation.timing');
assert.equal(JSON.stringify(result).includes('session-secret'),false);
assert.equal(JSON.stringify(result).includes('private'),false);
assert.equal(JSON.stringify(result).includes('admin'),false);
assert.deepEqual(safeDiagnosticFields({code:'abc123secret',source:'protocol',clientId:'private'}),{source:'protocol'});
assert.equal(storage.getItem('nelvi.diagnostics.enabled'),'1');
assert.equal(diagnosticResourceCategory('http://localhost:8080/ws?ticket=secret','http://localhost:8080'),'websocket');
assert.equal(diagnosticResourceCategory('https://external.example/private?token=sensitive','http://localhost:8080'),'external');
assert.equal(diagnosticResourceCategory('/ngsw/state','http://localhost:8080'),'sw-state');
globalThis.location={href:'http://localhost:8080/'};
const afterReload=new NelviStartupDiagnostics();
assert.equal(afterReload.enabled,true);
afterReload.record('page.start',{controlled:true});
result=JSON.parse(storage.getItem('nelvi.diagnostics.events'));
assert.equal(result.at(-1).run,2);
globalThis.location={href:'http://localhost:8080/?nelvi-diag=0'};
const disabled=new NelviStartupDiagnostics();
assert.equal(disabled.enabled,false);
const before=storage.getItem('nelvi.diagnostics.events');
disabled.record('ws.error',{code:'SOME_ERROR'});
assert.equal(storage.getItem('nelvi.diagnostics.events'),before);
const ws=readFileSync(base+'nelvi-websocket.service.ts','utf8');
const main=readFileSync('frontend/src/main.ts','utf8');
const pwa=readFileSync(base+'nelvi-pwa-update.service.ts','utf8');
const preboot=readFileSync(base+'nelvi-update-orchestrator.service.ts','utf8');
for(const marker of ['ws.connect','ws.open','ws.welcome','ws.closed','ws.reconnect.scheduled','workspace.fenced','workspace.lease.set'])assert.ok(ws.includes(`'${marker}'`),marker);
for(const marker of ['pwa.check.failed','pwa.check.start'])assert.ok(pwa.includes(`'${marker}'`));
assert.ok(preboot.includes("'preboot.version.failed'"));
assert.ok(main.includes('nelviStartupDiagnostics.start()'));
// Diagnostic mode must not weaken any of the existing ownership/error checks.
assert.ok(ws.includes('this.isTerminalWorkspaceError(error.code)'));
assert.ok(ws.includes('this.clearWorkspaceLease()'));
assert.ok(ws.includes('workspace: this.workspaceResumePayload()'));
console.log('OK startup diagnostics: opt-in, bounded persistence across reload, strict field filtering, no token data and canonical lifecycle hooks');
