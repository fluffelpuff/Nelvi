import { computed, effect, Injectable, signal } from '@angular/core';
import { NelviProtocolError } from "../../core/nelvi-websocket.service";
import { NelviCoreApiService } from '../../core/nelvi-core-api.service';
import { NelviAppResourceManagerService } from '../../core/nelvi-app-resource-manager.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviRecoveryProviderHandle, NelviRecoveryStateService } from '../../core/nelvi-recovery-state.service';
import { NelviUnsavedChangesHandle, NelviUnsavedChangesRegistration, NelviUnsavedChangesService } from '../../core/nelvi-unsaved-changes.service';
import { NelviDestructiveActionService } from '../../core/nelvi-destructive-action.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviAppCatalog, NelviAppWindowDefinition, NelviRegisteredApp, NelviRuntimeSession } from '../../core/nelvi.models';
import { NelviWindowManagerService } from '../../shell/window-manager/nelvi-window-manager.service';
import { NelviDialogService } from '../../shell/dialog/nelvi-dialog.service';
import { matchesNativeAppIdentity, nativeWindowContext } from './nelvi-native-app-contract';

export type NelviAppLifecycle = 'created'|'starting'|'active'|'background'|'closing'|'closed'|'crashed';
export const NELVI_APP_DEVELOPER_API_VERSION = '1' as const;

export interface NelviAppInstanceDescriptor {
  id: string;
  app: NelviRegisteredApp;
  lifecycle: NelviAppLifecycle;
  createdAt: number;
}

export interface NelviSystemSurfaceRequest {
  serviceId: string;
  surfaceId: string;
  serviceInstanceId: string;
}

export interface NelviAppWindowDescriptor {
  /** Shell-owned presentation request; never an iframe URL or arbitrary HTML. */
  systemSurface?: Readonly<NelviSystemSurfaceRequest>;
  /** Shell-owned installed native session, never copied from parameters or recovery payload. */
  nativeSession?: Readonly<{sessionId: string}>;
  id: string;
  instanceId: string;
  windowType: string;
  window: NelviAppWindowDefinition;
  app: NelviRegisteredApp;
  title: string;
  icon: string;
  parameters: Readonly<Record<string, unknown>>;
  ownerWindowId?: string;
  dirty: boolean;
  lifecycle: NelviAppLifecycle;
  createdAt: number;
}
export interface NelviToast { id:string; message:string; tone:'info'|'success'|'warning'|'error'; }
export interface NelviNotificationPreference { bundleId:string; enabled:boolean; }
export interface NelviNotification { id:string; title:string; body:string; tone:NelviToast['tone']; createdAt:string; readAt?:string; organizationId?:string; bundleId?:string; componentId?:string; }
export interface NelviLaunchingApp { instanceId:string; appId:string; name:string; icon:string; createdAt:number; }

export interface NelviAppInstanceRecoveryIdentity {
  instanceId?: string;
  createdAt?: number;
  suppressRecoveryChange?: boolean;
  deferInitialWindows?: boolean;
  /** Internal recovery hint: the Core has already prepared this app's service dependencies. */
  dependenciesPrepared?: boolean;
}

export interface NelviAppWindowRecoveryIdentity {
  windowId?: string;
  createdAt?: number;
  recoveredTitle?: string;
  suppressRecoveryChange?: boolean;
}

export interface NelviAppWindowRegistryRecoveryState {
  instances: readonly { id:string; appId:string; createdAt:number }[];
  windows: readonly {
    id:string;
    instanceId:string;
    appId:string;
    windowType:string;
    parameters:Readonly<Record<string,unknown>>;
    ownerWindowId?:string;
    title:string;
    createdAt:number;
  }[];
}

export interface NelviAppRecoveryRegistration<T = unknown> {
  /** Stable key inside one AppInstance (and optionally one window). */
  key: string;
  kind: string;
  schemaVersion: number;
  windowId?: string;
  snapshot: () => T;
  restore?: (payload: T) => void | Promise<void>;
}

export interface NelviAppRecoveryHandle extends NelviRecoveryProviderHandle {
  readonly providerId: string;
  readonly restored: boolean;
}

export interface NelviAppUnsavedChangesRegistration {
  /** Stable key inside one AppInstance (and optionally one window). */
  key: string;
  windowId?: string;
  label?: string;
  /** Recovery providers whose synchronization describes this working context. */
  recoveryProviderIds?: readonly string[];
  save?: () => void | Promise<void>;
}

export interface NelviAppUnsavedChangesHandle extends NelviUnsavedChangesHandle {
  readonly appInstanceId: string;
  readonly windowId?: string;
}

interface NelviAppInstanceRecoveryPayload {
  instanceId: string;
  appId: string;
  state: Record<string, unknown>;
}

@Injectable({providedIn:'root'})
export class NelviAppRuntimeService {
  readonly apps = signal<readonly NelviRegisteredApp[]>([]);
  readonly catalogLoading = signal(false);
  readonly catalogError = signal('');
  readonly instances = signal<readonly NelviAppInstanceDescriptor[]>([]);
  readonly windows = signal<readonly NelviAppWindowDescriptor[]>([]);
  readonly toasts = signal<readonly NelviToast[]>([]);
  readonly notifications = signal<readonly NelviNotification[]>([]);
  readonly notificationUnreadCount = signal(0);
  readonly notificationNextCursor = signal('');
  readonly notificationLoading = signal(false);
  readonly notificationError = signal('');
  readonly notificationPreferences = signal<readonly NelviNotificationPreference[]>([]);
  readonly notificationPreferencesBusy = signal(false);
  readonly instanceStateRevision = signal(0);
  readonly unreadNotifications = computed(() => this.notifications().filter(item => !item.readAt));
  readonly launchingApps = computed<readonly NelviLaunchingApp[]>(() => this.instances().filter(item=>item.lifecycle==='starting').map(item=>({instanceId:item.id,appId:item.app.id,name:item.app.name,icon:item.app.icon||'app',createdAt:item.createdAt})));
  readonly catalog = signal<NelviAppCatalog|null>(null);
  private sequence = 0;
  private readonly instanceStates = new Map<string,Record<string,unknown>>();
  private readonly instanceRecovery = new Map<string,NelviRecoveryProviderHandle>();
  private readonly recoveredInstances = new Set<string>();
  private readonly preparingServiceDependencies = new Set<string>();
  private readonly pendingFileLaunches = new Set<string>();
  private readonly appRecovery = new Map<string,{instanceId:string;handle:NelviRecoveryProviderHandle}>();
  private readonly appUnsaved = new Map<string,{instanceId:string;windowId?:string;handle:NelviUnsavedChangesHandle}>();
  private readonly windowRegistryRecovery: NelviRecoveryProviderHandle;
  private restoredWorkspaceSessionId = '';
  // Collapse bursts of registry events and serialize all catalog requests.
  private catalogRefreshTimer: ReturnType<typeof setTimeout>|null = null;
  private catalogRefreshInFlight: Promise<void>|null = null;
  private catalogRefreshQueued = false;
  private catalogGeneration = 0;
  private readonly admittedInstances=new Set<string>();
  private readonly admissions=new Map<string,Promise<boolean>>();
  private executionSequence=0;
  private executionRetry:ReturnType<typeof setTimeout>|null=null;

  private executionInFlight:Promise<void>|null=null;
  private executionPending:{sessionId:string;generation:number;apps:{id:string;appId:string;lifecycle:string;contexts:{id:string;state:string;recoveryProviderIds:string[]}[]}[]}|null=null;

