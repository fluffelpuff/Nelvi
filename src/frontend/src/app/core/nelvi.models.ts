export const NELVI_PROTOCOL = 'nelvi/1' as const;
export const NELVI_PROTOCOL_VERSION = '1.0.0' as const;

export type NelviTheme = 'system' | 'light' | 'dark';
export type NelviWallpaperSource = 'nelvi' | 'unsplash';
export interface NelviExternalWallpaper { source:'unsplash'; photoId:string; imageUrl:string; previewUrl?:string; color?:string; description?:string; photographerName:string; photographerUrl:string; sourceUrl:string; }
export type NelviLocale = 'de-DE' | 'en-US';
export type NelviLocalePreference = 'auto' | NelviLocale;
export type NelviConnectionState = 'connecting' | 'connected' | 'reconnecting' | 'disconnected';
export type NelviPrincipalKind = 'human' | 'service';
export type NelviOrganizationRole = 'admin' | 'member';

export interface NelviPageInfo { nextCursor?: string; hasMore: boolean; }
export interface NelviListPage<T> { items: T[]; page: NelviPageInfo; }

export interface NelviUser {
  id: string;
  kind: NelviPrincipalKind;
  username: string;
  displayName: string;
  role: 'admin' | 'user';
  assignedRole?: 'admin' | 'user';
  enabled: boolean;
  groupIds: string[];
  homeOrganizationId?: string;
  organizationId?: string;
  organizationRole?: NelviOrganizationRole;
  createdAt: string;
  updatedAt: string;
}


export interface NelviOrganization { id:string; parentOrganizationId?:string; slug:string; name:string; enabled:boolean; system?:boolean; archivedAt?:string; createdAt:string; updatedAt:string; }
export interface NelviOrganizationContext { current?: NelviOrganization | null; organizations:NelviOrganization[]; selectionRequired:boolean; }

export interface NelviBranding {
  productName: string;
  organizationName: string;
  organizationLogoUrl: string;
  accentColor: string;
  logoUrl: string;
  iconUrl: string;
  defaultTheme: NelviTheme;
  defaultBackgroundColor: string;
  defaultWallpaperId: string;
}

export interface NelviDistributionBrandingPayload {
  distribution: { id:string; name:string; version:string };
  branding: { productName:string; logo:string; icon:string; accentColor:string };
  defaults: { theme:NelviTheme; backgroundColor:string; wallpaper:string; minimumLoadingMs?:number };
  assetBaseUrl: string;
}

export interface NelviUserSettings { theme: NelviTheme; accentColor: string; backgroundColor: string; wallpaperAccentColor: string; wallpaperAngle: number; glassClarity?: number; glassContrast?: boolean; wallpaperId: string; wallpaperSource:NelviWallpaperSource; wallpaperExternal?:NelviExternalWallpaper; locale: NelviLocalePreference; resolvedLocale?: NelviLocale; localeSource?:NelviLocaleSource; availableLocales?:NelviLocale[]; fallbackLocale?:NelviLocale; }
export type NelviLocaleSource = 'user'|'organization'|'instance'|'browser'|'fallback';
export interface NelviLocaleContext { preference:NelviLocalePreference; resolved:NelviLocale; source?:NelviLocaleSource; available:NelviLocale[]; fallback:NelviLocale; }

export interface NelviRuntimeStatus {
  version: string;
  protocol: string;
  goVersion: string;
  startedAt: string;
  uptimeSeconds: number;
  connections: number;
  goroutines: number;
  workers: number;
  queuedJobs: number;
  scheduledTasks: number;
  bundles: number;
  entities: number;
  commands: number;
  registryGeneration: number;
  outboxPending?: number;
  idempotencyRecords?: number;
  commandAuditRecords?: number;
  addons?: number;
  addonAuditRecords?: number;
  addonRuntime?: NelviAddonRuntimeStatus;
  workerRuntime?: NelviWorkerEngineStatus;
  workerCounts?: Record<string,number>;
  websocketOnly: boolean;
  controlPlane?: string;
  fileDataPlane?: string;
  files?: number;
  fileFolders?: number;
  fileBytes?: number;
}


