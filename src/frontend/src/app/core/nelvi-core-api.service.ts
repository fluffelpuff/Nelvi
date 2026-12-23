import { Injectable } from '@angular/core';
import {
  NelviAppCatalog,
  NelviAppResourceManifest,
  NelviAppResourceContent,
  NelviEffectivePermissions,
  NelviEntityPage,
  NelviEntityRecord,
  NelviGroup,
  NelviPermissionDefinition,
  NelviRegistrySnapshot,
  NelviBundleInstallation,
  NelviBundleList,
  NelviNARBundleInstallation,
  NelviNARInstallationList,
  NelviNARArtifactPreview,
  NelviNARComponent,
  NelviNARBundleList,
  NelviUser,
  NelviAuthSession,
  NelviApiToken,
  NelviApiTokenCreateResult,
  NelviPermissionDecision,
  NelviSchemaSummary,
  NelviCommandAuditPage,
  NelviSecretMetadata,
  NelviSecretsStatus,
  NelviSecretAuditPage,
  NelviNetworkStatus,
  NelviNetworkAuditPage,
  NelviNetworkRequest,
  NelviNetworkResponse,
  NelviAddonStatus,
  NelviAddonAuditPage,
  NelviJobsStatus,
  NelviJobsPage,
  NelviWorkerJob,
  NelviJobState,
  NelviFilesStatus,
  NelviFileMetadata,
  NelviFileRoot,
  NelviFileScope,
  NelviFileVersion,
  NelviFileTransferTicket,
  NelviClientContext,
  NelviRuntimeProvider,
  NelviRuntimeProviderView,
  NelviRuntimeSession,
  NelviListPage
} from './nelvi.models';
import { NelviWebSocketService } from './nelvi-websocket.service';
import { CONTROL_FETCH_TIMEOUT_MS, NelviClientPlatformService } from './nelvi-client-platform.service';
import { NelviLocaleService } from './nelvi-locale.service';

/**
 * Typed facade over the Core's WebSocket RPC methods. Every method here is a
 * thin call of NelviWebSocketService.request; authorization happens in the
 * Core. File contents are the only exception: they move over the HTTP file
 * data plane with a short-lived, single-purpose transfer token from the
 * matching files.*.create RPC, never with the session credential.
 */
@Injectable({ providedIn: 'root' })
export class NelviCoreApiService {
  constructor(private readonly ws: NelviWebSocketService, private readonly platform: NelviClientPlatformService, private readonly locale: NelviLocaleService) {}

  // Browser-origin binding for OAuth2 tickets. All shell HTTP operations stay
  // centralized here; websocket remains the authentication control plane.
  async initializeOAuthBrowserBinding(): Promise<void> {
    const response = await fetch('/_nelvi/oauth/browser', { credentials: 'same-origin', cache: 'no-store', signal: AbortSignal.timeout(CONTROL_FETCH_TIMEOUT_MS) });
    if (!response.ok) throw new Error(`OAuth browser binding failed (${response.status})`);
  }