  constructor(private readonly api:NelviCoreApiService, private readonly runtime:NelviRuntimeService, private readonly recovery:NelviRecoveryStateService, private readonly unsaved:NelviUnsavedChangesService, private readonly destructive:NelviDestructiveActionService, private readonly locale:NelviLocaleService, private readonly windowManager:NelviWindowManagerService, private readonly dialogs:NelviDialogService, private readonly resources:NelviAppResourceManagerService) {
    effect(()=>{
      const lease=this.runtime.websocket.workspaceLease();
      const contexts=this.unsaved.contexts();
      const instances=this.instances();
      if(this.runtime.websocket.state()!=='connected'||!lease||!this.runtime.authenticated()||!this.runtime.workspacePresentationReady())return;
      this.executionPending={sessionId:lease.sessionId,generation:lease.generation,apps:instances.filter(app=>app.lifecycle!=='closed').map(app=>({id:app.id,appId:app.app.id,lifecycle:app.lifecycle,contexts:contexts.filter(context=>context.appInstanceId===app.id).map(context=>({id:context.contextId,state:context.domain,recoveryProviderIds:context.recoveryProviderIds.filter(id=>id.startsWith(`app-recovery:${app.id}:`))}))}))};
      void this.flushExecutionReport().catch(error=>console.warn('Nelvi execution registry synchronization failed',error));
    });
    this.windowRegistryRecovery=this.recovery.registerProvider<NelviAppWindowRegistryRecoveryState>({
      id:'workspace:app-windows',
      kind:'app-window-registry',
      schemaVersion:1,
      snapshot:()=>this.windowRegistrySnapshot()
    });
    const refresh=()=>{ if(this.runtime.authenticated()){this.resources.invalidateAll();this.scheduleCatalogRefresh();} };
    this.runtime.websocket.on('nelvi.registry.reloaded',refresh);
    // Standalone .napp/.nservice/.naddon installs emit artifact events, not
    // the legacy bundle events. Refresh the desktop catalog for both paths.
    this.runtime.websocket.on('nelvi.nar.artifact.installed',refresh);
    this.runtime.websocket.on('nelvi.nar.artifact.state',refresh);
    this.runtime.websocket.on('nelvi.nar.artifact.uninstalled',refresh);
    // Membership and app-audience changes can revoke running app access.
    this.runtime.websocket.on('nelvi.identity.updated',refresh);
    this.runtime.websocket.on('nelvi.nar.bundle.installed',refresh);
    this.runtime.websocket.on('nelvi.nar.bundle.state',refresh);
    this.runtime.websocket.on('nelvi.nar.bundle.uninstalled',refresh);
    this.runtime.websocket.on('nelvi.notification.created',(data:any)=>{
      const target=String(data?.userId||'');
      if(!this.runtime.authenticated()||!target||target!==this.runtime.user()?.id)return;
      if(data?.organizationId&&String(data.organizationId)!==this.runtime.organization()?.id)return;
      const item=this.notificationFromWire(data);
      if(item.id && !this.notifications().some(value=>value.id===item.id)) {
        this.notifications.update(values=>[item,...values]);
        if(!item.readAt)this.notificationUnreadCount.update(count=>count+1);
      }
      this.notify(item.body?`${item.title}: ${item.body}`:item.title,item.tone);
    });
    effect(()=>{
      this.runtime.user()?.id;
      this.runtime.organization()?.id;
      if(this.runtime.authenticated())void this.refresh();
    });
    // Notifications are identity-scoped, not catalog-scoped. Loading or
    // invalidating apps must not request notification history.
    effect(()=>{
      const authenticated=this.runtime.authenticated();
      this.runtime.user()?.id;
      this.runtime.organization()?.id;
      this.notifications.set([]);
      this.notificationUnreadCount.set(0);
      this.notificationNextCursor.set('');
      this.notificationPreferences.set([]);
      if(authenticated) { void this.refreshNotifications(); void this.refreshNotificationPreferences(); }
    });
  }

  private async flushExecutionReport():Promise<void>{
    if(this.executionInFlight)return this.executionInFlight;
    const operation=(async()=>{
      while(this.executionPending){
        const report=this.executionPending;this.executionPending=null;
        const lease=this.runtime.websocket.workspaceLease();
        if(!lease||!this.runtime.authenticated()||lease.sessionId!==report.sessionId||lease.generation!==report.generation)continue;
        try {
          const sequence=++this.executionSequence;
          const ack=await this.runtime.websocket.request<{sequence:number}>('workspace.execution.report',{sequence,apps:report.apps},5000);
          if(ack?.sequence!==sequence)throw new NelviProtocolError({code:'INVALID_EXECUTION_ACK',message:'Invalid app execution acknowledgement',category:'protocol',retryable:false});
        } catch(error) {
          // A newer complete snapshot reconciles an uncertain commit; never retry a
          // permanent rejection, or reuse the rejected sequence number.
          if(error instanceof NelviProtocolError && error.retryable){
            if(!this.executionPending)this.executionPending=report;
            if(this.executionRetry===null){this.executionRetry=setTimeout(()=>{
              this.executionRetry=null;
              if(this.runtime.websocket.state()==='connected'&&this.runtime.authenticated())void this.flushExecutionReport().catch(()=>undefined);
            },2000);}
          }
          throw error;
        }

      }
    })();
    this.executionInFlight=operation;
    try{await operation;}finally{this.executionInFlight=null;}
  }

  private async admitInstance(id:string):Promise<boolean>{
    const lease=this.runtime.websocket.workspaceLease();
    if(!lease||!this.runtime.authenticated())return false;
    for(let attempt=0;;attempt++){
      try {
        if(this.executionInFlight)await this.executionInFlight;
        const activeLease=this.runtime.websocket.workspaceLease();
        if(!activeLease||activeLease.sessionId!==lease.sessionId||activeLease.generation!==lease.generation||!this.runtime.authenticated()||!this.instances().some(app=>app.id===id))return false;
        const contexts=this.unsaved.contexts();
        this.executionPending={sessionId:lease.sessionId,generation:lease.generation,apps:this.instances().filter(app=>app.lifecycle!=='closed').map(app=>({id:app.id,appId:app.app.id,lifecycle:app.lifecycle,contexts:contexts.filter(context=>context.appInstanceId===app.id).map(context=>({id:context.contextId,state:context.domain,recoveryProviderIds:context.recoveryProviderIds.filter(id=>id.startsWith(`app-recovery:${app.id}:`))}))}))};
        await this.flushExecutionReport();
        break;
      } catch(error){
        if(!(error instanceof NelviProtocolError) || !error.retryable || attempt>=2)throw error;
        await new Promise<void>(resolve=>setTimeout(resolve,250*(attempt+1)));
        const live=this.runtime.websocket.workspaceLease();
        if(!live||live.sessionId!==lease.sessionId||live.generation!==lease.generation||!this.runtime.authenticated()||!this.instances().some(app=>app.id===id))return false;
      }
    }
    const current=this.runtime.websocket.workspaceLease();
    if(!current||current.sessionId!==lease.sessionId||current.generation!==lease.generation||!this.instances().some(app=>app.id===id))return false;
    this.admittedInstances.add(id);
    return true;
  }

  private scheduleCatalogRefresh():void{
    if(this.catalogRefreshTimer!==null)clearTimeout(this.catalogRefreshTimer);
    // Multiple artifact and bundle events often refer to one installation.
    this.catalogRefreshTimer=setTimeout(()=>{
      this.catalogRefreshTimer=null;
      if(this.runtime.authenticated())void this.refresh();
    },100);
  }

  refresh():Promise<void>{
    // An explicit refresh supersedes a pending delayed event refresh.
    if(this.catalogRefreshTimer!==null){clearTimeout(this.catalogRefreshTimer);this.catalogRefreshTimer=null;}
    if(this.catalogRefreshInFlight){
      this.catalogRefreshQueued=true;
      return this.catalogRefreshInFlight;
    }
    const generation=this.catalogGeneration;
    const request=this.refreshCatalogLoop(generation);
    this.catalogRefreshInFlight=request;
    void request.finally(()=>{
      if(this.catalogRefreshInFlight===request)this.catalogRefreshInFlight=null;
    });
    return request;
  }

  private async refreshCatalogLoop(generation:number):Promise<void>{
    this.catalogLoading.set(true);
    try{
      do{
        this.catalogRefreshQueued=false;
        const userId=this.runtime.user()?.id;
        const organizationId=this.runtime.organization()?.id;
        try{
          const catalog=await this.api.appCatalog();
          if(generation!==this.catalogGeneration)return;
          // A late response for another user/organization must never replace
          // that identity's catalog, nor revoke its running app instances.
          if(!this.runtime.authenticated()||userId!==this.runtime.user()?.id||organizationId!==this.runtime.organization()?.id){
            if(this.runtime.authenticated())this.catalogRefreshQueued=true;
            continue;
          }
          if(this.catalogRefreshQueued)continue;
          this.catalog.set(catalog);
          const previousApps=new Map(this.apps().map(app=>[app.id,app]));
          const collator=new Intl.Collator(this.locale.resolved(),{sensitivity:'base'});
          const apps=catalog.apps.map(x=>({...x.app.definition,bundleId:x.app.source.id,bundleVersion:x.app.source.version,sourceKind:x.app.source.kind})).sort((a,b)=>collator.compare(a.name,b.name));
          this.apps.set(apps);
          this.resources.reconcileCatalog(apps);
          // Build-locked native clientside mode persists authorized NAR resources
          // using the existing validated app-resource transport and manifest.
          void this.resources.synchronizeClientResources(apps);
          this.refreshRunningMetadata(apps,previousApps);
          this.catalogError.set('');
          const available=new Set(apps.map(app=>app.id));
          for(const instance of [...this.instances()]){
            if(generation!==this.catalogGeneration||this.catalogRefreshQueued)break;
            if(!available.has(instance.app.id))await this.requestTerminateInstance(instance.id);
          }
        }catch(error){
          if(generation===this.catalogGeneration&&!this.catalogRefreshQueued){
            // Keep the last known good catalog and running apps on errors.
            this.catalogError.set(error instanceof Error?error.message:String(error||this.locale.t('runtime.catalogLoadFailed')));
          }
        }
      }while(generation===this.catalogGeneration&&this.catalogRefreshQueued&&this.runtime.authenticated());
    }finally{
      if(generation===this.catalogGeneration)this.catalogLoading.set(false);
    }
  }

