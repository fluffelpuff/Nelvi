import { Injectable, signal } from '@angular/core';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviCommandContext, NelviCommandSurface, NelviUiCommandOption, NelviUiCommandRegistration, NelviUiCommandState, NelviUiCommandView } from './nelvi-command.models';

type ScopeKind='window'|'instance'|'global';
type ResolvedCommand={command:NelviUiCommandRegistration;scope:ScopeKind;scopeId:string};
type ContextResolver=()=>NelviCommandContext;

@Injectable({providedIn:'root'})
export class NelviCommandService {
  private readonly windows=new Map<string,Map<string,NelviUiCommandRegistration>>();
  private readonly instances=new Map<string,Map<string,NelviUiCommandRegistration>>();
  private readonly global=new Map<string,NelviUiCommandRegistration>();
  private readonly contexts=new Map<string,ContextResolver>();
  private readonly selections=new Map<string,unknown>();
  private readonly busy=new Set<string>();
  readonly revision=signal(0);

  constructor(private readonly runtime:NelviRuntimeService) {}

  register(windowId:string,command:NelviUiCommandRegistration):()=>void {
    const commands=this.windows.get(windowId)||new Map<string,NelviUiCommandRegistration>();
    commands.set(command.id,command); this.windows.set(windowId,commands); this.bump();
    return()=>this.unregister(windowId,command.id);
  }

  registerInstance(instanceId:string,command:NelviUiCommandRegistration):()=>void {
    const commands=this.instances.get(instanceId)||new Map<string,NelviUiCommandRegistration>();
    commands.set(command.id,command); this.instances.set(instanceId,commands); this.bump();
    return()=>{const current=this.instances.get(instanceId);if(current?.delete(command.id))this.bump();};
  }

  registerGlobal(command:NelviUiCommandRegistration):()=>void {
    this.global.set(command.id,command); this.bump();
    return()=>{this.global.delete(command.id);this.bump();};
  }

  replaceWindow(windowId:string,commands:readonly NelviUiCommandRegistration[]):void {
    this.windows.set(windowId,new Map(commands.map(c=>[c.id,c]))); this.bump();
  }

  replaceInstance(instanceId:string,commands:readonly NelviUiCommandRegistration[]):void {
    this.instances.set(instanceId,new Map(commands.map(c=>[c.id,c]))); this.bump();
  }

  bindWindowContext(windowId:string,resolver:ContextResolver):()=>void {
    this.contexts.set(windowId,resolver); this.bump();
    return()=>{if(this.contexts.get(windowId)===resolver){this.contexts.delete(windowId);this.selections.delete(windowId);this.bump();}};
  }

  setSelection(windowId:string,selection:unknown):void {
    if(selection===undefined||selection===null)this.selections.delete(windowId);else this.selections.set(windowId,selection);
    this.bump();
  }

  clearWindow(windowId:string):void {
    const commands=this.windows.delete(windowId); const context=this.contexts.delete(windowId); const selection=this.selections.delete(windowId);
    if(commands||context||selection)this.bump();
  }

  clearInstance(instanceId:string):void { if(this.instances.delete(instanceId))this.bump(); }

  unregister(windowId:string,id:string):void {
    const commands=this.windows.get(windowId); if(commands?.delete(id))this.bump();
  }

  context(windowId?:string,surface?:NelviCommandSurface):NelviCommandContext {
    const base=windowId ? (this.contexts.get(windowId)?.()||{windowId}) : {};
    const identity={userId:this.runtime.user()?.id,organizationId:this.runtime.organization()?.id};
    const selection=windowId?this.selections.get(windowId):undefined;
    const focus=this.focusFor(windowId);
    return {...identity,...base,...(selection===undefined?{}:{selection}),...(focus?{focus}:{}),...(surface?{surface}:{})};
  }

  get(windowId:string|undefined,id:string,surface?:NelviCommandSurface):NelviUiCommandView|undefined {
    this.revision(); const ctx=this.context(windowId,surface); const resolved=this.resolve(ctx,id);
    return resolved?this.view(resolved,ctx):undefined;
  }

  list(windowId?:string,surface?:NelviCommandSurface):NelviUiCommandView[] {
    this.revision(); const ctx=this.context(windowId,surface); const values:ResolvedCommand[]=[]; const seen=new Set<string>();
    if(windowId){
      const local=this.windows.get(windowId);
      if(local)for(const command of local.values()){values.push({command,scope:'window',scopeId:windowId});seen.add(command.id);}
    }
    if(ctx.appInstanceId){
      const instance=this.instances.get(ctx.appInstanceId);
      if(instance)for(const command of instance.values())if(!seen.has(command.id)){values.push({command,scope:'instance',scopeId:ctx.appInstanceId});seen.add(command.id);}
    }
    for(const command of this.global.values())if(!seen.has(command.id))values.push({command,scope:'global',scopeId:'global'});
    return values.map(item=>this.view(item,ctx)).filter(command=>command.visible&&this.allowedOnSurface(command,surface,ctx));
  }

