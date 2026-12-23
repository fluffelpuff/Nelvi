export type NelviAppPermission = string;
export interface NelviAppUser { id:string; kind?:'human'|'service'; username:string; displayName:string; role:string; }
export interface NelviAppContext {
  appId:string;
  bundleId?:string;
  bundleVersion?:string;
  windowId:string;
  user:NelviAppUser|null;
  permissions:string[];
  protocol:'nelvi/1';
  appProtocol:'nelvi-app/1';
}
export interface NelviEntityRecord<T extends Record<string,unknown>=Record<string,unknown>> { id:string; type:string; data:T; revision:number; createdAt:string; updatedAt:string; }
export interface NelviEntityPage<T extends Record<string,unknown>=Record<string,unknown>> { items:NelviEntityRecord<T>[]; total:number; offset:number; limit:number; }
export interface NelviNetworkSecretHeader { name:string; secret:string; prefix?:string; suffix?:string; }
export interface NelviNetworkRequest { method?:'GET'|'HEAD'|'POST'|'PUT'|'PATCH'|'DELETE'; url:string; headers?:Record<string,string>; body?:string; bodyBase64?:string; secretHeaders?:NelviNetworkSecretHeader[]; }
export interface NelviNetworkResponse { status:number; statusText:string; headers:Record<string,string[]>; bodyBase64:string; bytes:number; durationMs:number; finalUrl:string; redirectCount:number; }

export type NelviFileScope='system'|'user'|'bundle'|'addon'|'shared'|'temp';
export interface NelviFileMetadata { id:string; kind:'file'|'folder'; name:string; path:string; parentPath:string; scope:NelviFileScope; mime?:string; size:number; sha256?:string; version:number; temporary?:boolean; createdAt:string; updatedAt:string; }

export interface NelviAppApi {
  readonly ready:Promise<NelviAppContext>;
  readonly context:NelviAppContext|null;
  readonly currentUser:NelviAppUser|null;
  readonly dirty:boolean;
  readonly permissions:{ has(permission:string):boolean; all():string[] };
  rpc<T=unknown>(method:string,params?:Record<string,unknown>):Promise<T>;
  entities:{
    query<T extends Record<string,unknown>=Record<string,unknown>>(type:string,options?:Record<string,unknown>):Promise<NelviEntityPage<T>>;
    get<T extends Record<string,unknown>=Record<string,unknown>>(type:string,id:string):Promise<NelviEntityRecord<T>>;
    create<T extends Record<string,unknown>=Record<string,unknown>>(type:string,data:T):Promise<NelviEntityRecord<T>>;
    update<T extends Record<string,unknown>=Record<string,unknown>>(type:string,id:string,data:T,expectedRevision:number):Promise<NelviEntityRecord<T>>;
    delete(type:string,id:string,expectedRevision:number):Promise<{deleted:boolean;type:string;id:string}>;
  };
  commands:{ execute<T=unknown>(command:string,input?:Record<string,unknown>):Promise<T> };
  network:{ request(options:NelviNetworkRequest):Promise<NelviNetworkResponse> };
  files:{
    status():Promise<unknown>; roots():Promise<unknown>; list(scope?:NelviFileScope,path?:string,options?:Record<string,unknown>):Promise<{path:string;items:NelviFileMetadata[]}>; stat(id:string):Promise<NelviFileMetadata>; createFolder(scope:NelviFileScope,path:string,options?:Record<string,unknown>):Promise<NelviFileMetadata>; delete(id:string):Promise<unknown>; move(id:string,path:string):Promise<NelviFileMetadata>; versions(id:string):Promise<unknown>; restore(id:string,version:number):Promise<NelviFileMetadata>; upload(file:File,options?:{scope?:NelviFileScope;path?:string;overwrite?:boolean}):Promise<NelviFileMetadata>; download(id:string,version?:number):Promise<{blob:Blob;file:NelviFileMetadata;version:number}>;
  };
  window:{
    setTitle(title:string):Promise<unknown>;
    setIcon(icon:string):Promise<unknown>;
    setDirty(value:boolean):Promise<unknown>;
    minimize():Promise<unknown>;
    maximize():Promise<unknown>;
    restore():Promise<unknown>;
    close():Promise<unknown>;
  };
  notifications:{ show(message:string,tone?:'info'|'success'|'warning'|'error'):Promise<unknown> };
  ui:{ confirm(options:{title?:string;message:string;confirmLabel?:string;cancelLabel?:string}):Promise<boolean> };
  on<T=unknown>(topic:string,handler:(data:T,event:{topic:string;cursor?:number;time?:string})=>void):()=>void;
}

declare global { interface Window { NelviApp:NelviAppApi; } }
export {};