  appCatalog(): Promise<NelviAppCatalog> { return this.ws.request('apps.catalog'); }
  /** Shell-only resources; uses the existing authenticated WebSocket, never an app-context bridge. */
  appResourceManifest(appId: string): Promise<NelviAppResourceManifest> { return this.ws.request('apps.resources.manifest', { appId }); }
  appResourceGet(appId: string, resourceId: string): Promise<NelviAppResourceContent> { return this.ws.request('apps.resources.get', { appId, resourceId }); }
  prepareAppServices(appId:string,attemptedServices:string[]=[]): Promise<{ready:boolean;pending?:boolean;waitingFor?:string;appId:string;services:Array<{serviceId:string;version:string;instanceId:string;state:string;scope:string}>}> {
    return this.ws.request('apps.services.prepare', { appId, attemptedServices }, { timeoutMs: 120_000 });
  }
  setting(namespace:string,key:string): Promise<{scope:string;ownerId?:string;namespace:string;key:string;value:unknown;revision:number;updatedAt:string}> {
    return this.ws.request('settings.get', { scope:'user', namespace, key });
  }
  updateSetting(namespace:string,key:string,value:unknown): Promise<{scope:string;ownerId?:string;namespace:string;key:string;value:unknown;revision:number;updatedAt:string}> {
    return this.ws.request('settings.update', { scope:'user', namespace, key, value });
  }
  registry(): Promise<NelviRegistrySnapshot> { return this.ws.request('registry.snapshot'); }
  reloadRegistry(): Promise<NelviRegistrySnapshot> { return this.ws.request('registry.reload'); }
  schemas(): Promise<NelviSchemaSummary[]> { return this.ws.request('schemas.list'); }
  schema(id:string): Promise<{summary:NelviSchemaSummary;document:Record<string,unknown>}> { return this.ws.request('schemas.get', { id }); }
  commandAudit(limit=100): Promise<NelviCommandAuditPage> { return this.ws.request('audit.commands.list', { limit }); }
  secretStatus(): Promise<NelviSecretsStatus> { return this.ws.request('secrets.status'); }
  secrets(options:{limit?:number;cursor?:string;query?:string}={}): Promise<NelviListPage<NelviSecretMetadata>> { return this.ws.request('secrets.list', options); }
  createSecret(input:{name:string;description?:string;scope:'system'|'bundle'|'addon';scopeId?:string;value:string}): Promise<NelviSecretMetadata> { return this.ws.request('secrets.create', input); }
  updateSecret(input:{id:string;name:string;description?:string}): Promise<NelviSecretMetadata> { return this.ws.request('secrets.update', input); }
  rotateSecret(id:string,value:string): Promise<NelviSecretMetadata> { return this.ws.request('secrets.rotate', { id, value }); }
  deleteSecret(id:string): Promise<{deleted:boolean;id:string}> { return this.ws.request('secrets.delete', { id }); }
  secretAudit(limit=100): Promise<NelviSecretAuditPage> { return this.ws.request('secrets.audit.list', { limit }); }
  networkStatus(): Promise<NelviNetworkStatus> { return this.ws.request('network.status'); }
  networkAudit(limit=100): Promise<NelviNetworkAuditPage> { return this.ws.request('network.audit.list', { limit }); }
  networkRequest(input:NelviNetworkRequest): Promise<NelviNetworkResponse> { return this.ws.request('network.request', { ...input }); }
  addonStatus(): Promise<NelviAddonStatus> { return this.ws.request('addons.status'); }
  addonHealth(): Promise<{status:'ok';runtime:NelviAddonStatus['runtime']}> { return this.ws.request('addons.health'); }
  addonAudit(limit=100): Promise<NelviAddonAuditPage> { return this.ws.request('addons.audit.list', { limit }); }
  jobsStatus(): Promise<NelviJobsStatus> { return this.ws.request('jobs.status'); }
  jobs(limit=100,state?:NelviJobState): Promise<NelviJobsPage> { return this.ws.request('jobs.list', { limit, state: state || '' }); }
  job(id:string): Promise<NelviWorkerJob> { return this.ws.request('jobs.get', { id }); }
  cancelJob(id:string): Promise<NelviWorkerJob> { return this.ws.request('jobs.cancel', { id }); }
  retryJob(id:string): Promise<NelviWorkerJob> { return this.ws.request('jobs.retry', { id }); }
  runtimeProviders(): Promise<{providers:NelviRuntimeProviderView[];timeoutMs:number}> { return this.ws.request('runtime.providers.list'); }
  resolveRuntimeProvider(kind:string,capabilities:string[]): Promise<NelviRuntimeProvider> { return this.ws.request('runtime.providers.resolve', { kind, capabilities }); }
  runtimeSessions(): Promise<{sessions:NelviRuntimeSession[]}> { return this.ws.request('runtime.sessions.list'); }
  runtimeSession(sessionId:string,context?:NelviClientContext,includeMetrics=false,verifyPhysical=false): Promise<NelviRuntimeSession> { return this.ws.request('runtime.sessions.get', { sessionId, includeMetrics, verifyPhysical }, { context }); }
  createRuntimeSession(runtimeKind:string,capabilities:string[],appId='',context?:NelviClientContext): Promise<NelviRuntimeSession> { return this.ws.request('runtime.sessions.create', { runtimeKind, capabilities, appId }, { context }); }
  startRuntimeSession(sessionId:string,payload:Record<string,unknown>={},context?:NelviClientContext): Promise<NelviRuntimeSession> { return this.ws.request('runtime.sessions.start', { sessionId, payload }, { context }); }
  attachRuntimeSession(sessionId:string,payload:Record<string,unknown>={},context?:NelviClientContext): Promise<NelviRuntimeSession> { return this.ws.request('runtime.sessions.attach', { sessionId, payload }, { context }); }
  resizeRuntimeSession(sessionId:string,width:number,height:number,context?:NelviClientContext): Promise<NelviRuntimeSession> { return this.ws.request('runtime.sessions.resize', { sessionId, payload:{width,height} }, { context }); }
  suspendRuntimeSession(sessionId:string,context?:NelviClientContext): Promise<NelviRuntimeSession> { return this.ws.request('runtime.sessions.suspend', { sessionId, payload:{} }, { context }); }
  terminateRuntimeSession(sessionId:string,context?:NelviClientContext): Promise<NelviRuntimeSession> { return this.ws.request('runtime.sessions.terminate', { sessionId, payload:{} }, { context }); }
  filesStatus(context?:NelviClientContext): Promise<NelviFilesStatus> { return this.ws.request('files.status', {}, { context }); }
  fileRoots(context?:NelviClientContext): Promise<{items:NelviFileRoot[]}> { return this.ws.request('files.roots', {}, { context }); }
  files(scope:NelviFileScope='user',path='/',options:{bundleId?:string;addonId?:string;context?:NelviClientContext}={}): Promise<{path:string;items:NelviFileMetadata[]}> { return this.ws.request('files.list', { scope, path, bundleId:options.bundleId, addonId:options.addonId }, { context: options.context }); }
  file(id:string,context?:NelviClientContext): Promise<NelviFileMetadata> { return this.ws.request('files.stat', { id }, { context }); }
  createFolder(scope:NelviFileScope,path:string,options:{bundleId?:string;addonId?:string;context?:NelviClientContext}={}): Promise<NelviFileMetadata> { return this.ws.request('files.folder.create', { scope, path, bundleId:options.bundleId, addonId:options.addonId }, { context:options.context }); }
  deleteFile(id:string,context?:NelviClientContext): Promise<{deleted:boolean;id:string;count:number}> { return this.ws.request('files.delete', { id }, { context }); }
  moveFile(id:string,path:string,context?:NelviClientContext): Promise<NelviFileMetadata> { return this.ws.request('files.move', { id, path }, { context }); }
  fileVersions(id:string,context?:NelviClientContext): Promise<{items:NelviFileVersion[]}> { return this.ws.request('files.versions.list', { id }, { context }); }
  restoreFileVersion(id:string,version:number,context?:NelviClientContext): Promise<NelviFileMetadata> { return this.ws.request('files.versions.restore', { id, version }, { context }); }
  setFileGrants(id:string,grants:Array<{principalType:'user'|'group';principalId:string;permissions:Array<'read'|'write'|'delete'>}>,context?:NelviClientContext): Promise<NelviFileMetadata> { return this.ws.request('files.grants.set', { id, grants }, { context }); }
  async uploadFile(file:Blob & {name?:string},scope:NelviFileScope,path:string,options:{overwrite?:boolean;bundleId?:string;addonId?:string;sourceId?:string;fileId?:string;expectedVersion?:number;context?:NelviClientContext}={}): Promise<NelviFileMetadata> {
    const ticket=await this.ws.request<NelviFileTransferTicket>('files.upload.create',{scope,path,id:options.fileId,expectedVersion:options.expectedVersion,bundleId:options.bundleId,addonId:options.addonId,sourceId:options.sourceId,size:file.size,overwrite:!!options.overwrite},{context:options.context});
    if(!ticket.uploadUrl||!ticket.transferToken) throw new Error(this.locale.t('api.uploadTicketMissing'));
    if(ticket.method&&ticket.method!=='PUT') throw new Error(this.locale.t('api.uploadMethodInvalid'));
    const response=await fetch(this.platform.fileDataPlaneUrl(ticket.uploadUrl),{method:'PUT',headers:{Authorization:`NelviFile ${ticket.transferToken}`},body:file});
    if(!response.ok){const detail=(await response.text()).trim();if(detail)console.warn('Nelvi upload failed:',detail);throw new Error(this.locale.t('api.uploadFailed',{status:response.status}));}
    return response.json() as Promise<NelviFileMetadata>;
  }
  async downloadFile(id:string,version?:number,context?:NelviClientContext): Promise<{blob:Blob;file:NelviFileMetadata;version:number}> {
    const ticket=await this.ws.request<NelviFileTransferTicket>('files.download.create',{id,version:version||0},{context});
    if(!ticket.downloadUrl||!ticket.transferToken||!ticket.file) throw new Error(this.locale.t('api.downloadTicketMissing'));
    const response=await fetch(this.platform.fileDataPlaneUrl(ticket.downloadUrl),{headers:{Authorization:`NelviFile ${ticket.transferToken}`}});
    if(!response.ok){const detail=(await response.text()).trim();if(detail)console.warn('Nelvi download failed:',detail);throw new Error(this.locale.t('api.downloadFailed',{status:response.status}));}
    return {blob:await response.blob(),file:ticket.file,version:ticket.version||ticket.file.version};
  }
  effectivePermissions(): Promise<NelviEffectivePermissions> { return this.ws.request('permissions.effective'); }
  permissionCatalog(): Promise<Array<{definition:NelviPermissionDefinition;source:unknown}>> { return this.ws.request('permissions.catalog'); }
  checkPermissions(permissions:string[]): Promise<{decisions:NelviPermissionDecision[]}> { return this.ws.request('permissions.check', { permissions }); }