  /** Central file association boundary. Apps ask Nelvi to open a file; they do not hard-code another app. */
  openFile(file:Record<string,unknown>, parameters:Record<string,unknown>={}):string|undefined{
    const id=String(file['id']||file['fileId']||file['itemId']||'').trim();
    const name=String(file['name']||file['fileName']||'').trim();
    const mime=String(file['mime']||file['contentType']||'').toLowerCase();
    if(!id){this.notify(this.locale.t('runtime.fileIdMissing',{name:name||this.locale.t('runtime.thisFile')}), 'error');return undefined;}
    const extension=name.includes('.')?name.split('.').pop()!.toLowerCase():'';
    const app=this.apps().find(candidate=>(candidate.fileAssociations||[]).some(association=>{
      const mimeMatch=(association.mimeTypes||[]).some(value=>{const pattern=String(value||'').toLowerCase();return pattern.endsWith('/*')?mime.startsWith(pattern.slice(0,-1)):mime===pattern;});
      const extensionMatch=(association.extensions||[]).some(value=>String(value||'').replace(/^\./,'').toLowerCase()===extension);
      return mimeMatch||extensionMatch;
    }));
    if(!app){this.notify(this.locale.t('runtime.noDefaultApp',{name:name||this.locale.t('runtime.thisFile')}), 'info');return undefined;}
    const normalized={...file,id,name:name||this.locale.t('nexa.imageAlt'),mime};
    return this.open(app,{...parameters,file:normalized});
  }

  /** Launch an app instance and open all windows marked initial. Stable recovery identities are accepted for later session reconstruction. */
  open(app:NelviRegisteredApp, parameters:Record<string,unknown>={}, recoveryIdentity: NelviAppInstanceRecoveryIdentity = {}):string{
    // An opt-in app requests its initial document from the existing Shell host.
    // Do not create an AppInstance or WindowChrome until the user chose a file.
    // Explicit file opens and recovery remain on the existing lifecycle path.
    if(app.pickFileOnLaunch && !parameters['file'] && !recoveryIdentity.instanceId){
      if(!this.pendingFileLaunches.has(app.id))void this.selectInitialFileThenOpen(app,parameters);
      return '';
    }
    const singleInstance=this.singleInstance(app);
    const existing=singleInstance ? this.instances().find(x=>x.app.id===app.id && x.lifecycle!=='closed') : undefined;
    const needsServicePreparation=(app.serviceDependencies?.length||0)>0&&!recoveryIdentity.dependenciesPrepared;
    if(existing){
      if(!this.admittedInstances.has(existing.id))return existing.id;
      const visible=this.windows().find(x=>x.instanceId===existing.id);
      if(visible){ this.focusWindow(visible.id); return existing.id; }
      if(needsServicePreparation){
        this.patchInstance(existing.id,{lifecycle:'starting'});
        void this.prepareDependenciesThenOpen(existing.id,app,parameters);
      }else{
        this.patchInstance(existing.id,{lifecycle:'active'});
        this.openInitialWindows(existing.id,parameters);
      }
      return existing.id;
    }
    const id=this.stableIdentity(recoveryIdentity.instanceId) || `instance-${app.id.replace(/[^a-z0-9_-]/gi,'-')}-${Date.now().toString(36)}-${++this.sequence}`;
    if(this.instances().some(item=>item.id===id))throw new Error(this.locale.t('appRuntime.instanceExists',{id}));
    const createdAt=this.validTimestamp(recoveryIdentity.createdAt) ? recoveryIdentity.createdAt! : Date.now();
    const instance:NelviAppInstanceDescriptor={id,app,lifecycle:'created',createdAt};
    this.instances.update(v=>[...v,instance]);
    this.hydrateInstanceState(id,app.id);
    this.ensureInstanceRecoveryProvider(id);
    if(!recoveryIdentity.suppressRecoveryChange)this.windowRegistryRecovery.changed();
    this.patchInstance(id,{lifecycle:'starting'});
    const admission=this.admitInstance(id).then(allowed=>{
      if(!allowed)throw new Error('APP_ADMISSION_DENIED');
      const deferWindows=recoveryIdentity.deferInitialWindows||needsServicePreparation;
      const opened=deferWindows ? 1 : this.openInitialWindows(id,parameters);
      if(!opened)throw new Error(this.locale.t('runtime.appNoWindow',{name:app.name}));
      if(needsServicePreparation)void this.prepareDependenciesThenOpen(id,app,parameters);
      return true;
    }).catch(error=>{
      this.terminateInstance(id);
      this.notify(error instanceof Error?error.message:String(error),'error');
      return false;
    });
    this.admissions.set(id,admission);
    void admission.finally(()=>{if(this.admissions.get(id)===admission)this.admissions.delete(id);});
    return id;
  }

  private async selectInitialFileThenOpen(app:NelviRegisteredApp,parameters:Record<string,unknown>):Promise<void>{
    this.pendingFileLaunches.add(app.id);
    const organizationId=this.runtime.organization()?.id;
    const userId=this.runtime.user()?.id;
    try{
      const accept=[...new Set((app.fileAssociations||[]).flatMap(association=>[
        ...(association.mimeTypes||[]),...(association.extensions||[]).map(ext=>'.'+ext.replace(/^\./,''))
      ]))];
      const selected=await this.dialogs.pickFiles({kind:'file',multiple:false,title:'Datei öffnen',accept});
      const file=selected?.[0];
      if(!file || file.kind!=='file')return; // Cancel is silent: no window was ever created.
      if(!this.runtime.authenticated() || this.runtime.organization()?.id!==organizationId || this.runtime.user()?.id!==userId)return;
      // The Core and File Service continue to enforce the actual file permissions.
      this.open(app,{...parameters,file:{...file}});
    }catch(error){
      this.notify(error instanceof Error?error.message:String(error),'error');
    }finally{
      this.pendingFileLaunches.delete(app.id);
    }
  }

  private async awaitAppServiceDependencies(appId:string,instanceId?:string):Promise<boolean>{
    const attemptedServices=new Set<string>();
    const deadline=Date.now()+10*60*1000;
    while(true){
      if(instanceId){
        const instance=this.instances().find(item=>item.id===instanceId);
        if(!instance||instance.lifecycle==='closed')return false;
      }
      const result=await this.api.prepareAppServices(appId,[...attemptedServices]);
      if(result?.ready)return true;
      const waitingFor=String(result?.waitingFor||'').trim();
      if(!result?.pending||!waitingFor)throw new Error('The Core could not resolve all required service dependencies.');
      attemptedServices.add(waitingFor);
      if(Date.now()>=deadline)throw new Error(this.locale.t('runtime.serviceDependenciesTimeout'));
      await new Promise<void>(resolve=>window.setTimeout(resolve,500));
    }
  }

  private async prepareDependenciesThenOpen(instanceId:string,app:NelviRegisteredApp,parameters:Record<string,unknown>):Promise<void>{
    if(this.preparingServiceDependencies.has(instanceId))return;
    this.preparingServiceDependencies.add(instanceId);
    try{
      try{
        const ready=await this.awaitAppServiceDependencies(app.id,instanceId);
        if(!ready)return;
      }catch(error){
        const instance=this.instances().find(item=>item.id===instanceId);
        if(!instance||instance.lifecycle==='closed')return;
        this.patchInstance(instanceId,{lifecycle:'crashed'});
        const reason=error instanceof Error?error.message:String(error||'unknown error');
        this.notify(this.locale.t('runtime.serviceDependenciesFailed',{name:app.name,reason}), 'error');
        return;
      }
      const instance=this.instances().find(item=>item.id===instanceId);
      if(!instance||instance.lifecycle==='closed'||instance.lifecycle==='crashed')return;
      const opened=this.openInitialWindows(instanceId,parameters);
      if(!opened){
        this.patchInstance(instanceId,{lifecycle:'crashed'});
        this.notify(this.locale.t('runtime.appNoWindow',{name:app.name}), 'error');
      }
    }finally{
      this.preparingServiceDependencies.delete(instanceId);
    }
  }