export type NelviJobState = 'queued'|'running'|'retry'|'success'|'failed'|'dead'|'cancelled';
export interface NelviJobProgress { current?:number; total?:number; percent?:number; phase?:string; message?:string; }
export interface NelviWorkerEngineStatus { concurrency:number; active:number; completed:number; failed:number; retried:number; cancelled:number; recovered:number; pollIntervalMs:number; baseBackoffMs:number; maxBackoffMs:number; }
export interface NelviWorkerJob { id:string; organizationId?:string; type:string; state:NelviJobState; priority:number; ownerId:string; ownerUsername?:string; commandId?:string; attempts:number; maxAttempts:number; retryStrategy?:string; timeoutMs?:number; nextRunAt?:string; createdAt:string; updatedAt:string; startedAt?:string; finishedAt?:string; progress?:NelviJobProgress; errorCode?:string; errorMessage?:string; cancelRequested?:boolean; requestId?:string; traceId?:string; clientKind?:string; clientName?:string; appId?:string; accessScope?:string; result?:unknown; }
export interface NelviJobsStatus { engine:NelviWorkerEngineStatus; counts:Record<string,number>; }
export interface NelviJobsPage { items:NelviWorkerJob[]; counts:Record<string,number>; }


export type NelviFileScope = 'system'|'user'|'bundle'|'addon'|'shared'|'temp'|'external'|'storage-group';
export type NelviFileKind = 'file'|'folder';
export interface NelviFileGrant { principalType:'user'|'group'; principalId:string; permissions:Array<'read'|'write'|'delete'>; }
export interface NelviFileMetadata { id:string; organizationId?:string; kind:NelviFileKind; name:string; path:string; parentPath:string; scope:NelviFileScope; sourceId?:string; ownerId?:string; ownerUsername?:string; bundleId?:string; addonId?:string; mime?:string; size:number; sha256?:string; version:number; grants:NelviFileGrant[]; temporary?:boolean; expiresAt?:string; createdAt:string; updatedAt:string; }
export interface NelviFileVersion { version:number; sha256:string; mime:string; size:number; createdAt:string; }
export interface NelviFilesStatus { files:number; folders:number; bytes:number; maxUploadBytes:number; transferTtlMs:number; tempTtlMs:number; backend:string; }
export interface NelviFileRoot { scope:NelviFileScope; path:string; label:string; sourceId?:string; }
export interface NelviFileTransferTicket { uploadUrl?:string; downloadUrl?:string; method?:'PUT'; transferToken:string; header:string; expiresAt:string; maxBytes?:number; file?:NelviFileMetadata; version?:number; }

export interface NelviProtocolDescriptor { name: string; version: string; }

export interface NelviBootstrapPayload {
  version: string;
  protocol: NelviProtocolDescriptor;
  user: NelviUser;
  organization: NelviOrganizationContext;
  settings: NelviUserSettings;
  locale: NelviLocaleContext;
  branding: NelviBranding;
  runtime: NelviRuntimeStatus;
  coreModel: { version: string; registryGeneration: number };
  permissions: string[];
  registry: NelviRegistrySummary;
}

export interface NelviSystemInfo {
  edition: "basic" | "enterprise";
  version: string;
  build: string;
  architecture: string;
  backend: string;
  transport: string;
  protocol: NelviProtocolDescriptor;
  dataStore: string;
  runtime: NelviRuntimeStatus;
  branding: NelviBranding;
  coreModel: { version: string; registryGeneration: number };
  registry: NelviRegistrySummary;
}

export interface NelviProtocolIdentity {
  id: string;
  kind?: NelviPrincipalKind;
  username: string;
  displayName: string;
  role: string;
}

export interface NelviProtocolSession {
  id?: string;
  authenticated: boolean;
  resumed?: boolean;
  expiresAt?: string;
  user?: NelviProtocolIdentity;
}

export interface NelviProtocolCapabilities {
  requests: boolean;
  events: boolean;
  streams: boolean;
  progress: boolean;
  cancel: boolean;
  reconnect: boolean;
  eventReplay: boolean;
  workspaceSession: boolean;
}

export interface NelviProtocolWorkspaceContext {
  resumeAttempted?: boolean;
  attached: boolean;
  resumed?: boolean;
  sessionId?: string;
  leaseGeneration?: number;
  expiresAt?: string;
  renewAt?: string;
  error?: NelviProtocolErrorBody;
}

