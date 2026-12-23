import { effect, Injectable, signal } from '@angular/core';
import { NelviRegisteredApp } from '../../core/nelvi.models';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviCoreApiService } from '../../core/nelvi-core-api.service';

interface NelviLauncherState {
  favorites:string[];
  recent:Array<{id:string;usedAt:number}>;
}

const EMPTY_STATE:NelviLauncherState={favorites:[],recent:[]};
const SERVER_NAMESPACE='shell';
const SERVER_KEY='launcher-v1';

@Injectable({providedIn:'root'})
export class NelviLauncherService {
  readonly revision=signal(0);
  private remoteState:NelviLauncherState|null=null;
  private remoteIdentity='';
  private syncGeneration=0;

  constructor(private readonly runtime:NelviRuntimeService, private readonly api:NelviCoreApiService) {
    effect(()=>{
      const authenticated=this.runtime.authenticated();
      const user=this.runtime.user()?.id||'';
      const identity=authenticated&&user?user:'';
      if(!identity){
        this.remoteIdentity='';
        this.remoteState=null;
        queueMicrotask(()=>this.revision.update(value=>value+1));
        return;
      }
      if(identity===this.remoteIdentity)return;
      this.remoteIdentity=identity;
      this.remoteState=null;
      void this.loadRemote(++this.syncGeneration,true);
    });
  }

  favoriteApps(apps:readonly NelviRegisteredApp[]):NelviRegisteredApp[]{
    this.revision();
    const byId=new Map(apps.map(app=>[app.id,app]));
    return this.read().favorites.map(id=>byId.get(id)).filter((app):app is NelviRegisteredApp=>!!app);
  }

  recentApps(apps:readonly NelviRegisteredApp[],limit=6):NelviRegisteredApp[]{
    this.revision();
    const byId=new Map(apps.map(app=>[app.id,app]));
    return this.read().recent.slice().sort((a,b)=>b.usedAt-a.usedAt).map(item=>byId.get(item.id)).filter((app):app is NelviRegisteredApp=>!!app).slice(0,limit);
  }

  isFavorite(id:string):boolean{ this.revision(); return this.read().favorites.includes(id); }

  refresh():Promise<void>{
    if(!this.runtime.authenticated()||!this.runtime.user()?.id)return Promise.resolve();
    return this.loadRemote(++this.syncGeneration,false);
  }

  addFavorite(id:string):void{
    const state=this.read();
    if(state.favorites.includes(id))return;
    state.favorites=[...state.favorites,id].slice(0,16);
    this.write(state);
  }

  removeFavorite(id:string):void{
    const state=this.read();
    if(!state.favorites.includes(id))return;
    state.favorites=state.favorites.filter(value=>value!==id);
    this.write(state);
  }

  toggleFavorite(id:string):void{
    if(this.isFavorite(id))this.removeFavorite(id);else this.addFavorite(id);
  }

  markUsed(id:string):void{
    const state=this.read();
    state.recent=[{id,usedAt:Date.now()},...state.recent.filter(item=>item.id!==id)].slice(0,20);
    this.write(state);
  }

  private async loadRemote(generation:number,allowMigration:boolean):Promise<void>{
    const local=this.readLocal();
    try{
      const item=await this.api.setting(SERVER_NAMESPACE,SERVER_KEY);
      if(generation!==this.syncGeneration)return;
      this.applyRemote(this.normalize(item.value));
      return;
    }catch{/* missing launcher state is migrated below */}

    if(allowMigration){
      const migrated=await this.readLegacyRemote(generation);
      if(migrated){
        this.applyRemote(migrated);
        void this.persistRemote(migrated);
        return;
      }
    }
    if(generation!==this.syncGeneration)return;
    this.remoteState=local;
    this.revision.update(value=>value+1);
    if(allowMigration&&(local.favorites.length||local.recent.length))void this.persistRemote(local);
  }

  private async readLegacyRemote(generation:number):Promise<NelviLauncherState|null>{
    try{
      const item=await this.api.setting(SERVER_NAMESPACE,this.legacyServerKey());
      if(generation!==this.syncGeneration)return null;
      const state=this.normalize(item.value);
      return state.favorites.length||state.recent.length?state:null;
    }catch{return null;}
  }

  private legacyServerKey():string{
    const organization=String(this.runtime.organization()?.id||'base').toLowerCase().replace(/[^a-z0-9._-]+/g,'-');
    return `launcher-${organization||'base'}`;
  }

  private storageKey():string{
    const user=this.runtime.user()?.id||'anonymous';
    return `nelvi.launcher.v2:${user}`;
  }

  private legacyStoragePrefix():string{
    const user=this.runtime.user()?.id||'anonymous';
    return `nelvi.launcher.v1:${user}:`;
  }

  private read():NelviLauncherState{
    if(this.remoteState)return this.clone(this.remoteState);
    return this.readLocal();
  }

  private readLocal():NelviLauncherState{
    try{
      const current=localStorage.getItem(this.storageKey());
      if(current)return this.normalize(JSON.parse(current));
      const merged=this.readLegacyLocal();
      if(merged.favorites.length||merged.recent.length)this.writeLocal(merged);
      return merged;
    }catch{return this.clone(EMPTY_STATE);}
  }

  private readLegacyLocal():NelviLauncherState{
    const prefix=this.legacyStoragePrefix();
    const favorites:string[]=[];
    const recent=new Map<string,number>();
    try{
      for(let i=0;i<localStorage.length;i++){
        const key=localStorage.key(i)||'';
        if(!key.startsWith(prefix))continue;
        const state=this.normalize(JSON.parse(localStorage.getItem(key)||'{}'));
        for(const id of state.favorites)if(!favorites.includes(id)&&favorites.length<16)favorites.push(id);
        for(const item of state.recent)recent.set(item.id,Math.max(recent.get(item.id)||0,item.usedAt));
      }
    }catch{/* migration cache is best effort */}
    return{favorites,recent:[...recent.entries()].map(([id,usedAt])=>({id,usedAt})).sort((a,b)=>b.usedAt-a.usedAt).slice(0,20)};
  }

  private normalize(value:unknown):NelviLauncherState{
    const parsed=(value&&typeof value==='object'?value:{}) as Partial<NelviLauncherState>;
    return{
      favorites:Array.isArray(parsed.favorites)?parsed.favorites.filter(value=>typeof value==='string').slice(0,16):[],
      recent:Array.isArray(parsed.recent)?parsed.recent.filter(item=>!!item&&typeof item.id==='string'&&Number.isFinite(item.usedAt)).slice(0,20):[]
    };
  }

  private clone(state:NelviLauncherState):NelviLauncherState{
    return{favorites:[...state.favorites],recent:state.recent.map(item=>({...item}))};
  }

  private applyRemote(state:NelviLauncherState):void{
    this.remoteState=this.clone(state);
    this.writeLocal(state);
    this.revision.update(value=>value+1);
  }

  private write(state:NelviLauncherState):void{
    const normalized=this.normalize(state);
    this.remoteState=normalized;
    this.writeLocal(normalized);
    this.revision.update(value=>value+1);
    if(this.runtime.authenticated())void this.persistRemote(normalized);
  }

  private writeLocal(state:NelviLauncherState):void{
    try{localStorage.setItem(this.storageKey(),JSON.stringify(state));}catch{/* local cache remains best effort */}
  }

  private async persistRemote(state:NelviLauncherState):Promise<void>{
    try{await this.api.updateSetting(SERVER_NAMESPACE,SERVER_KEY,this.clone(state));}catch{/* launcher remains usable from the cache until the server is reachable */}
  }
}
