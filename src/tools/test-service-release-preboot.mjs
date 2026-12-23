// Exercise the actual preboot coordinator with deterministic browser/SW boundaries.
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';
import {runInNewContext} from 'node:vm';
const require=createRequire(import.meta.url);
const ts=require(process.env.NELVI_TYPESCRIPT_MODULE || 'typescript');
const source=readFileSync(new URL('../frontend/src/app/core/nelvi-update-orchestrator.service.ts',import.meta.url),'utf8');
const compiled=ts.transpileModule(source,{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022,experimentalDecorators:true},reportDiagnostics:true});
assert.equal(compiled.diagnostics.filter(d=>d.category===ts.DiagnosticCategory.Error).length,0);
const current='26.11.0.2611297', target='26.11.0.2611298';
function fixture({published=target, workerVersion=target, prepared=null, enabled=true, activates=true, allowed=false}={}){
 const store=new Map(), actions=[]; let now=1000;
 const signal=(v)=>Object.assign(()=>v,{set:n=>{v=n;}});
 const module={exports:{}};
 const pwa={start(){},enabled:()=>enabled,phase:()=> 'idle',preparedUpdate:()=>prepared,checkNow:async()=>{},activatePreparedUpdate:async()=>activates};
 const destructive={guard:async()=>allowed,allowNextUnload(){actions.push('allow');}};
 const recovery={checkpoint:async()=>{actions.push('checkpoint');},syncState:()=> 'synced'};
 const window={location:{href:'http://localhost:8080/?keep=1',reload:()=>actions.push('reload'),replace:u=>actions.push(u)},history:{state:null,replaceState:()=>{}},setTimeout(fn,ms){if(ms===250){now+=ms;queueMicrotask(fn);}return 1;},clearTimeout(){}};
 const fakeRequire=n=>n==='@angular/core'?{signal,computed:f=>f,Injectable:()=>c=>c}:n.endsWith('nelvi-version')?{NELVI_UI_VERSION:current}:n.endsWith('nelvi-startup-diagnostics')?{nelviStartupDiagnostics:{record(){}}}:{};
 runInNewContext(compiled.outputText,{exports:module.exports,module,require:fakeRequire,window,document:{hidden:false},sessionStorage:{getItem:k=>store.get(k)??null,setItem:(k,v)=>store.set(k,v),removeItem:k=>store.delete(k)},URL,AbortController,Date:{now:()=>now},fetch:async u=>({ok:true,json:async()=>u.startsWith('/ngsw.json')?{index:'/index.html',hashTable:{'/index.html':'digest'},appData:{nelvi:{version:workerVersion}}}:{version:published}})});
 return {service:new module.exports.NelviUpdateOrchestratorService(pwa,destructive,recovery,{t:k=>k}),actions,store};
}
{
 const {service,actions}=fixture({published:current});
 assert.equal(await service.ensureLatestBeforeDesktop(),true);
 assert.equal(await service.ensureCompatibleBeforeDesktop(current),true);
 assert.equal(actions.length,0);
}
{
 const {service,actions}=fixture();
 await assert.rejects(service.ensureCompatibleBeforeDesktop(current),/CORE_FRONTEND_RELEASE_MISMATCH/);
 assert.equal(actions.length,0);
}
{
 const {service,actions,store}=fixture();
 assert.equal(await service.ensureLatestBeforeDesktop(),false);
 assert.match(actions[0],/keep=1&ngsw-bypass=true/);
 assert.match(store.get('nelvi.preboot.release.v2'),/network/);
 await assert.rejects(service.ensureCompatibleBeforeDesktop(target),/FRONTEND_RELEASE_RECOVERY_EXHAUSTED/);
 assert.equal(actions.length,1);
}
{
 const {service,actions}=fixture({prepared:{version:target,hash:'new'}});
 assert.equal(await service.ensureLatestBeforeDesktop(),false);
 assert.equal(actions[0],'reload');
 assert.equal(await service.ensureCompatibleBeforeDesktop(target),false);
 assert.match(actions[1],/ngsw-bypass=true/);
 await assert.rejects(service.ensureLatestBeforeDesktop(),/FRONTEND_RELEASE_RECOVERY_EXHAUSTED/);
 assert.equal(actions.length,2);
}
{
 const {service,actions}=fixture({workerVersion:current});
 await assert.rejects(service.ensureLatestBeforeDesktop(),/FRONTEND_WORKER_MANIFEST_MISMATCH/);
 assert.equal(actions.length,0);
}
{
 const {service,actions}=fixture({allowed:false});
 assert.equal(await service.checkDeployedFrontendVersion(),false);
 assert.equal(actions.length,0);
}
console.log('OK 6 preboot and guarded recovery scenarios (actual TypeScript, simulated browser/SW)');