export interface NelviProtocolWelcome {
  protocol: typeof NELVI_PROTOCOL;
  type: 'welcome';
  id: string;
  version: string;
  connectionId: string;
  server: { version: string; build: string; releaseType?: string; buildMode?: string; implementation?: string };
  capabilities: NelviProtocolCapabilities;
  heartbeat: { intervalMs: number; timeoutMs: number };
  session: NelviProtocolSession;
  workspace: NelviProtocolWorkspaceContext;
  replay: {
    requestedCursor: number;
    earliestCursor?: number;
    latestCursor?: number;
    count: number;
    gap: boolean;
  };
  time: string;
}

export interface NelviClientContext {
  locale?: string;
  timezone?: string;
  bundleId?: string;
  appId?: string;
  appInstanceId?: string;
  windowId?: string;
  windowType?: string;
  /** Core-issued Compose app grant, never inherited from a public page. */
  composeGrant?: string;
}

export interface NelviMessageContext {
  connectionId: string;
  auth: {
    authenticated: boolean;
    user?: NelviProtocolIdentity;
    sessionId?: string;
    expiresAt?: string;
  };
  client?: NelviClientContext;
}

export interface NelviProtocolErrorBody {
  code: string;
  message: string;
  messageKey?: string;
  category: string;
  retryable: boolean;
  details?: unknown;
}

export interface NelviRpcResponse<T = unknown> {
  protocol: typeof NELVI_PROTOCOL;
  type: 'response';
  id: string;
  ok: boolean;
  result?: T;
  error?: NelviProtocolErrorBody;
  context?: NelviMessageContext;
  meta?: { traceId: string; startedAt: string; durationMs: number };
  time: string;
}

export interface NelviRpcEvent<T = unknown> {
  protocol: typeof NELVI_PROTOCOL;
  type: 'event';
  id: string;
  cursor: number;
  topic: string;
  organizationId?: string;
  data: T;
  replay?: boolean;
  context?: NelviMessageContext;
  time: string;
}

export interface NelviProgressValue<T = unknown> {
  current?: number;
  total?: number;
  percent?: number;
  phase?: string;
  message?: string;
  data?: T;
}

export interface NelviProgressMessage<T = unknown> {
  protocol: typeof NELVI_PROTOCOL;
  type: 'progress';
  requestId: string;
  sequence: number;
  progress: NelviProgressValue<T>;
  time: string;
}

export interface NelviRequestOptions<TProgress = unknown> {
  timeoutMs?: number;
  signal?: AbortSignal;
  context?: NelviClientContext;
  idempotencyKey?: string;
  onProgress?: (progress: NelviProgressValue<TProgress>, message: NelviProgressMessage<TProgress>) => void;
}

export interface NelviStreamDescriptor {
  streamId: string;
  direction: 'server-to-client';
  contentType: string;
  metadata?: Record<string, unknown>;
}

export interface NelviStreamChunk<T = unknown> {
  protocol: typeof NELVI_PROTOCOL;
  type: 'stream.chunk';
  streamId: string;
  sequence: number;
  data: T;
  time: string;
}

export interface NelviStreamEnd {
  protocol: typeof NELVI_PROTOCOL;
  type: 'stream.end';
  streamId: string;
  sequence: number;
  summary?: unknown;
  time: string;
}

export interface NelviStreamErrorMessage {
  protocol: typeof NELVI_PROTOCOL;
  type: 'stream.error';
  streamId: string;
  error: NelviProtocolErrorBody;
  time: string;
}

export interface NelviReadableStream<T = unknown> extends AsyncIterable<T> {
  readonly descriptor: NelviStreamDescriptor;
  readonly closed: Promise<unknown>;
  cancel(reason?: string): Promise<boolean>;
}

export type NelviValueType = 'string' | 'integer' | 'number' | 'boolean' | 'enum' | 'datetime' | 'duration' | 'object' | 'array' | 'entity-ref' | 'file' | 'secret';

export interface NelviFieldConstraints {
  minLength?: number;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
  pattern?: string;
  format?: string;
}

export interface NelviEnumOption { value: string; label: string; }

export interface NelviFieldDefinition {
  id: string;
  label: string;
  description?: string;
  type: NelviValueType;
  required?: boolean;
  readOnly?: boolean;
  searchable?: boolean;
  sortable?: boolean;
  sensitive?: boolean;
  default?: unknown;
  enum?: NelviEnumOption[];
  object?: NelviObjectSchema;
  items?: NelviFieldDefinition;
  entityTypes?: string[];
  constraints?: NelviFieldConstraints;
}