  /** Open a declared window type inside an existing app instance. Explicit IDs are the stable recovery identity. */
  openWindow(instanceId:string, windowType:string, parameters:Record<string,unknown>={}, ownerWindowId?:string, recoveryIdentity: NelviAppWindowRecoveryIdentity = {}, verifiedNativeSession?: NelviRuntimeSession):string|undefined{
    const instance=this.instances().find(x=>x.id===instanceId);
    if(!instance || instance.lifecycle==='closed'||!this.admittedInstances.has(instanceId)) return undefined;
    const definition=this.windowDefinitions(instance.app).find(x=>(x.id||'main')===windowType);
    if(!definition) return undefined;
    if(definition.singleton){
      const existing=this.windows().find(x=>x.instanceId===instanceId && x.windowType===windowType);
      if(existing){ this.focusWindow(existing.id); return existing.id; }
    }
    const id=this.stableIdentity(recoveryIdentity.windowId) || `app-${instance.app.id.replace(/[^a-z0-9_-]/gi,'-')}-${windowType.replace(/[^a-z0-9_-]/gi,'-')}-${Date.now().toString(36)}-${++this.sequence}`;
    if(this.windows().some(item=>item.id===id))throw new Error(this.locale.t('appRuntime.windowExists',{id}));
    const createdAt=this.validTimestamp(recoveryIdentity.createdAt) ? recoveryIdentity.createdAt! : Date.now();
    const descriptor:NelviAppWindowDescriptor={
      id,instanceId,windowType,window:definition,app:instance.app,
      title:String(recoveryIdentity.recoveredTitle||'').trim().slice(0,180)||definition.title||instance.app.name,icon:instance.app.icon||'window',
      parameters:Object.freeze({...parameters}),ownerWindowId,dirty:false,lifecycle:'created',createdAt
    };
    if(verifiedNativeSession){
      const user=this.runtime.user();
      const org=this.runtime.organization()?.id||user?.organizationId||"";
      if(instance.app.type!=="native-linux" || !this.runtime.authenticated() || !matchesNativeAppIdentity(verifiedNativeSession,verifiedNativeSession.id,user?.id||"",org,descriptor) || !["running","suspended"].includes(verifiedNativeSession.state))return undefined;
      descriptor.nativeSession=Object.freeze({sessionId:verifiedNativeSession.id});
    }
    this.windows.update(v=>[...v,descriptor]);
    if(!recoveryIdentity.suppressRecoveryChange)this.windowRegistryRecovery.changed();
    if(instance.lifecycle!=='starting')this.patchInstance(instanceId,{lifecycle:'active'});
    return id;
  }

  /** A surface is an ordinary AppWindow owned by its AppInstance, not a new window system. */
  openSystemSurface(parent: NelviAppWindowDescriptor, serviceId: string, surfaceId: string, serviceInstanceId: string): string | undefined {
    const current=this.windows().find(w=>w.id===parent.id && w.instanceId===parent.instanceId && w.app.id===parent.app.id);
    if(!current || current.systemSurface || current.lifecycle==='closed' || current.lifecycle==='closing')return undefined;
    if(![serviceId,surfaceId].every(value=>/^[a-z][a-z0-9._-]{1,127}$/.test(value)) ||
       !serviceInstanceId || serviceInstanceId.length>256 || /[\x00-\x1f\x7f]/.test(serviceInstanceId))return undefined;
    const instance=this.instances().find(item=>item.id===parent.instanceId && item.app.id===parent.app.id && item.lifecycle!=='closed');
    if(!instance)return undefined;
    const id=`app-${parent.app.id.replace(/[^a-z0-9_-]/gi,'-')}-surface-${Date.now().toString(36)}-${++this.sequence}`;
    const definition: NelviAppWindowDefinition={id:'system-surface',title:'Systemoberfläche',width:1060,height:740,minWidth:440,minHeight:320,resizable:true,allowMaximize:true};
    this.windows.update(list=>[...list,{
      id,instanceId:parent.instanceId,windowType:'system-surface',window:definition,app:parent.app,
      title:parent.app.name,icon:parent.app.icon||'window',parameters:Object.freeze({}),ownerWindowId:parent.id,
      dirty:false,lifecycle:'active',createdAt:Date.now(),
      systemSurface:Object.freeze({serviceId,surfaceId,serviceInstanceId})
    }]);
    // Ephemeral Core sessions must not be rehydrated from recovery storage.
    this.windowRegistryRecovery.changed();
    return id;
  }

  async requestClose(id:string):Promise<boolean>{
    const target=this.windows().find(x=>x.id===id);
    if(!target)return false;
    const allowed=await this.destructive.guard({
      kind:'window-close',
      scope:{windowId:id,appInstanceId:target.instanceId},
      title:this.locale.t('runtime.closeWindowTitle',{name:target.title || target.app.name}),
      message:this.locale.t('runtime.closeWindowMessage'),
      actionLabel:this.locale.t('runtime.closeWindowAction'),
      flushRecovery:'when-dirty'
    });
    if(!allowed)return false;
    if(target.app.type==='native-linux' && !await this.terminateNativeApp(target))return false;
    this.patch(id,{lifecycle:'closing'});
    await this.windowManager.animateClose(id);
    this.close(id);
    return true;
  }

  /** Internal teardown primitive. User-facing callers must use requestClose(). */
  close(id:string):void{
    const target=this.windows().find(x=>x.id===id);
    if(!target) return;
    this.patch(id,{lifecycle:'closed'});
    this.unregisterUnsavedWindow(id);
    this.windows.update(v=>v.filter(x=>x.id!==id));
    this.windowRegistryRecovery.changed();
    if(!this.windows().some(x=>x.instanceId===target.instanceId)) this.patchInstance(target.instanceId,{lifecycle:'background'});
  }

  async requestTerminateInstance(instanceId:string):Promise<boolean>{
    const instance=this.instances().find(item=>item.id===instanceId);
    if(!instance)return false;
    const allowed=await this.destructive.guard({
      kind:'app-close',
      scope:{appInstanceId:instanceId},
      title:this.locale.t('runtime.closeAppTitle',{name:instance.app.name}),
      message:this.locale.t('runtime.closeAppMessage'),
      actionLabel:this.locale.t('runtime.closeAppAction'),
      flushRecovery:'when-dirty'
    });
    if(!allowed)return false;
    for(const window of this.windows().filter(item=>item.instanceId===instanceId)) {
      if(window.app.type==='native-linux' && !await this.terminateNativeApp(window))return false;
    }
    const windowIds=this.windows().filter(item=>item.instanceId===instanceId).map(item=>item.id);
    await Promise.all(windowIds.map(id=>this.windowManager.animateClose(id)));
    this.terminateInstance(instanceId);
    return true;
  }

  private readonly nativeLaunches = new Map<string, Promise<string>>();

  /** Re-establish execution evidence on the current Workspace connection before
   * native stream attachment. Do not start or recreate a native session here. */
  async syncNativeExecution(instanceId:string):Promise<void>{
    const lease=this.runtime.websocket.workspaceLease();
    if(!lease||!this.runtime.authenticated())throw new Error('Workspace lease unavailable');
    if(this.executionInFlight)await this.executionInFlight;
    const current=this.runtime.websocket.workspaceLease();
    const instance=this.instances().find(app=>app.id===instanceId&&app.app.type==='native-linux');
    if(!current||current.sessionId!==lease.sessionId||current.generation!==lease.generation||!this.runtime.authenticated()||!instance||['closed','closing','crashed'].includes(instance.lifecycle))throw new Error('Native app unavailable');
    const contexts=this.unsaved.contexts();
    this.executionPending={sessionId:lease.sessionId,generation:lease.generation,apps:this.instances().filter(app=>app.lifecycle!=='closed').map(app=>({id:app.id,appId:app.app.id,lifecycle:app.lifecycle,contexts:contexts.filter(context=>context.appInstanceId===app.id).map(context=>({id:context.contextId,state:context.domain,recoveryProviderIds:context.recoveryProviderIds.filter(id=>id.startsWith(`app-recovery:${app.id}:`))}))}))};
    await this.flushExecutionReport();
    const verified=this.runtime.websocket.workspaceLease();
    if(!verified||verified.sessionId!==lease.sessionId||verified.generation!==lease.generation||!this.runtime.authenticated())throw new Error('Workspace lease changed');
  }

