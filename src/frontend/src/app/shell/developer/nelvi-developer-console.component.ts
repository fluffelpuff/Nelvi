import { Component, OnDestroy, TemplateRef, ViewChild, effect, signal } from '@angular/core';
import { JsonPipe } from '@angular/common';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviWebSocketService, NelviProtocolError } from '../../core/nelvi-websocket.service';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviCommandService } from '../../ui/commands/nelvi-command.service';
import { NelviDialogService } from '../dialog/nelvi-dialog.service';
import { inspectWorkspace, subscribeWorkspaceDiagnostics, WorkspaceDiagnostic } from '../../core/workspace-diagnostics-dev';
import type { NelviReadableStream } from '../../core/nelvi.models';
import { NELVI_BUILD_MODE } from '../../nelvi-release-build';
import { NELVI_RELEASE_TYPE, NELVI_UI_VERSION } from '../../nelvi-version';

const views = [
 ['console','Console','Konsole'],['network','Network','Netzwerk'],['runtime','Runtime & Apps','Runtime & Apps'],
 ['nexa','Nexa Inspector','Nexa-Inspektor'],['events','Events','Ereignisse'],
 ['performance','Performance','Performance'],['security','Security','Sicherheit'],['storage','Storage','Speicher'],
 ['commands','Commands','Befehle'],['build','Build','Build']
] as const;
type View = typeof views[number][0];
type Obj = Record<string,unknown>;
const obj=(value:unknown):Obj=>value && typeof value==='object' && !Array.isArray(value)?value as Obj:{};
const list=(value:unknown):unknown[]=>Array.isArray(value)?value:[];
// Explicit projections only. In particular never display program state,
// endpoint URLs, error messages, provider metadata, credentials or audit bodies.
const scalar=(value:unknown):string|number|boolean|null=>typeof value==='number'||typeof value==='boolean'?value:typeof value==='string'&&/^[a-zA-Z0-9._:+ /-]{1,160}$/.test(value)?value:null;
const pick=(value:unknown,keys:readonly string[]):Obj=>Object.fromEntries(keys.map(key=>[key,scalar(obj(value)[key])]));
const owner='nelvi:developer-console';
type InspectorItem = {windowId:string;details:Obj};
type BackendLogBatch = {records:{at:string;level:string;event:string}[];dropped:number};