  async execute(windowId:string|undefined,id:string,option?:NelviUiCommandOption,surface:NelviCommandSurface='api'):Promise<boolean> {
    const ctx=this.context(windowId,surface); const resolved=this.resolve(ctx,id); if(!resolved)return false;
    const key=this.busyKey(resolved,id); const state=this.state(resolved.command,key,ctx);
    if(!state.visible||!state.enabled||state.busy||!this.allowedOnSurface(this.view(resolved,ctx),surface,ctx))return false;
    this.busy.add(key); this.bump();
    try { await resolved.command.execute(ctx,option); return true; }
    finally { this.busy.delete(key); this.bump(); }
  }

  async executeShortcut(windowId:string|undefined,event:KeyboardEvent):Promise<boolean> {
    const pressed=this.shortcutFromEvent(event); if(!pressed)return false;
    const editable=this.editableTarget(event.target);
    const command=this.list(windowId,'shortcut').find(item=>this.normalize(item.shortcut||'')===pressed&&(!editable||item.allowInInput));
    if(!command)return false;
    event.preventDefault(); event.stopPropagation(); await this.execute(windowId,command.id,undefined,'shortcut'); return true;
  }

  shortcutConflicts(windowId?:string):Array<{shortcut:string;commands:string[]}> {
    const byShortcut=new Map<string,string[]>();
    for(const command of this.list(windowId)){
      const shortcut=this.normalize(command.shortcut||''); if(!shortcut)continue;
      const ids=byShortcut.get(shortcut)||[]; ids.push(command.id); byShortcut.set(shortcut,ids);
    }
    return [...byShortcut.entries()].filter(([,ids])=>ids.length>1).map(([shortcut,commands])=>({shortcut,commands}));
  }

  invalidate():void { this.bump(); }

  private resolve(ctx:NelviCommandContext,id:string):ResolvedCommand|undefined {
    if(ctx.windowId){const local=this.windows.get(ctx.windowId)?.get(id);if(local)return{command:local,scope:'window',scopeId:ctx.windowId};}
    if(ctx.appInstanceId){const instance=this.instances.get(ctx.appInstanceId)?.get(id);if(instance)return{command:instance,scope:'instance',scopeId:ctx.appInstanceId};}
    const global=this.global.get(id); return global?{command:global,scope:'global',scopeId:'global'}:undefined;
  }

  private view(resolved:ResolvedCommand,ctx:NelviCommandContext):NelviUiCommandView {
    return{...resolved.command,...this.state(resolved.command,this.busyKey(resolved,resolved.command.id),ctx),scope:resolved.scope,context:ctx};
  }

  private state(command:NelviUiCommandRegistration,busyKey:string,ctx:NelviCommandContext):NelviUiCommandState {
    const state=command.state?.(ctx)||{};
    return{visible:state.visible!==false,enabled:state.enabled!==false,checked:state.checked===true,busy:state.busy===true||this.busy.has(busyKey),value:state.value};
  }

  private allowedOnSurface(command:NelviUiCommandView,surface?:NelviCommandSurface,ctx?:NelviCommandContext):boolean {
    if(surface==='palette')return command.palette!==false;
    if(surface==='context-menu'){
      if(!command.contextMenu)return false;
      const kind=String((ctx?.selection && typeof ctx.selection==='object' && 'kind' in ctx.selection ? (ctx.selection as {kind:unknown}).kind : 'background')||'background');
      return !command.contextKind?.length || command.contextKind.includes(kind);
    }
    return true;
  }

  private busyKey(resolved:ResolvedCommand,id:string):string{return`${resolved.scope}:${resolved.scopeId}:${id}`;}
  private bump():void{this.revision.update(value=>value+1);}
  private shortcutFromEvent(event:KeyboardEvent):string {
    // Browser extensions, synthetic events or a stale event bridge may deliver
    // an incomplete KeyboardEvent. Ignore it rather than breaking the shell's
    // global keydown handler with an unhandled promise rejection.
    const key=event.key;
    if(typeof key!=='string'||key.length===0||['Control','Meta','Alt','Shift'].includes(key))return'';
    return [event.ctrlKey||event.metaKey?'Ctrl':'',event.altKey?'Alt':'',event.shiftKey?'Shift':'',key.length===1?key.toUpperCase():key].filter(Boolean).join('+');
  }
  private normalize(raw:string):string {
    return raw.split('+').map(part=>{const value=part.trim().toLowerCase();if(['ctrl','control','cmd','meta'].includes(value))return'Ctrl';if(value==='alt')return'Alt';if(value==='shift')return'Shift';return part.trim().length===1?part.trim().toUpperCase():part.trim();}).filter(Boolean).join('+');
  }
  private editableTarget(target:EventTarget|null):boolean {
    const element=target instanceof Element?target:null; return !!element?.closest('input,textarea,select,[contenteditable="true"]');
  }
  private focusFor(windowId?:string):NelviCommandContext['focus']|undefined {
    const element=document.activeElement instanceof HTMLElement?document.activeElement:undefined;
    if(!element||element===document.body)return undefined;
    if(windowId&&!element.closest(`#${this.escapeCSS(windowId)}`))return undefined;
    return{tag:element.tagName.toLowerCase(),role:element.getAttribute('role')||undefined,id:element.id||undefined,name:element.getAttribute('name')||undefined,type:element.getAttribute('type')||undefined};
  }
  private escapeCSS(value:string):string{return typeof CSS!=='undefined'&&CSS.escape?CSS.escape(value):value.replace(/[^a-zA-Z0-9_-]/g,'\\$&');}
}