  ensureNativeSession(window: NelviAppWindowDescriptor): Promise<string> {
    const existing=this.windows().find(w=>w.id===window.id && w.instanceId===window.instanceId);
    if(!existing || existing.lifecycle==='closing' || existing.lifecycle==='closed' || existing.app.type!=='native-linux' || !this.runtime.authenticated())return Promise.reject(new Error('Native app unavailable'));
    if(existing.nativeSession)return Promise.resolve(existing.nativeSession.sessionId);
    const pending=this.nativeLaunches.get(window.id);
    if(pending)return pending;
    const user=this.runtime.user();
    const owner=user?.id||'';
    const org=this.runtime.organization()?.id||user?.organizationId||'';
    const context=nativeWindowContext(existing);
    const launch=this.api.createRuntimeSession('native-linux',['process.native'],existing.app.id,context).then(async session=>{
      if(!matchesNativeAppIdentity(session,session.id,owner,org,existing))throw new Error('Native session mismatch');
      if(!this.runtime.authenticated() || this.runtime.user()?.id!==owner || (this.runtime.organization()?.id||this.runtime.user()?.organizationId||'')!==org)throw new Error('Native identity changed');
      if(!this.windows().some(w=>w.id===existing.id && w.instanceId===existing.instanceId)){
        await this.api.terminateRuntimeSession(session.id,context);
        throw new Error('Native window closed');
      }
      this.patch(existing.id,{nativeSession:Object.freeze({sessionId:session.id})});
      return session.id;
    }).finally(()=>this.nativeLaunches.delete(existing.id));
    this.nativeLaunches.set(existing.id,launch);
    return launch;
  }

  /** Explicit retry requires verified termination before creating a new session. */
  async restartNativeSession(window: NelviAppWindowDescriptor): Promise<boolean> {
    if (!await this.terminateNativeApp(window)) return false;
    const current = this.windows().find(w=>w.id===window.id && w.instanceId===window.instanceId);
    if (!current || current.lifecycle==='closing' || current.lifecycle==='closed') return false;
    this.patch(window.id,{nativeSession:undefined,lifecycle:'starting'});
    this.patchInstance(window.instanceId,{lifecycle:'starting'});
    return true;
  }

  /** Explicit close only; never launch a session during teardown. */
  private async terminateNativeApp(window: NelviAppWindowDescriptor): Promise<boolean> {
    try {
      const pending=this.nativeLaunches.get(window.id);
      if(pending)await pending.catch(()=>undefined);
      const id=this.windows().find(w=>w.id===window.id)?.nativeSession?.sessionId;
      if(!id)return true;
      const user=this.runtime.user();
      const owner=user?.id||'';
      const org=this.runtime.organization()?.id||user?.organizationId||'';
      if(!this.runtime.authenticated())throw new Error('Native app unavailable');
      const result=await this.api.terminateRuntimeSession(id,nativeWindowContext(window));
      if(!matchesNativeAppIdentity(result,id,owner,org,window)||result.state!=='terminated')throw new Error('Native termination unverified');
      return true;
    }catch{
      this.notify(this.locale.t('native.terminateFailed'),'error');
      return false;
    }
  }

  /** Internal teardown primitive. User-facing callers must use requestTerminateInstance(). */
  terminateInstance(instanceId:string):void{
    this.admittedInstances.delete(instanceId);
    this.admissions.delete(instanceId);
    const ids=this.windows().filter(x=>x.instanceId===instanceId).map(x=>x.id);
    for(const id of ids)this.close(id);
    this.patchInstance(instanceId,{lifecycle:'closed'});
    this.instances.update(v=>v.filter(x=>x.id!==instanceId));
    for(const [providerId,entry] of [...this.appRecovery])if(entry.instanceId===instanceId){entry.handle.unregister();this.appRecovery.delete(providerId);}
    this.unregisterUnsavedInstance(instanceId);
    this.instanceRecovery.get(instanceId)?.unregister();
    this.instanceRecovery.delete(instanceId);
    this.recoveredInstances.delete(instanceId);
    if(this.instanceStates.delete(instanceId))this.instanceStateRevision.update(v=>v+1);
    this.windowRegistryRecovery.changed();
  }

  reset():void{ if(this.executionRetry!==null)clearTimeout(this.executionRetry);this.executionRetry=null;this.admittedInstances.clear();this.admissions.clear();this.executionPending=null;this.catalogGeneration++; if(this.catalogRefreshTimer!==null){clearTimeout(this.catalogRefreshTimer);this.catalogRefreshTimer=null;} this.catalogRefreshQueued=false; this.catalogRefreshInFlight=null; for(const entry of this.appRecovery.values())entry.handle.unregister(); this.appRecovery.clear(); for(const entry of this.appUnsaved.values())entry.handle.unregister(); this.appUnsaved.clear(); for(const handle of this.instanceRecovery.values())handle.unregister(); this.instanceRecovery.clear(); this.recoveredInstances.clear(); this.preparingServiceDependencies.clear(); this.restoredWorkspaceSessionId=''; this.windows.set([]); this.instances.set([]); this.apps.set([]); this.catalog.set(null); this.catalogLoading.set(false); this.catalogError.set(''); this.toasts.set([]); this.notifications.set([]); this.notificationUnreadCount.set(0); this.notificationNextCursor.set(''); this.notificationPreferences.set([]); this.instanceStates.clear(); this.instanceStateRevision.update(v=>v+1); }

  setWindowTitle(id:string,title:string):void{
    const value=String(title||'').trim().slice(0,180);
    const target=this.windows().find(window=>window.id===id);
    if(!target)return;
    this.patch(id,{title:value||target.app.name});
  }

  patch(id:string,patch:Partial<NelviAppWindowDescriptor>):void{
    let recoveryChanged=false;
    this.windows.update(windows=>{
      let changed=false;
      const next=windows.map(window=>{
        if(window.id!==id) return window;
        const keys=Object.keys(patch) as Array<keyof NelviAppWindowDescriptor>;
        if(!keys.some(key=>window[key]!==patch[key])) return window;
        changed=true;
        recoveryChanged=keys.some(key=>key==='title'||key==='parameters'||key==='ownerWindowId'||key==='windowType'||key==='nativeSession');
        return {...window,...patch};
      });
      return changed?next:windows;
    });
    if(recoveryChanged)this.windowRegistryRecovery.changed();
  }

  patchInstance(id:string,patch:Partial<NelviAppInstanceDescriptor>):void{
    this.instances.update(instances=>{
      let changed=false;
      const next=instances.map(instance=>{
        if(instance.id!==id)return instance;
        const keys=Object.keys(patch) as Array<keyof NelviAppInstanceDescriptor>;
        if(!keys.some(key=>instance[key]!==patch[key]))return instance;
        changed=true;
        return {...instance,...patch};
      });
      return changed?next:instances;
    });
  }


  /** Shared in-memory state for all windows of one AppInstance. */
  instanceState(instanceId:string):Readonly<Record<string,unknown>>{
    this.instanceStateRevision();
    return this.instanceStates.get(instanceId)||{};
  }

  readInstanceState(instanceId:string,path:string):unknown{
    this.instanceStateRevision();
    return this.readStatePath(this.instanceStates.get(instanceId),path);
  }

  initializeInstanceState(instanceId:string,path:string,value:unknown):void{
    if(this.readStatePath(this.instanceStates.get(instanceId),path)!==undefined)return;
    this.writeInstanceState(instanceId,path,value);
  }

  writeInstanceState(instanceId:string,path:string,value:unknown):void{
    const root=this.instanceStates.get(instanceId)||{};
    this.instanceStates.set(instanceId,root);
    this.writeStatePath(root,path,value);
    this.instanceStateRevision.update(v=>v+1);
    this.ensureInstanceRecoveryProvider(instanceId).changed();
  }

  /** True when this AppInstance was hydrated from a durable RC7 recovery provider. */
  instanceStateRecovered(instanceId:string):boolean{return this.recoveredInstances.has(instanceId);}