export interface NelviObjectSchema { fields?: NelviFieldDefinition[]; additionalProperties?: boolean; }
export interface NelviEntityPermissions { read: string; create?: string; update?: string; delete?: string; }
export interface NelviEntityDefinition {
  id: string; version: string; label: string; pluralLabel: string; description?: string; icon?: string; displayField?: string;
  fields: NelviFieldDefinition[]; relations?: Array<{ id: string; label: string; targetTypes: string[]; multiple?: boolean; required?: boolean }>;
  permissions: NelviEntityPermissions;
}
export interface NelviCommandDefinition {
  id: string; version: string; label: string; description?: string; permission: string; execution: 'sync'|'worker'|'addon'; idempotent?: boolean;
  timeoutMs?: number; retry?: { maxAttempts?: number; strategy?: 'fixed'|'exponential' }; input?: NelviObjectSchema; output?: NelviObjectSchema; emits?: string[];
  handler?: { kind: 'entity.create'|'entity.update'|'entity.delete'; entityType?: string };
  addon?: string;
}
export interface NelviEventDefinition { id: string; version: string; label: string; description?: string; permission: string; replay?: boolean; payload?: NelviObjectSchema; }
export interface NelviAddonDefinition { id:string; name:string; description?:string; runtime:'php'; protocol:'nelvi.addon/1'; entry:string; permissions?:string[]; timeoutMs?:number; memoryMb?:number; }
export interface NelviRegisteredAddon { definition:NelviAddonDefinition; source:NelviRegistrySource; }
export interface NelviAddonRuntimeStatus { protocol:'nelvi.addon/1'; phpBinary:string; phpAvailable:boolean; defaultTimeoutMs:number; defaultMemoryMb:number; maxConcurrent:number; active:number; completed:number; failed:number; }
export interface NelviAddonAuditEntry { id:string; time:string; userId?:string; username?:string; requestId?:string; commandId:string; addonId:string; bundleId:string; outcome:'success'|'error'; durationMs:number; errorCode?:string; }
export interface NelviAddonStatus { runtime:NelviAddonRuntimeStatus; addons:NelviRegisteredAddon[]; auditRecords:number; }
export interface NelviAddonAuditPage { items:NelviAddonAuditEntry[]; total:number; }
export interface NelviPermissionDefinition { id: string; label: string; description?: string; dangerous?: boolean; }
export interface NelviCapabilityDefinition { id: string; label: string; description?: string; interfaceVersion: string; cardinality?: 'single'|'multiple'; }
export interface NelviRegistrySource { kind: 'core'|'bundle'|'nar'; id: string; version: string; }
export interface NelviBundleInfo { id: string; name: string; version: string; description?: string; publisher?: string; path?: string; }
export interface NelviSchemaSummary { id:string; version:string; kind:'entity-data'|'command-input'|'command-output'|'event-payload'|'settings'|'custom'; resource?:string; format:string; sha256:string; deprecated?:boolean; source:NelviRegistrySource; }
export interface NelviSchemaMigration { definition:{schema:string;from:string;to:string;mode:'validate';reversible?:boolean}; source:NelviRegistrySource; }
export interface NelviSchemaChange { id:string; kind:string; sourceBundle:string; change:'added'|'removed'|'updated'; fromVersion?:string; toVersion?:string; contractChanged?:boolean; migrationRequired?:boolean; migrationPath?:string[]; }
export interface NelviSchemaTransitionReport { changes:NelviSchemaChange[]; }
/** Canonical Workspace-only NAR resource RPC contracts (Core Build 019). */
export interface NelviAppResourceMetadata {
  id: string;
  type: string;
  mediaType: string;
  sha256: string;
  size: number;
}
export interface NelviAppResourceManifest {
  appId: string;
  version: string;
  bundleVersion: string;
  resources: readonly NelviAppResourceMetadata[];
  localeResources: Readonly<Record<string, string>>;
  defaultLocale: string;
}
export interface NelviAppResourceContent extends NelviAppResourceMetadata {
  appId: string;
  version: string;
  bundleVersion: string;
  resourceId: string;
  encoding: 'utf8' | 'base64';
  content: string;
}