  serviceAccounts(options:{limit?:number;cursor?:string;query?:string}={}): Promise<NelviListPage<NelviUser>> { return this.ws.request('service-accounts.list', options); }
  createServiceAccount(input:{username:string;displayName?:string;groupIds:string[]}): Promise<NelviUser> { return this.ws.request('service-accounts.create', input); }
  updateServiceAccount(input:{id:string;displayName?:string;enabled:boolean;groupIds:string[]}): Promise<NelviUser> { return this.ws.request('service-accounts.update', input); }
  deleteServiceAccount(id:string): Promise<{deleted:boolean;id:string}> { return this.ws.request('service-accounts.delete', { id }); }

  sessions(options:{userId?:string;all?:boolean;limit?:number;cursor?:string;query?:string} = {}): Promise<NelviListPage<NelviAuthSession>> { return this.ws.request('sessions.list', options); }
  revokeSession(id:string): Promise<{revoked:boolean;id:string}> { return this.ws.request('sessions.revoke', { id }); }
  revokeSessions(userId?:string,includeCurrent=false): Promise<{revoked:number;userId:string}> { return this.ws.request('sessions.revoke-all', { userId, includeCurrent }); }

  apiTokens(options:{userId?:string;limit?:number;cursor?:string;query?:string}={}): Promise<NelviListPage<NelviApiToken>> { return this.ws.request('tokens.list', options); }
  createApiToken(input:{userId?:string;name:string;expiresInSeconds?:number}): Promise<NelviApiTokenCreateResult> { return this.ws.request('tokens.create', input); }
  revokeApiToken(id:string): Promise<{revoked:boolean;id:string}> { return this.ws.request('tokens.revoke', { id }); }