  /**
   * Universal app recovery boundary. Apps register recoverable context with the
   * AppRuntime; they never call workspace recovery RPCs directly. The provider
   * id is namespaced to the stable AppInstance/window identity.
   */
  async registerRecoveryProvider<T>(instanceId:string, registration:NelviAppRecoveryRegistration<T>):Promise<NelviAppRecoveryHandle>{
    const instance=this.instances().find(item=>item.id===instanceId);
    if(!instance)throw new Error(this.locale.t('appRuntime.instanceMissing',{id:instanceId}));
    const key=this.recoveryKey(registration.key);
    const kind=String(registration.kind||'').trim();
    const schemaVersion=Number(registration.schemaVersion||0);
    if(!kind)throw new Error(this.locale.t('appRuntime.recoveryKindMissing',{key}));
    if(!Number.isSafeInteger(schemaVersion)||schemaVersion<=0)throw new Error(this.locale.t('appRuntime.recoverySchemaInvalid',{key}));
    const windowId=registration.windowId?this.stableIdentity(registration.windowId):'';
    if(windowId&&!this.windows().some(window=>window.id===windowId&&window.instanceId===instanceId))throw new Error(this.locale.t('appRuntime.recoveryWindowMismatch',{window:windowId,instance:instanceId}));
    const scope=windowId?`window:${windowId}`:'instance';
    const providerId=`app-recovery:${instanceId}:${scope}:${key}`;
    if(this.appRecovery.has(providerId))throw new Error(this.locale.t('appRuntime.recoveryProviderExists',{id:providerId}));

    await this.recovery.prepare();
    const remote=this.recovery.remoteProvider<T>(providerId);
    let restored=false;
    if(remote){
      if(remote.providerKind!==kind||remote.schemaVersion!==schemaVersion){
        throw Object.assign(new Error(this.locale.t('appRecovery.providerSchemaMismatch',{provider:providerId,actualKind:remote.providerKind,actualVersion:remote.schemaVersion,expectedKind:kind,expectedVersion:schemaVersion})),{code:'APP_RECOVERY_SCHEMA_MISMATCH'});
      }
      if(registration.restore){await registration.restore(this.cloneJson(remote.payload));restored=true;}
    }

    const coreHandle=this.recovery.registerProvider<T>({id:providerId,kind,schemaVersion,snapshot:registration.snapshot});
    this.appRecovery.set(providerId,{instanceId,handle:coreHandle});
    let active=true;
    return {
      providerId,
      id:coreHandle.id,
      restored,
      changed:()=>coreHandle.changed(),
      flush:()=>coreHandle.flush(),
      unregister:()=>{if(!active)return;active=false;coreHandle.unregister();this.appRecovery.delete(providerId);}
    };
  }

  /**
   * Universal app-facing domain-unsaved boundary. Recovery synchronization is
   * joined for status only; it never changes the domain dirty/save state.
   */
  registerUnsavedChangesContext(instanceId:string, registration:NelviAppUnsavedChangesRegistration):NelviAppUnsavedChangesHandle{
    const instance=this.instances().find(item=>item.id===instanceId);
    if(!instance)throw new Error(this.locale.t('appRuntime.instanceMissing',{id:instanceId}));
    const key=this.recoveryKey(registration.key);
    const windowId=registration.windowId?this.stableIdentity(registration.windowId):undefined;
    if(windowId&&!this.windows().some(window=>window.id===windowId&&window.instanceId===instanceId))throw new Error(this.locale.t('appRuntime.unsavedWindowMismatch',{window:windowId,instance:instanceId}));
    const scope=windowId?`window:${windowId}`:'instance';
    const contextId=`app-unsaved:${instanceId}:${scope}:${key}`;
    if(this.appUnsaved.has(contextId))throw new Error(this.locale.t('appRuntime.unsavedContextExists',{id:contextId}));
    const providerIds=[`app-instance:${instanceId}`,...(registration.recoveryProviderIds||[])];
    const coreHandle=this.unsaved.register({
      contextId,appInstanceId:instanceId,windowId,label:registration.label,
      recoveryProviderIds:[...new Set(providerIds)],save:registration.save
    } satisfies NelviUnsavedChangesRegistration);
    this.appUnsaved.set(contextId,{instanceId,windowId,handle:coreHandle});
    let active=true;
    const syncDirty=()=>this.syncUnsavedDescriptorState(instanceId);
    return {
      contextId,appInstanceId:instanceId,windowId,
      markDirty:()=>{if(!active)return;coreHandle.markDirty();syncDirty();},
      markClean:()=>{if(!active)return;coreHandle.markClean();syncDirty();},
      markSaving:()=>{if(!active)return;coreHandle.markSaving();syncDirty();},
      markSaveFailed:error=>{if(!active)return;coreHandle.markSaveFailed(error);syncDirty();},
      setRecoveryProviderIds:ids=>{if(!active)return;coreHandle.setRecoveryProviderIds([...new Set([`app-instance:${instanceId}`,...ids])]);},
      save:async()=>{if(!active)return;try{await coreHandle.save();}finally{syncDirty();}},
      flushRecovery:()=>coreHandle.flushRecovery(),
      unregister:()=>{if(!active)return;active=false;coreHandle.unregister();this.appUnsaved.delete(contextId);syncDirty();}
    };
  }

  private unregisterUnsavedWindow(windowId:string):void{
    for(const [contextId,entry] of [...this.appUnsaved])if(entry.windowId===windowId){entry.handle.unregister();this.appUnsaved.delete(contextId);}
  }

  private unregisterUnsavedInstance(instanceId:string):void{
    for(const [contextId,entry] of [...this.appUnsaved])if(entry.instanceId===instanceId){entry.handle.unregister();this.appUnsaved.delete(contextId);}
  }

  private syncUnsavedDescriptorState(instanceId:string):void{
    const contexts=this.unsaved.contexts().filter(context=>context.appInstanceId===instanceId&&context.domain!=='clean');
    this.windows.update(windows=>{
      let changed=false;
      const next=windows.map(window=>{
        if(window.instanceId!==instanceId)return window;
        const dirty=contexts.some(context=>!context.windowId||context.windowId===window.id);
        if(window.dirty===dirty)return window;
        changed=true;
        return {...window,dirty};
      });
      return changed?next:windows;
    });
  }

  private ensureInstanceRecoveryProvider(instanceId:string):NelviRecoveryProviderHandle{
    const existing=this.instanceRecovery.get(instanceId);
    if(existing)return existing;
    const handle=this.recovery.registerProvider({
      id:`app-instance:${instanceId}`,
      kind:'app-instance-state',
      schemaVersion:1,
      snapshot:()=>({
        instanceId,
        appId:this.instances().find(item=>item.id===instanceId)?.app.id||'',
        state:this.instanceStates.get(instanceId)||{}
      })
    });
    this.instanceRecovery.set(instanceId,handle);
    return handle;
  }

  private hydrateInstanceState(instanceId:string,appId:string):void{
    const remote=this.recovery.remoteProvider<NelviAppInstanceRecoveryPayload>(`app-instance:${instanceId}`);
    if(!remote)return;
    if(remote.providerKind!=='app-instance-state'||remote.schemaVersion!==1){
      throw Object.assign(new Error(this.locale.t('appRecovery.instanceSchemaMismatch',{instance:instanceId})),{code:'APP_RECOVERY_SCHEMA_MISMATCH'});
    }
    const payload=remote.payload;
    if(!payload||typeof payload!=='object'||payload.instanceId!==instanceId||payload.appId!==appId||!payload.state||typeof payload.state!=='object'||Array.isArray(payload.state)){
      throw Object.assign(new Error(this.locale.t('appRecovery.instanceInvalid',{instance:instanceId})),{code:'APP_RECOVERY_INVALID'});
    }
    this.instanceStates.set(instanceId,this.cloneJson(payload.state));
    this.recoveredInstances.add(instanceId);
    this.instanceStateRevision.update(v=>v+1);
  }


  windowRegistrySnapshot():NelviAppWindowRegistryRecoveryState{
    return {
      instances:this.instances().filter(instance=>instance.lifecycle!=='closed' && (instance.app.type!=='native-linux'||this.windows().some(w=>w.instanceId===instance.id&&!!w.nativeSession&&w.lifecycle!=='closed'))).map(instance=>({
        id:instance.id,
        appId:instance.app.id,
        createdAt:instance.createdAt
      })),
      windows:this.windows().filter(window=>window.lifecycle!=='closed' && !window.systemSurface && (window.app.type!=='native-linux'||!!window.nativeSession)).map(window=>({
        id:window.id,
        instanceId:window.instanceId,
        appId:window.app.id,
        windowType:window.windowType,
        parameters:window.parameters,
        ownerWindowId:window.ownerWindowId,
        title:window.title,
        createdAt:window.createdAt
      }))
    };
  }

  recoveredWindowRegistry():NelviAppWindowRegistryRecoveryState|undefined{
    const remote=this.recovery.remoteProvider<NelviAppWindowRegistryRecoveryState>('workspace:app-windows');
    if(!remote)return undefined;
    if(remote.providerKind!=='app-window-registry'||remote.schemaVersion!==1){
      throw Object.assign(new Error(this.locale.t('appRecovery.registrySchemaMismatch')),{code:'APP_RECOVERY_SCHEMA_MISMATCH'});
    }
    const payload=remote.payload;
    if(!payload||typeof payload!=='object'||!Array.isArray(payload.instances)||!Array.isArray(payload.windows)){
      throw Object.assign(new Error(this.locale.t('appRecovery.registryInvalid')),{code:'APP_RECOVERY_INVALID'});
    }
    return payload;
  }