export interface NelviAppWindowDefinition { id?:string; title?:string; uiResource?:string; initial?:boolean; width?:number; height?:number; minWidth?:number; minHeight?:number; singleton?:boolean; resizable?:boolean; allowMaximize?:boolean; controls?:'standard'|'close-only'; resizeWidth?:boolean; resizeHeight?:boolean; fixed?:boolean; }
export interface NelviAppFileAssociation { mimeTypes?:string[]; extensions?:string[]; }
export interface NelviAppServiceDependency { serviceId:string; version?:string; methods:string[]; }
export interface NelviRegisteredApp { type?:'native-linux'; id:string; name:string; description?:string; keywords?:string[]; icon?:string; system?:boolean; launchPermission?:string; permissions?:string[]; window?:NelviAppWindowDefinition; windows?:NelviAppWindowDefinition[]; fileAssociations?:NelviAppFileAssociation[]; pickFileOnLaunch?:boolean; serviceDependencies?:NelviAppServiceDependency[]; singleInstance?:boolean; bundleId?:string; bundleVersion?:string; sourceKind?:'core'|'bundle'|'nar'; localeResources?:Record<string,string>; defaultLocale?:string; }
export interface NelviRegistrySnapshot {
  generation: number; loadedAt: string; coreModel: string; protocol: string; bundles: NelviBundleInfo[];
  apps: Array<{ definition: NelviRegisteredApp; source: NelviRegistrySource }>;
  addons: NelviRegisteredAddon[];
  entities: Array<{ definition: NelviEntityDefinition; source: NelviRegistrySource }>;
  commands: Array<{ definition: NelviCommandDefinition; source: NelviRegistrySource }>;
  events: Array<{ definition: NelviEventDefinition; source: NelviRegistrySource }>;
  permissions: Array<{ definition: NelviPermissionDefinition; source: NelviRegistrySource }>;
  capabilities: Array<{ definition: NelviCapabilityDefinition; source: NelviRegistrySource }>;
  providers: Array<{ capability:string; interfaceVersion:string; provider:string; priority?:number }>;
  capabilityRequirements: Array<{ bundleId:string; id:string; interfaceVersion:string; optional:boolean; satisfied:boolean; providers:number }>;
  schemas: NelviSchemaSummary[];
  schemaMigrations: NelviSchemaMigration[];
  networkPolicies: NelviRegisteredNetworkPolicy[];
}
export interface NelviGroup { id:string; name:string; description?:string; permissions:string[]; memberGroupIds?:string[]; system?:boolean; createdAt:string; updatedAt:string; }
export interface NelviAuthSession {
  id:string;
  userId:string;
  clientName?:string;
  clientKind?:'web'|'desktop'|'service';
  clientVersion?:string;
  clientPlatform?:string;
  installationId?:string;
  createdAt:string;
  expiresAt:string;
  principal:NelviUser;
  current:boolean;
}
export interface NelviApiToken {
  id:string;
  userId:string;
  name:string;
  prefix:string;
  createdAt:string;
  expiresAt:string;
  lastUsedAt?:string;
  principal:NelviUser;
}
export interface NelviApiTokenCreateResult { token:string; metadata:Omit<NelviApiToken,'principal'>; displayOnce:true; }
export interface NelviPermissionDecision { permission:string; registered:boolean; allowed:boolean; sources:Array<{kind:string;id:string;name?:string}>; }
export interface NelviCommandAuditMutation { operation:'create'|'update'|'delete'; type:string; id:string; before?:NelviEntityRecord; after?:NelviEntityRecord; }
export interface NelviCommandAuditEntry { id:string; time:string; userId:string; username:string; commandId:string; requestId:string; traceId?:string; clientKind?:string; clientName?:string; resultSha256:string; mutations?:NelviCommandAuditMutation[]; events?:string[]; }
export interface NelviCommandAuditPage { items:NelviCommandAuditEntry[]; total:number; }