@Component({
 selector:'nelvi-developer-console',standalone:true,imports:[JsonPipe],
 templateUrl:'./nelvi-developer-console.component.html',
 styleUrl:'./nelvi-developer-console.component.scss'
})
export class NelviDeveloperConsoleComponent implements OnDestroy {
 @ViewChild('content',{static:true}) private content!:TemplateRef<unknown>;
 readonly views=views;
 readonly view=signal<View>('console');
 readonly opened=signal(false);
 readonly busy=signal(false);
 readonly error=signal('');
 readonly result=signal<unknown>(null);
 readonly entries=signal<WorkspaceDiagnostic[]>([]);
 readonly canRunTests=signal(false);
 readonly inspectorItems=signal<InspectorItem[]>([]);
 readonly inspectorIndex=signal(0);
 readonly backendLogStatus=signal<'connecting'|'live'|'ended'|'unavailable'>('ended');
 readonly droppedLogs=signal(0);
 private logStream?:NelviReadableStream<BackendLogBatch>;
 private logGeneration=0;
 private identity='';
 private epoch=0;
 private stopDiagnostics?:()=>void;
 private stopPerformance?:()=>void;
 private performanceId='';
 private request?:AbortController;
 private readonly unregister:()=>void;
 constructor(readonly runtime:NelviRuntimeService, private readonly ws:NelviWebSocketService,
   private readonly apps:NelviAppRuntimeService, private readonly commands:NelviCommandService,
   private readonly dialogs:NelviDialogService) {
  this.unregister=commands.registerGlobal({id:'workspace.developer-console',label:'Developer Console',category:'Development',
   keywords:['developer','diagnostics','inspector','Entwicklerkonsole'],icon:'terminal',shortcut:'Ctrl+Shift+F12',
   state:()=>({visible:this.eligible(),enabled:this.eligible()&&!this.opened()&&!this.dialogs.current()}),execute:()=>this.open()});
  effect(()=>{
   const identity=this.currentIdentity();
   if(this.opened() && (!this.eligible()||identity!==this.identity||this.ws.state()!=='connected'))this.close();
  });
 }
 private eligible():boolean {
  return this.runtime.authenticated()&&this.runtime.user()?.role==='admin'&&this.runtime.can('nelvi.system.read')&&
   this.runtime.workspaceDomain()?.accessKind!=='consumer';
 }
 private currentIdentity():string {return JSON.stringify([this.runtime.user()?.id,this.runtime.organization()?.id,this.ws.workspaceLease()?.sessionId,this.ws.workspaceLease()?.generation]);}
 tr(en:string,de:string):string{return this.runtime.locale.resolved().startsWith('de')?de:en;}
 private windows():ReadonlySet<string>{return new Set(this.apps.windows().map(w=>w.id));}
 private valid(epoch:number):boolean{return this.opened()&&epoch===this.epoch&&this.eligible()&&this.identity===this.currentIdentity();}
 async open():Promise<void>{
  if(!this.eligible()||this.opened()||this.dialogs.current())return;
  const identity=this.currentIdentity();
  try {
   const access=await this.ws.request<{allowed:boolean;canRunTests:boolean;buildMode:string}>('developer.access');
   if(!access.allowed||access.buildMode!=='DEV'||identity!==this.currentIdentity()||!this.eligible()||this.dialogs.current())return;
   this.identity=identity;this.canRunTests.set(access.canRunTests);this.opened.set(true);this.entries.set([]);this.error.set('');
   this.stopDiagnostics=subscribeWorkspaceDiagnostics(entry=>{
    if(!this.opened()||this.identity!==this.currentIdentity()||!this.eligible())return;
    if(entry.organizationId&&entry.organizationId!==this.runtime.organization()?.id)return;
    if(entry.windowId&&!this.windows().has(entry.windowId))return;
    this.entries.update(items=>[...items.slice(-249),entry]);
   });
   this.dialogs.showAppDialog({ownerWindowId:owner,dialogId:'console',template:this.content,onClose:()=>this.reset()},'Developer Console',this.tr('Close','Schließen'));
   if(this.dialogs.current()?.app?.ownerWindowId!==owner){this.reset();return;}
   void this.startBackendLogs();
   await this.select('console');
  }catch(error){
   if(identity===this.currentIdentity()&&this.eligible()&&!this.dialogs.current())void this.dialogs.message('Developer Console',this.failure(error),this.tr('OK','OK'),this.tr('Close','Schließen'));
  }
 }
 close():void {this.dialogs.closeAppDialog(owner,'console');this.reset();}
 private stopLive():void{
  this.stopPerformance?.();this.stopPerformance=undefined;
  const subscriptionId=this.performanceId;this.performanceId='';
  if(subscriptionId&&this.ws.state()==='connected')void this.ws.request('system.performance.unsubscribe',{subscriptionId}).catch(()=>{});
 }
 private reset():void{
  this.epoch++;this.opened.set(false);this.request?.abort();this.request=undefined;
  this.stopLive();this.stopDiagnostics?.();this.stopDiagnostics=undefined;
  this.logGeneration++;const stream=this.logStream;this.logStream=undefined;
  if(stream)void stream.cancel('Developer Console closed').catch(()=>{});
  this.backendLogStatus.set('ended');this.droppedLogs.set(0);this.inspectorItems.set([]);this.inspectorIndex.set(0);
  this.entries.set([]);this.result.set(null);this.error.set('');this.busy.set(false);this.canRunTests.set(false);this.identity='';
 }
 ngOnDestroy():void{this.close();this.unregister();}
 private failure(error:unknown):string{return error instanceof NelviProtocolError?error.code:this.tr('Operation unavailable','Vorgang nicht verfügbar');}
 filtered():WorkspaceDiagnostic[]{
  const view=this.view(),windows=this.windows();
  return this.entries().filter(e=>(e.kind===view||(view==='console'&&e.kind==='network'&&e.status!=='ok'))&&(!e.windowId||windows.has(e.windowId))&&(view!=='nexa'||!this.inspector()||e.windowId===this.inspector()?.windowId)).slice().reverse();
 }
 clear():void{this.entries.set([]);this.droppedLogs.set(0);}
 async startBackendLogs():Promise<void>{
  if(!this.opened()||this.logStream||this.backendLogStatus()==='connecting')return;
  const generation=++this.logGeneration;
  const current=()=>this.opened()&&generation===this.logGeneration&&this.eligible()&&this.identity===this.currentIdentity();
  this.backendLogStatus.set('connecting');
  try{
   const stream=await this.ws.requestStream<BackendLogBatch>('developer.logs.stream');
   // Consume late admission so the server can release the subscription.
   void stream.closed.catch(()=>{});
   if(!current()){await stream.cancel('Developer Console closed').catch(()=>{});return;}
   this.logStream=stream;this.backendLogStatus.set('live');
   for await(const batch of stream){
    if(!current())break;
    const records=list(batch.records).slice(0,128).map(record=>{
     const row=obj(record);
     return {at:typeof row.at==='string'?row.at:'',kind:'console' as const,operation:'Core: '+String(scalar(row.event)??'redacted'),status:String(scalar(row.level)??'unknown'),windowId:''};
    });
    this.entries.update(items=>[...items,...records].slice(-250));
    if(typeof batch.dropped==='number'&&Number.isFinite(batch.dropped)&&batch.dropped>0)this.droppedLogs.update(count=>count+batch.dropped);
   }
   if(current())this.backendLogStatus.set('ended');
  }catch{if(current())this.backendLogStatus.set('unavailable');}
  finally{if(current())this.logStream=undefined;}
 }
 inspector():InspectorItem|undefined{return this.inspectorItems()[this.inspectorIndex()];}
 chooseInspector(index:number):void{this.inspectorIndex.set(index);}
 private refreshInspector():void{
  const previous=this.inspector()?.windowId;
  const values=inspectWorkspace(this.windows()).map(value=>obj(value)).filter(row=>typeof row.windowId==='string').map(row=>({windowId:row.windowId as string,details:pick(row.details,['abi','abiFingerprint','programBytes','vmErrors'])}));
  this.inspectorItems.set(values);
  const index=values.findIndex(row=>row.windowId===previous);
  if(index<0)this.chooseInspector(0);else this.inspectorIndex.set(index);
 }
 async select(view:View):Promise<void>{
  if(!this.opened())return;
  const epoch=++this.epoch;this.request?.abort();this.stopLive();this.request=new AbortController();
  if(this.view()!==view){this.inspectorItems.set([]);this.chooseInspector(0);}
  this.view.set(view);this.result.set(null);this.error.set('');this.busy.set(true);
  const request=this.request;
  const call=<T=unknown>(method:string,params:Obj={})=>this.ws.request<T>(method,params,{signal:request.signal});
  try{
   // Re-check the actual DEV authority on navigation/refresh, not merely UI state.
   const access=await call<{allowed:boolean;canRunTests:boolean}>('developer.access');
   if(!this.valid(epoch))return;
   if(!access.allowed){this.close();return;}this.canRunTests.set(access.canRunTests);
   let result:unknown=null;
   switch(view){
    case 'console':case 'events':break;
    case 'network':result={connection:this.ws.state(),latencyMs:this.ws.latencyMs(),...(await call<Obj>('network.status').then(r=>pick(r,['auditRecords'])))};break;
    case 'runtime':{
     const providers=await call<{providers?:unknown[]}>('runtime.providers.list');
     result={catalog:this.apps.apps().slice(0,200).map(a=>pick(a,['id','sourceKind','bundleVersion'])),
      instances:this.apps.instances().slice(0,100).map(i=>({appId:i.app.id,lifecycle:i.lifecycle})),
      windows:this.apps.windows().slice(0,100).map(w=>({id:w.id,appId:w.app.id,windowType:w.windowType,lifecycle:w.lifecycle})),
      providers:list(providers.providers).slice(0,100).map(p=>({...pick(obj(p).provider,['id','kind','state','version']),activeSessions:scalar(obj(p).activeSessions)}))};break;
    }
    case 'nexa':this.refreshInspector();break;
    case 'performance':{
     // No AbortSignal on subscribe: if the dialog closes during admission, the
     // response must still be consumed so its server-side subscription is freed.
     const response=await this.ws.request<{subscriptionId:string;snapshot:unknown;topic:string}>('system.performance.subscribe');
     if(!this.valid(epoch)){if(this.ws.state()==='connected')void this.ws.request('system.performance.unsubscribe',{subscriptionId:response.subscriptionId}).catch(()=>{});return;}
     this.performanceId=response.subscriptionId;
     this.stopPerformance=this.ws.on(response.topic,sample=>{if(this.valid(epoch))this.result.set(this.performance(sample));});
     result=this.performance(response.snapshot);break;
    }
    case 'security':{
     const permissions=await call<Obj>('permissions.effective');
     const observability=await call<Obj>('system.observability');
     result={admin:permissions.admin===true,permissionCount:list(permissions.permissions).length,groupCount:list(permissions.groups).length,
      permissions:list(permissions.permissions).slice(0,200).map(scalar),metricsAuth:pick(observability.metricsAuth,['tokenConfigured','loopbackOnlyWithoutToken']),
      limits:pick(observability.limits,['httpPerMinute','httpBurst','wsPerMinute','wsBurst','wsConnectionsPerIp','wsConcurrentRequests','httpMaxHeaderBytes'])};break;
    }
    case 'storage':{
     const storage=await call<Obj>('files.status');
     result={...pick(storage,['files','folders','bytes','maxUploadBytes','transferTtlMs','tempTtlMs','backend']),quota:pick(storage.quota,['usedBytes','limitBytes','availableBytes','remainingBytes'])};break;
    }
    case 'commands':{
     const catalog=access.canRunTests?await call<Obj>('system.tests.catalog'):{};
     result={registeredCommands:this.commands.list(undefined,'palette').slice(0,100).map(c=>pick(c,['id','enabled','busy'])),
      authorizedDiagnostics:list(catalog.tests).slice(0,100).map(t=>pick(t,['id','area']))};break;
    }
    case 'build':{
     const info=await call<Obj>('system.info');
     result={core:pick(info,['version','installedVersion','releaseType','buildMode','implementation','edition','build','backend']),
      workspace:{version:NELVI_UI_VERSION,releaseType:NELVI_RELEASE_TYPE,buildMode:NELVI_BUILD_MODE}};break;
    }
   }
   if(this.valid(epoch))this.result.set(result);
  }catch(error){if(this.valid(epoch)){if(error instanceof NelviProtocolError&&['AUTH_REQUIRED','WORKSPACE_ADMIN_REQUIRED','DOMAIN_ACCESS_DENIED'].includes(error.code))this.close();else this.error.set(this.failure(error));}}
  finally{if(this.valid(epoch))this.busy.set(false);}
 }
 private performance(sample:unknown):Obj {
  const data=obj(sample);
  return {...pick(data,['available','metricsReady','cached','provider','sampleAgeMs','durationMs']),
   totals:pick(data.totals,['cpuPercent','cpuCurrent','memoryBytes','memoryPercent','networkRxBytes','networkTxBytes','running','total']),
   containers:list(data.containers).slice(0,100).map(c=>pick(c,['component','state','metricsAvailable','cpuPercent','memoryBytes','memoryPercent','sampleAgeMs']))};
 }
 async runDiagnostics():Promise<void>{
  if(!this.opened()||this.view()!=='commands'||!this.canRunTests()||this.busy())return;
  const epoch=this.epoch;this.busy.set(true);this.error.set('');
  try{
   const report=await this.ws.request<Obj>('system.tests.run',{profile:'quick'},{signal:this.request?.signal});
   if(this.valid(epoch))this.result.set({counts:pick(report.counts,['passed','failed','warning']),results:list(report.results).slice(0,100).map(r=>pick(r,['id','status','durationMs']))});
  }catch(error){if(this.valid(epoch))this.error.set(this.failure(error));}
  finally{if(this.valid(epoch))this.busy.set(false);}
 }
}