  /** Reconstruct all durable AppInstances/windows exactly once for the attached WorkspaceSession. */
  async restoreRecoveredWorkspace():Promise<{instances:number;windows:number;skipped:number}>{
    await this.recovery.prepare();
    const sessionId=this.runtime.websocket.workspaceLease()?.sessionId||'';
    if(!sessionId)return {instances:0,windows:0,skipped:0};
    if(this.restoredWorkspaceSessionId===sessionId)return {instances:0,windows:0,skipped:0};

    const registry=this.recoveredWindowRegistry();
    if(!registry){this.restoredWorkspaceSessionId=sessionId;return {instances:0,windows:0,skipped:0};}

    let restoredInstances=0,restoredWindows=0,skipped=0;
    const restoredInstanceIds=new Set<string>();
    const nativeRecovered=new Map<string,NelviRuntimeSession>();
    const user=this.runtime.user();
    const org=this.runtime.organization()?.id||user?.organizationId||"";
    const owner=user?.id||"";
    if(registry.windows.some(w=>this.apps().some(a=>a.id===w?.appId&&a.type==="native-linux"))){
      try{
        const {sessions}=await this.api.runtimeSessions();
        for(const w of registry.windows){
          const app=this.apps().find(a=>a.id===w?.appId&&a.type==="native-linux");
          const id=this.safeRecoveredIdentity(w?.id), instanceId=this.safeRecoveredIdentity(w?.instanceId);
          if(!app||!id||!instanceId||!w.windowType)continue;
          const identity={app,id,instanceId,windowType:w.windowType};
          const candidates=sessions.filter(item=>(["running","suspended"].includes(item.state)||(item.state==="starting"&&!!item.nativeLifecycle?.recoveryTarget))&&matchesNativeAppIdentity(item,item.id,owner,org,identity));
          if(candidates.length!==1)continue;
          try{
            const item=await this.api.runtimeSession(candidates[0].id,nativeWindowContext(identity),false,true);
            if(["running","suspended"].includes(item.state)&&matchesNativeAppIdentity(item,candidates[0].id,owner,org,identity))nativeRecovered.set(id,item);
          }catch{ /* Revoked, offline or replaced sessions are not re-launched. */ }
        }
      }catch{ /* Native registry unavailable: restore only non-native windows. */ }
    }
    if(!this.runtime.authenticated()||this.runtime.user()?.id!==owner||(this.runtime.organization()?.id||this.runtime.user()?.organizationId||"")!==org||this.runtime.websocket.workspaceLease()?.sessionId!==sessionId)return {instances:0,windows:0,skipped:0};
    const instances=[...registry.instances].sort((a,b)=>Number(a.createdAt||0)-Number(b.createdAt||0));
    for(const recovered of instances){
      const instanceId=this.safeRecoveredIdentity(recovered?.id);
      const appId=String(recovered?.appId||'').trim();
      const app=this.apps().find(item=>item.id===appId);
      if(!instanceId||!app||(app.type==='native-linux'&&![...nativeRecovered.values()].some(item=>item.appId===app.id&&item.native?.appInstanceId===instanceId))){skipped++;continue;}
      try{
        if((app.serviceDependencies?.length||0)>0){
          await this.awaitAppServiceDependencies(app.id);
        }
        const opened=this.open(app,{}, {instanceId,createdAt:Number(recovered.createdAt)||undefined,suppressRecoveryChange:true,deferInitialWindows:true,dependenciesPrepared:true});
        if(opened!==instanceId||!await this.admissions.get(instanceId)){skipped++;continue;}
        restoredInstanceIds.add(instanceId);restoredInstances++;
      }catch(error){
        skipped++;
        if((app.serviceDependencies?.length||0)>0){
          const reason=error instanceof Error?error.message:String(error||'unknown error');
          this.notify(this.locale.t('runtime.serviceDependenciesFailed',{name:app.name,reason}), 'error');
        }
      }
    }

    const windows=[...registry.windows].sort((a,b)=>Number(a.createdAt||0)-Number(b.createdAt||0));
    for(const recovered of windows){
      const id=this.safeRecoveredIdentity(recovered?.id);
      const instanceId=this.safeRecoveredIdentity(recovered?.instanceId);
      const appId=String(recovered?.appId||'').trim();
      const windowType=String(recovered?.windowType||'').trim();
      if(!id||!instanceId||!windowType||!restoredInstanceIds.has(instanceId)){skipped++;continue;}
      const instance=this.instances().find(item=>item.id===instanceId);
      if(!instance||instance.app.id!==appId){skipped++;continue;}
      const native=instance.app.type==="native-linux"?nativeRecovered.get(id):undefined;
      if(instance.app.type==="native-linux"&&!native){skipped++;continue;}
      const parameters=this.recoveredParameters(recovered?.parameters);
      const ownerWindowId=recovered?.ownerWindowId?this.safeRecoveredIdentity(recovered.ownerWindowId)||undefined:undefined;
      try{
        const opened=this.openWindow(instanceId,windowType,parameters,ownerWindowId,{
          windowId:id,createdAt:Number(recovered.createdAt)||undefined,recoveredTitle:String(recovered.title||''),suppressRecoveryChange:true
        },native);
        if(opened===id)restoredWindows++;else skipped++;
      }catch{skipped++;}
    }

    for(const instanceId of restoredInstanceIds){
      this.patchInstance(instanceId,{lifecycle:this.windows().some(window=>window.instanceId===instanceId)?'active':'background'});
    }
    this.restoredWorkspaceSessionId=sessionId;
    return {instances:restoredInstances,windows:restoredWindows,skipped};
  }

  private safeRecoveredIdentity(value:unknown):string{
    try{return this.stableIdentity(typeof value==='string'?value:undefined);}catch{return '';}
  }

  private recoveredParameters(value:unknown):Record<string,unknown>{
    if(!value||typeof value!=='object'||Array.isArray(value))return {};
    try{return this.cloneJson(value as Record<string,unknown>);}catch{return {};}
  }

  private stableIdentity(value:string|undefined):string{
    const id=String(value||'').trim();
    if(!id)return '';
    if(id.length>240||!/^[A-Za-z0-9._:-]+$/.test(id))throw new Error(this.locale.t('appRuntime.recoveryIdInvalid'));
    return id;
  }

  private recoveryKey(value:string):string{
    const key=String(value||'').trim();
    if(!key||key.length>120||!/^[A-Za-z0-9._-]+$/.test(key))throw new Error(this.locale.t('appRuntime.recoveryKeyInvalid'));
    return key;
  }

  private cloneJson<T>(value:T):T{
    const raw=JSON.stringify(value);
    if(raw===undefined)throw new Error(this.locale.t('appRuntime.recoveryStateInvalid'));
    return JSON.parse(raw) as T;
  }

  private validTimestamp(value:number|undefined):boolean{
    return typeof value==='number'&&Number.isFinite(value)&&value>0;
  }

  private readStatePath(root:Record<string,unknown>|undefined,path:string):unknown{
    return path.split('.').filter(Boolean).reduce<unknown>((current,key)=>current&&typeof current==='object'?(current as Record<string,unknown>)[key]:undefined,root);
  }

  private writeStatePath(root:Record<string,unknown>,path:string,value:unknown):void{
    const keys=path.split('.').filter(Boolean); if(!keys.length)return;
    let current:Record<string,unknown>=root;
    for(const key of keys.slice(0,-1)){
      const existing=current[key];
      if(!existing||typeof existing!=='object'||Array.isArray(existing))current[key]={};
      current=current[key] as Record<string,unknown>;
    }
    current[keys[keys.length-1]]=value;
  }

  private notificationIdentity():string {
    return `${this.catalogGeneration}:${this.runtime.user()?.id||''}:${this.runtime.organization()?.id||''}`;
  }

  async refreshNotifications():Promise<void>{
    if(!this.runtime.authenticated())return;
    const identity=this.notificationIdentity();
    this.notificationLoading.set(true);
    this.notificationError.set('');
    try{
      const result=await this.runtime.websocket.request<{notifications:any[];nextCursor?:string;unread?:number}>('notifications.list',{limit:40});
      if(identity!==this.notificationIdentity()||!this.runtime.authenticated())return;
      this.notifications.set((result.notifications||[]).map(item=>this.notificationFromWire(item)));
      this.notificationNextCursor.set(result.nextCursor||'');
      this.notificationUnreadCount.set(Number(result.unread)||0);
    }catch{
      if(identity===this.notificationIdentity())this.notificationError.set(this.locale.t('topbar.notifications.loadFailed'));
    }finally{if(identity===this.notificationIdentity())this.notificationLoading.set(false);}
  }