export interface NelviNetworkTarget { host:string; schemes?:string[]; ports?:number[]; methods?:string[]; allowPrivate?:boolean; rateLimitPerMinute?:number; maxResponseBytes?:number; }
export interface NelviNetworkPolicy { permission:string; targets:NelviNetworkTarget[]; }
export interface NelviRegisteredNetworkPolicy { definition:NelviNetworkPolicy; source:NelviRegistrySource; }
export interface NelviNetworkGatewayStatus { version:string; defaultTimeoutMs:number; dialTimeoutMs:number; maxRequestBytes:number; defaultMaxResponseBytes:number; maxRedirects:number; defaultRateLimitPerMinute:number; proxyMode:string; cookieJar:boolean; dnsValidation:string; }
export interface NelviNetworkStatus { gateway:NelviNetworkGatewayStatus; systemPolicy:{consumerKind:string;consumerId:string;targets:NelviNetworkTarget[]}; bundlePolicies:NelviRegisteredNetworkPolicy[]; auditRecords:number; }
export interface NelviNetworkAuditEntry { id:string; time:string; outcome:'success'|'error'; errorCode?:string; userId?:string; username?:string; requestId?:string; clientKind?:string; clientName?:string; consumerKind:string; consumerId:string; bundleId?:string; method:string; scheme?:string; host?:string; port?:number; path?:string; statusCode?:number; durationMs?:number; responseBytes?:number; secretCount?:number; }
export interface NelviNetworkAuditPage { items:NelviNetworkAuditEntry[]; total:number; }
export interface NelviNetworkRequest { method?:'GET'|'HEAD'|'POST'|'PUT'|'PATCH'|'DELETE'; url:string; headers?:Record<string,string>; body?:string; bodyBase64?:string; secretHeaders?:Array<{name:string;secret:string;prefix?:string;suffix?:string}>; }
export interface NelviNetworkResponse { status:number; statusText:string; headers:Record<string,string[]>; bodyBase64:string; bytes:number; durationMs:number; finalUrl:string; redirectCount:number; }

export type NelviSecretScope = 'system'|'bundle'|'addon';
export interface NelviSecretsStatus { configured:boolean; locked:boolean; provider?:string; keyId?:string; secrets:number; auditRecords:number; maxValueBytes:number; }
export interface NelviSecretMetadata { id:string; name:string; description?:string; scope:NelviSecretScope; scopeId?:string; reference:string; revision:number; algorithm:string; keyId:string; createdAt:string; updatedAt:string; }
export interface NelviSecretAuditEntry { id:string; time:string; action:string; secretId:string; reference:string; scope:NelviSecretScope; scopeId?:string; revision?:number; userId?:string; username?:string; requestId?:string; clientKind?:string; clientName?:string; consumerKind?:string; consumerId?:string; purpose?:string; }
export interface NelviSecretAuditPage { items:NelviSecretAuditEntry[]; total:number; }

export interface NelviEffectivePermissions { permissions:string[]; groups:string[]; admin:boolean; }
export interface NelviEntityRecord<T extends Record<string, unknown> = Record<string, unknown>> { id:string; type:string; data:T; revision:number; createdAt:string; updatedAt:string; }
export interface NelviEntityPage<T extends Record<string, unknown> = Record<string, unknown>> { items:Array<NelviEntityRecord<T>>; total:number; offset:number; limit:number; }
export interface NelviAppCatalogItem { app:{definition:NelviRegisteredApp;source:NelviRegistrySource}; entityTypes:string[]; events:string[]; }
export interface NelviAppCatalog { generation:number; apps:NelviAppCatalogItem[]; }
export interface NelviRegistrySummary { bundles:number; apps:number; addons?:number; entities:number; commands:number; events:number; permissions:number; capabilities:number; providers?:number; schemas?:number; }

export type NelviRuntimeProviderState = 'online'|'draining';
export type NelviRuntimeSessionState = 'pending'|'starting'|'running'|'suspended'|'stopping'|'terminated'|'failed';
export interface NelviRuntimeProvider {
  id:string; nodeId?:string; kind:string; version:string; endpoint?:string; capabilities:string[];
  priority?:number; maxSessions?:number; state:NelviRuntimeProviderState; registeredAt:string; lastSeenAt:string;
  metadata?:Record<string,unknown>;
}
export interface NelviRuntimeProviderView { provider:NelviRuntimeProvider; activeSessions:number; }
export interface NelviRuntimeSession {
  accessScope?:string; // Opaque Core-assigned Workspace admission.
  nativeLifecycle?: {bootId?:string;controllerId?:string;recoveryTarget?:"running"|"suspended"};
  resourceObservation?: {available:boolean;observedAt:string;metrics?:{cpuPercent?:string;memoryUsage?:string;memoryPercent?:string;pids?:string}};
  native?: {bundleId:string; artifactSha256:string; appInstanceId:string; windowId:string; windowType:string; workspaceSessionId?:string; workspaceGeneration?:number};
  id:string; providerId:string; runtimeKind:string; organizationId:string; userId:string; appId?:string;
  state:NelviRuntimeSessionState; requiredCapabilities?:string[]; attachment?:Record<string,unknown>;
  lastError?:string; createdAt:string; updatedAt:string;
}