  groups(options:{limit?:number;cursor?:string;query?:string}={}): Promise<NelviListPage<NelviGroup>> { return this.ws.request('groups.list', options); }
  createGroup(input: Pick<NelviGroup,'name'|'description'|'permissions'|'memberGroupIds'>): Promise<NelviGroup> { return this.ws.request('groups.create', input); }
  updateGroup(input: Pick<NelviGroup,'id'|'name'|'description'|'permissions'|'memberGroupIds'>): Promise<NelviGroup> { return this.ws.request('groups.update', input); }
  deleteGroup(id:string): Promise<{deleted:boolean;id:string}> { return this.ws.request('groups.delete', { id }); }

  entity<T extends Record<string,unknown> = Record<string,unknown>>(type:string,id:string): Promise<NelviEntityRecord<T>> { return this.ws.request('entities.get', { type, id }); }
  queryEntities<T extends Record<string,unknown> = Record<string,unknown>>(type:string, options: {query?:string;filter?:Record<string,unknown>;sort?:string;direction?:'asc'|'desc';offset?:number;limit?:number} = {}): Promise<NelviEntityPage<T>> { return this.ws.request('entities.query', { type, ...options }); }
  createEntity<T extends Record<string,unknown> = Record<string,unknown>>(type:string,data:T,idempotencyKey?:string): Promise<NelviEntityRecord<T>> { return this.ws.request('entities.create', { type, data }, { idempotencyKey }); }
  updateEntity<T extends Record<string,unknown> = Record<string,unknown>>(type:string,id:string,data:T,expectedRevision:number,idempotencyKey?:string): Promise<NelviEntityRecord<T>> { return this.ws.request('entities.update', { type, id, data, expectedRevision }, { idempotencyKey }); }
  deleteEntity(type:string,id:string,expectedRevision:number,idempotencyKey?:string): Promise<{deleted:boolean;type:string;id:string}> { return this.ws.request('entities.delete', { type, id, expectedRevision }, { idempotencyKey }); }



