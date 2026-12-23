import {GraphicsObserver,GraphicsReceiver,WindowDescriptor} from './graphics.js';
import {FrameSample,RendererName,WindowRenderer} from './renderers.js';
import {PixelBudget} from './wire.js';
import type {RTCTransport} from './rtc.js';

/** Shared rendering coordinator. Shell owns all placement, chrome and input.
 * It supplies the existing window's surface; no second window manager. */
export interface GraphicsShell {
  reconcile(windows:readonly WindowDescriptor[]):void;
  surface(id:bigint):HTMLElement|undefined;
  renderer(id:bigint,backend:RendererName|'unavailable'):void;
  cursor(id:bigint,x:number,y:number,w:number,h:number,pixels:Uint8Array,shape?:number):void;
  synchronized(ready:boolean):void;
  invalidated?(id:bigint):void;
  inputBlocked?(id:bigint):void;
  presented?(id:bigint,backend:RendererName,revision:bigint,renderMs:number):void;
}
interface Target {renderer:WindowRenderer;surface:HTMLElement;revision:bigint;pending:boolean;busy:boolean;generation:number;}
export class GraphicsView implements GraphicsObserver {
  readonly receiver:GraphicsReceiver;
  private readonly targets=new Map<bigint,Target>();private readonly renderingBudget=new PixelBudget();private animation=0;private closed=false;private frozen=false;
  constructor(send:(data:Uint8Array)=>void,private readonly shell:GraphicsShell,metadataAck=false,private readonly order:readonly RendererName[]=['webgpu','webgl2','canvas2d'],private readonly sample?:FrameSample,rtc?:RTCTransport,allowMotion=false){this.receiver=new GraphicsReceiver(send,this,metadataAck,undefined,metadataAck,rtc,allowMotion);}
  windows(windows:readonly WindowDescriptor[]){if(this.frozen)return;this.shell.reconcile(windows);const seen=new Set(windows.map(w=>w.id));for(const [id,target] of this.targets)if(!seen.has(id)||!windows.some(w=>w.id===id&&w.revision===target.revision&&(w.state&8)===0&&this.shell.surface(id)===target.surface)){target.renderer.close();this.targets.delete(id);}
    for(const w of windows)if((w.state&8)===0&&!this.targets.has(w.id)){const lease=this.receiver.acquireFrame(w.id);if(lease){lease.release();this.frame(w);}}}
  frame(w:WindowDescriptor){if(this.closed||this.frozen||(w.state&8)!==0)return;const surface=this.shell.surface(w.id);if(!surface)return;let target=this.targets.get(w.id);if(!target){const t:Target={surface,revision:w.revision,pending:true,busy:false,generation:0,renderer:new WindowRenderer(()=>document.createElement('canvas'),(canvas,backend)=>{if(this.targets.get(w.id)!==t||this.closed||this.frozen)return;if(canvas.parentElement!==surface)surface.replaceChildren(canvas);this.shell.renderer(w.id,backend);},this.renderingBudget,this.order,this.sample?(pixels,width,height,backend)=>{if(this.targets.get(w.id)===t&&!this.closed&&!this.frozen)this.sample!(pixels,width,height,backend);}:undefined,()=>{if(this.targets.get(w.id)!==t||this.closed||this.frozen)return;t.generation++;t.pending=true;this.shell.invalidated?.(w.id);this.schedule();})};target=t;this.targets.set(w.id,t);}target.pending=true;this.schedule();}
  private schedule(){if(!this.closed&&!this.frozen&&!this.animation)this.animation=requestAnimationFrame(()=>{this.animation=0;this.draw();});}
  private draw(){if(this.closed||this.frozen)return;for(const [id,target] of this.targets){if(!target.pending||target.busy)continue;const lease=this.receiver.acquireFrame(id);target.pending=false;if(!lease)continue;if(lease.window.revision!==target.revision){lease.release();continue;}target.busy=true;const generation=target.generation,started=performance.now();void target.renderer.draw(lease.pixels,lease.window.width,lease.window.height).then(backend=>{if(this.targets.get(id)===target&&!this.closed&&!this.frozen&&generation===target.generation)this.shell.presented?.(id,backend,target.revision,performance.now()-started);}).catch(()=>{if(this.targets.get(id)===target&&!this.closed&&!this.frozen){this.shell.invalidated?.(id);this.shell.renderer(id,'unavailable');}}).finally(()=>{lease.release();target.busy=false;if(target.pending&&this.targets.get(id)===target)this.schedule();});}}
  cursor(id:bigint,x:number,y:number,w:number,h:number,pixels:Uint8Array,shape?:number){if(!this.frozen)this.shell.cursor(id,x,y,w,h,pixels,shape);}
  ready(ready:boolean){if(!this.frozen)this.shell.synchronized(ready);}
  inputBlocked(id:bigint){this.shell.inputBlocked?.(id);}
  /** Close transport and canonical frame leases immediately. A displayed canvas
   * can remain noninteractive until the fresh attachment's snapshot arrives. */
  freeze(){if(this.closed||this.frozen)return;this.frozen=true;if(this.animation){cancelAnimationFrame(this.animation);this.animation=0;}this.receiver.close();}
  close(){if(this.closed)return;this.closed=true;if(this.animation)cancelAnimationFrame(this.animation);for(const t of this.targets.values())t.renderer.close();this.targets.clear();this.receiver.close();}
}