export interface NelviNARComponent {
  id:string;
  kind:'app'|'service'|'addon'|string;
  format:string;
  version:string;
  name:string;
  sha256:string;
  signed:boolean;
  runtime?:string;
  permissionCount?:number;
  windowCount?:number;
  workerCount?:number;
  scheduleCount?:number;
  installationId?:string;
  ownerName?:string;
  sourceType?:'core'|'distribution'|'deployment'|'manual'|string;
  bundleId?:string;
  managed?:boolean;
  enabled?:boolean;
  status?:string;
}
export interface NelviNARBundleInstallation {
  id:string;
  bundleId:string;
  artifactKind:'app'|'service'|'addon'|'bundle'|string;
  format:string;
  sourceType:'core'|'distribution'|'deployment'|'manual'|string;
  version:string;
  name:string;
  sha256:string;
  signed:boolean;
  required:boolean;
  removable:boolean;
  disableable:boolean;
  replaceable:boolean;
  managed:boolean;
  managedSource?:string;
  desiredState?:'enabled'|string;
  mutable:boolean;
  enabled:boolean;
  status:'enabled'|'disabled'|'broken'|string;
  error?:string;
  installedAt:string;
  updatedAt:string;
  componentCount:number;
  appCount:number;
  serviceCount:number;
  addonCount:number;
  components:NelviNARComponent[];
}
export type NelviNARInstallation = NelviNARBundleInstallation;
export interface NelviNARBundleList { installations:NelviNARBundleInstallation[]; format:'nelvi.bundle'; extension:'.nbundle'; }
export interface NelviNARInstallationList { installations:NelviNARInstallation[]; formats:string[]; extensions:string[]; }
export interface NelviNARArtifactPreview {
  fileId:string; fileName:string;
  artifact:{format:string;extension:string;artifactKind:string;id:string;version:string;name:string;publisher?:string;sha256:string;signed:boolean;permissionCount:number;componentCount:number;appCount:number;serviceCount:number;addonCount:number;components:NelviNARComponent[]};
  components:NelviNARComponent[];
}

export interface NelviBundleInstallation {
  id:string;
  bundleId:string;
  name:string;
  currentVersion:string;
  previousVersion?:string;
  enabled:boolean;
  signed:boolean;
  publisher?:string;
  installedAt:string;
  updatedAt:string;
  versions:string[];
}
export interface NelviBundleReview {
  stageId:string;
  filename:string;
  archiveSha256:string;
  signed:boolean;
  signature?:{algorithm:string;publicKey:string;verified:boolean};
  manifest:{id:string;name:string;version:string;description?:string;publisher?:string;permissions?:NelviPermissionDefinition[];apps?:NelviRegisteredApp[];addons?:NelviAddonDefinition[];entities?:NelviEntityDefinition[];commands?:NelviCommandDefinition[];events?:NelviEventDefinition[];schemas?:Array<{id:string;version:string;kind:'settings'|'custom';path:string;resource?:string;deprecated?:boolean}>;schemaMigrations?:Array<{schema:string;from:string;to:string;mode:'validate';reversible?:boolean}>;requiresCapabilities?:Array<{id:string;interfaceVersion:string;optional?:boolean}>;provides?:Array<{capability:string;interfaceVersion:string;provider:string;priority?:number}>};
  existing?:NelviBundleInstallation;
  newPermissions?:string[];
  removedPermissions?:string[];
  schemaTransition?:NelviSchemaTransitionReport;
  createdAt:string;
}
export interface NelviBundleList { installations:NelviBundleInstallation[]; upload:'file-service'; }
export interface NelviBundleUploadReview { review:NelviBundleReview; suggestedInstallationId:string; dryRun:'passed'; }