  narInstallations(): Promise<NelviNARInstallationList> { return this.ws.request('nar.installations.list'); }
  diagnoseNARInstallation(id:string): Promise<{diagnostics:{installationId:string;version:string;checkedAt:string;scope:string;status:'ready'|'blocked'|'attention';passed:number;failed:number;warnings:number;launchTested:boolean;checks:{id:string;component?:string;status:'pass'|'fail'|'warning';title:string;detail:string;action?:string}[]}}> { return this.ws.request('nar.installations.diagnose',{id},{timeoutMs:120000}); }
  inspectNARArtifact(fileId:string): Promise<NelviNARArtifactPreview> { return this.ws.request('nar.artifacts.inspect',{fileId},{timeoutMs:120000}); }
  installNARArtifact(fileId:string,expectedSha256?:string): Promise<{installation:NelviNARBundleInstallation;components:NelviNARComponent[]}> { return this.ws.request('nar.artifacts.install',{fileId,expectedSha256},{timeoutMs:120000}); }
  narBundleInstallations(): Promise<NelviNARBundleList> { return this.ws.request('nar.bundles.list'); }
  installNARBundle(fileId:string): Promise<{installation:NelviNARBundleInstallation}> { return this.ws.request('nar.bundles.install',{fileId},{timeoutMs:120000}); }
  setNARBundleEnabled(id:string,enabled:boolean): Promise<{installation:NelviNARBundleInstallation}> { return this.ws.request(enabled?'nar.bundles.enable':'nar.bundles.disable',{id},{timeoutMs:120000}); }
  uninstallNARBundle(id:string,deleteArtifacts=false): Promise<{installation:NelviNARBundleInstallation}> { return this.ws.request('nar.bundles.uninstall',{id,deleteArtifacts},{timeoutMs:120000}); }
  bundleInstallations(): Promise<NelviBundleList> { return this.ws.request('bundles.list'); }
  prepareBundle(fileId:string): Promise<{review:unknown;suggestedInstallationId:string;dryRun:'passed'}> { return this.ws.request('bundles.prepare',{fileId},{timeoutMs:120000}); }
  installBundle(stageId:string,installationId:string): Promise<{installation:NelviBundleInstallation;registry:NelviRegistrySnapshot}> { return this.ws.request('bundles.install',{stageId,installationId},{timeoutMs:120000}); }
  setBundleEnabled(id:string,enabled:boolean): Promise<{installation:NelviBundleInstallation;registry:NelviRegistrySnapshot}> { return this.ws.request(enabled?'bundles.enable':'bundles.disable',{id},{timeoutMs:120000}); }
  rollbackBundle(id:string): Promise<{installation:NelviBundleInstallation;registry:NelviRegistrySnapshot}> { return this.ws.request('bundles.rollback',{id},{timeoutMs:120000}); }
  uninstallBundle(id:string,deleteFiles=false): Promise<{installation:NelviBundleInstallation;registry:NelviRegistrySnapshot}> { return this.ws.request('bundles.uninstall',{id,deleteFiles},{timeoutMs:120000}); }

  executeCommand<T = unknown>(command:string,input:Record<string,unknown> = {},idempotencyKey?:string): Promise<T> { return this.ws.request('commands.execute', { command, input }, { idempotencyKey }); }
}
