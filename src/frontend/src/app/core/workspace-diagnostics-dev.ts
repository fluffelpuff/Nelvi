import type { DiagnosticReader, DiagnosticValue } from './workspace-diagnostics-contract';
export interface WorkspaceDiagnostic { at: string; kind: 'network'|'events'|'console'|'nexa'; operation: string; status: string; windowId: string; durationMs?: number; organizationId?: string; }
type Listener = (entry: WorkspaceDiagnostic) => void;
const listeners = new Set<Listener>();
const inspectors = new Map<symbol, {windowId:string;read:DiagnosticReader}>();
const identifier = (value:string):string => /^[a-zA-Z0-9._:-]{1,120}$/.test(value) ? value : 'redacted';
export function registerWorkspaceInspector(windowId:string,read:DiagnosticReader):()=>void {
 const key=Symbol();
 inspectors.set(key,{windowId,read});
 return ()=>{inspectors.delete(key);};
}
export function inspectWorkspace(allowedWindows:ReadonlySet<string>):DiagnosticValue[] {
 const out:DiagnosticValue[]=[];
 for(const item of inspectors.values()) {
  if(!allowedWindows.has(item.windowId))continue;
  try {out.push({windowId:item.windowId,details:item.read()});} catch {out.push({windowId:item.windowId,details:'unavailable'});}
  if(out.length>=100)break;
 }
 return out;
}
export function subscribeWorkspaceDiagnostics(listener:Listener):()=>void {
 listeners.add(listener);return ()=>{listeners.delete(listener);};
}
// Do not accept payloads, response bodies, state, source text or credentials.
export function workspaceDiagnostic(kind:WorkspaceDiagnostic['kind'],operation:string,status:string,windowId='',durationMs?:number,organizationId?:string):void {
 if(!listeners.size)return;
 const entry:WorkspaceDiagnostic={at:new Date().toISOString(),kind,operation:identifier(operation),status:identifier(status),windowId,...(organizationId?{organizationId}:{}),...(durationMs!==undefined?{durationMs:Math.round(durationMs)}:{})};
 for(const listener of listeners)try{listener(entry);}catch{/* Diagnostics cannot break the host operation. */}
}
export function beginWorkspaceRequest(method:string,windowId=''):(status:string)=>void {
 if(!listeners.size)return ()=>{};
 // A response initiated in an earlier console/session cannot leak into a new one.
 const original=[...listeners];const start=performance.now();
 return status=>{
  const entry:WorkspaceDiagnostic={at:new Date().toISOString(),kind:'network',operation:identifier(method),status:identifier(status),windowId,durationMs:Math.round(performance.now()-start)};
  for(const listener of original)if(listeners.has(listener))try{listener(entry);}catch{}
 };
}
