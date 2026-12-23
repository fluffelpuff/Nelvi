import { Injectable, signal } from '@angular/core';
import { NelviRibbonDefinition, NelviWindowChrome, NelviWindowStatus } from './nelvi-ribbon.models';

@Injectable({providedIn:'root'})
export class NelviWindowUiService {
  private readonly ribbons=new Map<string,NelviRibbonDefinition>();
  private readonly statuses=new Map<string,NelviWindowStatus>();
  private readonly chromes=new Map<string,NelviWindowChrome>();
  readonly revision=signal(0);

  setRibbon(id:string,r?:NelviRibbonDefinition):void{if(r)this.ribbons.set(id,r);else this.ribbons.delete(id);this.bump()}
  ribbon(id:string):NelviRibbonDefinition|undefined{this.revision();return this.ribbons.get(id)}
  setStatus(id:string,s?:NelviWindowStatus):void{if(s?.text)this.statuses.set(id,s);else this.statuses.delete(id);this.bump()}
  status(id:string):NelviWindowStatus|undefined{this.revision();return this.statuses.get(id)}
  setChrome(id:string,c?:NelviWindowChrome):void{if(c)this.chromes.set(id,c);else this.chromes.delete(id);this.bump()}
  chrome(id:string):NelviWindowChrome|undefined{this.revision();return this.chromes.get(id)}
  clear(id:string):void{const a=this.ribbons.delete(id),b=this.statuses.delete(id),c=this.chromes.delete(id);if(a||b||c)this.bump()}
  private bump():void{this.revision.update(v=>v+1)}
}