  async loadMoreNotifications():Promise<void>{
    const cursor=this.notificationNextCursor();
    if(!cursor||this.notificationLoading()||!this.runtime.authenticated())return;
    const identity=this.notificationIdentity();
    this.notificationLoading.set(true);
    this.notificationError.set('');
    try{
      const result=await this.runtime.websocket.request<{notifications:any[];nextCursor?:string;unread?:number}>('notifications.list',{limit:40,before:cursor});
      if(identity!==this.notificationIdentity()||!this.runtime.authenticated())return;
      this.notifications.update(existing=>{
        const seen=new Set(existing.map(item=>item.id));
        return [...existing,...(result.notifications||[]).map(item=>this.notificationFromWire(item)).filter(item=>!seen.has(item.id))];
      });
      this.notificationNextCursor.set(result.nextCursor||'');
      // New notifications can arrive via websocket while paging: never lower the unread count here.
    }catch{
      if(identity===this.notificationIdentity())this.notificationError.set(this.locale.t('topbar.notifications.moreFailed'));
    }finally{if(identity===this.notificationIdentity())this.notificationLoading.set(false);}
  }

  async refreshNotificationPreferences():Promise<void>{
    if(!this.runtime.authenticated())return;
    const identity=this.notificationIdentity();
    try{
      const result=await this.runtime.websocket.request<{preferences:NelviNotificationPreference[]}>('notifications.preferences.list');
      if(identity===this.notificationIdentity()&&this.runtime.authenticated())this.notificationPreferences.set(result.preferences||[]);
    }catch{/* Preferences remain at their secure server defaults if unavailable. */}
  }

  isNotificationSourceEnabled(bundleId:string):boolean{
    return this.notificationPreferences().find(item=>item.bundleId===bundleId)?.enabled!==false;
  }

  async setNotificationSourceEnabled(bundleId:string,enabled:boolean):Promise<void>{
    if(this.notificationPreferencesBusy()||!this.runtime.authenticated())return;
    const identity=this.notificationIdentity();
    this.notificationPreferencesBusy.set(true);
    try{
      await this.runtime.websocket.request('notifications.preferences.set',{bundleId,enabled});
      if(identity===this.notificationIdentity())this.notificationPreferences.update(values=>[
        ...values.filter(item=>item.bundleId!==bundleId),{bundleId,enabled}
      ]);
    }catch{if(identity===this.notificationIdentity())this.notify(this.locale.t('topbar.notifications.preferenceFailed'),'error');}
    finally{this.notificationPreferencesBusy.set(false);}
  }

  async markNotificationRead(id:string):Promise<void>{
    const item=this.notifications().find(value=>value.id===id);
    if(!item||item.readAt)return;
    const identity=this.notificationIdentity();
    try{
      await this.runtime.websocket.request('notifications.read',{id});
      if(identity!==this.notificationIdentity())return;
      this.notifications.update(values=>values.map(value=>value.id===id?{...value,readAt:new Date().toISOString()}:value));
      this.notificationUnreadCount.update(count=>Math.max(0,count-1));
    }catch{this.notify(this.locale.t('topbar.notifications.readFailed'),'warning');}
  }

  async markAllNotificationsRead():Promise<void>{
    if(!this.notificationUnreadCount())return;
    const identity=this.notificationIdentity();
    try{
      await this.runtime.websocket.request('notifications.read-all');
      if(identity!==this.notificationIdentity())return;
      const readAt=new Date().toISOString();
      this.notifications.update(values=>values.map(item=>item.readAt?item:{...item,readAt}));
      this.notificationUnreadCount.set(0);
    }catch{this.notify(this.locale.t('topbar.notifications.allReadFailed'),'warning');}
  }

  async dismissNotification(id:string):Promise<void>{
    const identity=this.notificationIdentity();
    const item=this.notifications().find(value=>value.id===id);
    try{
      await this.runtime.websocket.request('notifications.dismiss',{id});
      if(identity!==this.notificationIdentity())return;
      this.notifications.update(values=>values.filter(value=>value.id!==id));
      if(item&&!item.readAt)this.notificationUnreadCount.update(count=>Math.max(0,count-1));
    }catch{this.notify(this.locale.t('topbar.notifications.dismissFailed'),'warning');}
  }

  notify(message:string,tone:NelviToast['tone']='info'):void{
    const id=`toast-${Date.now().toString(36)}-${++this.sequence}`; this.toasts.update(v=>[...v,{id,message:message.slice(0,500),tone}]);
    window.setTimeout(()=>this.toasts.update(v=>v.filter(x=>x.id!==id)),4500);
  }

  private refreshRunningMetadata(apps:readonly NelviRegisteredApp[],previousApps:ReadonlyMap<string,NelviRegisteredApp>):void{
    const nextById=new Map(apps.map(app=>[app.id,app]));
    this.instances.update(values=>values.map(instance=>{
      const app=nextById.get(instance.app.id);
      return app&&app!==instance.app?{...instance,app}:instance;
    }));
    this.windows.update(values=>values.map(descriptor=>{
      const app=nextById.get(descriptor.app.id);
      if(!app)return descriptor;
      const previous=previousApps.get(descriptor.app.id)||descriptor.app;
      const previousWindow=this.windowDefinitions(previous).find(item=>(item.id||'main')===descriptor.windowType);
      const nextWindow=this.windowDefinitions(app).find(item=>(item.id||'main')===descriptor.windowType)||descriptor.window;
      const metadataTitle=descriptor.title===previousWindow?.title||descriptor.title===previous.name;
      const title=metadataTitle?(nextWindow.title||app.name):descriptor.title;
      return {...descriptor,app,window:nextWindow,title,icon:app.icon||descriptor.icon};
    }));
  }

  appPermissions(app:NelviRegisteredApp):string[]{ return (app.permissions||[]).filter(p=>this.runtime.can(p)); }

  windowDefinitions(app:NelviRegisteredApp):NelviAppWindowDefinition[]{
    if(app.windows?.length)return app.windows.map((window,index)=>({...window,id:window.id||`window-${index+1}`}));
    return [{...(app.window||{}),id:'main',title:app.window?.title||app.name,initial:true,singleton:true}];
  }

  canForwardEvent(app:NelviRegisteredApp,topic:string,data:unknown):boolean{
    if(topic==='protocol.replay.gap') return true;
    if(topic==='nelvi.performance.updated') return app.id==='nelvi.performance';
    if(app.id==='nelvi.apps' && this.runtime.can('nelvi.bundles.read') &&
       /^(?:nelvi\.nar\.(?:artifact|bundle)\.(?:installed|state|uninstalled))$/.test(topic)) return true;
    const item=this.catalog()?.apps.find(x=>x.app.definition.id===app.id); if(!item) return false;
    if(topic==='nelvi.entity.created'||topic==='nelvi.entity.updated'||topic==='nelvi.entity.deleted'){
      return item.entityTypes.includes(String((data as any)?.type||''));
    }
    if(topic==='nelvi.job.updated' && app.id==='nelvi.apps') return (data as any)?.type==='native-image-install' && (data as any)?.ownerId===this.runtime.user()?.id && this.runtime.can('nelvi.bundles.manage');
    if(topic==='nelvi.job.updated') return app.id==='nelvi.admin-center' ? item.events.includes(topic) : String((data as any)?.appId||'')===app.id;
    return item.events.includes(topic);
  }

  private notificationFromWire(data:any):NelviNotification{
    const tone=(['info','success','warning','error'].includes(String(data?.tone))?String(data?.tone):'info') as NelviToast['tone'];
    return {id:String(data?.id||''),title:String(data?.title||'Benachrichtigung'),body:String(data?.body||''),tone,createdAt:String(data?.createdAt||new Date().toISOString()),readAt:data?.readAt?String(data.readAt):undefined,organizationId:data?.organizationId?String(data.organizationId):undefined,bundleId:data?.bundleId?String(data.bundleId):undefined,componentId:data?.componentId?String(data.componentId):undefined};
  }

  private singleInstance(app:NelviRegisteredApp):boolean{
    if(app.sourceKind==='nar')return !!app.singleInstance;
    return !!app.window?.singleton;
  }
  private openInitialWindows(instanceId:string, parameters:Record<string,unknown>):number{
    const instance=this.instances().find(x=>x.id===instanceId); if(!instance)return 0;
    const definitions=this.windowDefinitions(instance.app);
    const initial=definitions.filter(x=>x.initial);
    let opened=0;
    for(const definition of (initial.length?initial:definitions.slice(0,1)))if(this.openWindow(instanceId,definition.id||'main',parameters))opened++;
    return opened;
  }
  private focusWindow(id:string):void{
    document.getElementById(id)?.dispatchEvent(new PointerEvent('pointerdown'));
  }
}
