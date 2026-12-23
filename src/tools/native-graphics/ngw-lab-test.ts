import {GraphicsView} from '../../frontend/src/app/apps/runtime/ngw/view.js';
import {RendererName} from '../../frontend/src/app/apps/runtime/ngw/renderers.js';
import {envelope} from '../../frontend/src/app/apps/runtime/ngw/wire.js';
import {names,equal,assert,testProtocol} from './ngw-protocol-test.js';
export {NELVI_UI_VERSION as labVersion} from '../../frontend/src/app/nelvi-version.js';

// Only a fixture shell: use the same receiver/view/renderer as the native graphics stack.
export type LabRenderer='auto'|RendererName;
export type ReadbackStatus='passed'|'failed'|'unverified';
export interface PixelMismatch {count:number;first:string;}
export interface ReferenceResult {backend:RendererName;status:'exact'|'mismatch'|'error';detail:string;}
export interface FrameResult {backend:RendererName;frame:string;status:ReadbackStatus;detail:string;}
export interface LabResult {backend:RendererName;frames:number;acks:number;protocol:string;readback:ReadbackStatus;references:ReferenceResult[];rendered:FrameResult[];}
let active:GraphicsView|undefined;
export function stopLabTest(){active?.close();active=undefined;}

// Strict byte comparisons. A shape error is never a privacy/readback exception.
export function pixelMismatch(actual:Uint8Array,w:number,h:number,pixels:Uint8Array,name:RendererName,frame:string):PixelMismatch|undefined {
 assert(Number.isInteger(w)&&Number.isInteger(h)&&w>0&&h>0&&pixels.length===w*h*4&&actual.length===pixels.length,`${name} ${frame}: falsche Bildgröße ${w}×${h}, ${actual.length} Bytes`);
 let count=0,offset=-1;
 for(let i=0;i<actual.length;i+=4){if(actual[i]!==pixels[i]||actual[i+1]!==pixels[i+1]||actual[i+2]!==pixels[i+2]||actual[i+3]!==pixels[i+3]){count++;if(offset<0)offset=i;}}
 if(offset<0)return undefined;
 const p=offset/4;
 return {count,first:`${name} ${frame}: Dargestellte Pixel weichen vom Go-Frame ab bei (${p%w},${Math.floor(p/w)}): Soll RGBA ${pixels.slice(offset,offset+4)}, Ist RGBA ${actual.slice(offset,offset+4)}`};
}
export function verifyPixels(actual:Uint8Array,w:number,h:number,pixels:Uint8Array,name:RendererName,frame:string){
 assert(w===130&&h===129,`${name} ${frame}: falsche Fixture-Bildgröße ${w}×${h}`);
 const mismatch=pixelMismatch(actual,w,h,pixels,name,frame);if(mismatch)throw Error(mismatch.first);
}
export function classifyReadback(backend:RendererName,frame:string,mismatch:PixelMismatch|undefined,reference:ReferenceResult):FrameResult {
 assert(reference.backend===backend,'Referenz gehört zu anderem Renderer');
 const actual=mismatch?`${mismatch.count} abweichende Pixel. ${mismatch.first}`:'Renderpuffer bytegenau.';
 // A reference mismatch proves only that independent browser readback is not
 // reliable here, not that every actual frame mismatch is harmless.
 if(reference.status==='mismatch')return {backend,frame,status:'unverified',detail:`${actual} Unabhängige Browser-Referenz weicht ebenfalls ab; Darstellungsprüfung nicht verifizierbar. Ursache nicht bewiesen.`};
 if(reference.status==='error')return {backend,frame,status:'failed',detail:`${actual} Referenzprüfung konnte nicht abgeschlossen werden: ${reference.detail}`};
 return {backend,frame,status:mismatch?'failed':'passed',detail:actual};
}
export function summarizeReadback(frames:readonly FrameResult[]):ReadbackStatus {
 assert(frames.length>0,'Keine Renderprüfungen');
 return frames.some(f=>f.status==='failed')?'failed':frames.some(f=>f.status==='unverified')?'unverified':'passed';
}

// Independent, opaque 256x256 solid-colour reference, with no Go vectors,
// NGW receiver, texture shader, or shared renderer. Use the same readback API
// as the selected backend. The probe does not alter browser privacy settings.
const REF_SIZE=256,REF_RGBA=[17,34,51,255] as const;
interface ProbeTexture {createView():unknown;}
interface ProbeBuffer {mapAsync(mode:number):Promise<void>;getMappedRange():ArrayBuffer;unmap():void;destroy():void;}
interface ProbeEncoder {beginRenderPass(d:unknown):{end():void};copyTextureToBuffer(src:unknown,dst:unknown,size:unknown):void;finish():unknown;}
interface ProbeDevice {queue:{submit(commands:unknown[]):void};pushErrorScope(filter:string):void;popErrorScope():Promise<unknown>;createBuffer(d:unknown):ProbeBuffer;createCommandEncoder():ProbeEncoder;destroy():void;}
interface ProbeContext {configure(d:unknown):void;getCurrentTexture():ProbeTexture;unconfigure():void;}
interface ProbeGPU {requestAdapter():Promise<{requestDevice():Promise<ProbeDevice>}|null>;getPreferredCanvasFormat():string;}
async function readReference(canvas:HTMLCanvasElement,backend:RendererName,signal:AbortSignal):Promise<Uint8Array>{
 const size=REF_SIZE;canvas.width=size;canvas.height=size;
 if(backend==='canvas2d'){
  const ctx=canvas.getContext('2d',{alpha:true});if(!ctx)throw Error('Canvas 2D nicht verfügbar');
  ctx.fillStyle='#112233';ctx.fillRect(0,0,size,size);
  return new Uint8Array(ctx.getImageData(0,0,size,size,{colorSpace:'srgb'}).data.buffer);
 }
 if(backend==='webgl2'){
  const gl=canvas.getContext('webgl2',{alpha:true,premultipliedAlpha:true,antialias:false,depth:false,stencil:false});if(!gl)throw Error('WebGL2 nicht verfügbar');
  try{const actual=new Uint8Array(size*size*4);gl.disable(gl.DITHER);gl.clearColor(17/255,34/255,51/255,1);gl.clear(gl.COLOR_BUFFER_BIT);gl.readPixels(0,0,size,size,gl.RGBA,gl.UNSIGNED_BYTE,actual);assert(!gl.isContextLost()&&gl.getError()===gl.NO_ERROR,'WebGL2-Referenzfehler');return actual;}
  finally{gl.getExtension('WEBGL_lose_context')?.loseContext();}
 }
 const gpu=(navigator as unknown as {gpu?:ProbeGPU}).gpu;if(!gpu)throw Error('WebGPU nicht verfügbar');
 const adapter=await gpu.requestAdapter();signal.throwIfAborted();if(!adapter)throw Error('WebGPU-Adapter nicht verfügbar');
 const dev=await adapter.requestDevice();const abort=()=>dev.destroy();signal.addEventListener("abort",abort,{once:true});let ctx:ProbeContext|undefined,buffer:ProbeBuffer|undefined,mapped=false;
 try{
  signal.throwIfAborted();ctx=canvas.getContext('webgpu' as never) as unknown as ProbeContext;if(!ctx)throw Error('WebGPU-Canvas nicht verfügbar');
  const format=gpu.getPreferredCanvasFormat();assert(format==='rgba8unorm'||format==='bgra8unorm','WebGPU-Referenzformat nicht unterstützt');
  dev.pushErrorScope('validation');dev.pushErrorScope('out-of-memory');let actual:Uint8Array;
  try{
   ctx.configure({device:dev,format,alphaMode:'premultiplied',usage:0x10|0x01});
   const target=ctx.getCurrentTexture(),encoder=dev.createCommandEncoder();
   encoder.beginRenderPass({colorAttachments:[{view:target.createView(),clearValue:{r:17/255,g:34/255,b:51/255,a:1},loadOp:'clear',storeOp:'store'}]}).end();
   buffer=dev.createBuffer({size:size*size*4,usage:0x01|0x08});encoder.copyTextureToBuffer({texture:target},{buffer,bytesPerRow:size*4,rowsPerImage:size},[size,size,1]);dev.queue.submit([encoder.finish()]);
   await buffer.mapAsync(1);mapped=true;actual=new Uint8Array(buffer.getMappedRange()).slice();
   if(format==='bgra8unorm')for(let i=0;i<actual.length;i+=4){const r=actual[i];actual[i]=actual[i+2];actual[i+2]=r;}
  }finally{const oom=await dev.popErrorScope(),validation=await dev.popErrorScope();assert(!oom&&!validation,'WebGPU-Referenzfehler');}
  return actual;
 }finally{signal.removeEventListener("abort",abort);if(mapped)buffer?.unmap();buffer?.destroy();ctx?.unconfigure();dev.destroy();}
}
export async function probeReference(backend:RendererName):Promise<ReferenceResult>{
 const canvas=document.createElement('canvas');const controller=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
 const probe=readReference(canvas,backend,controller.signal).finally(()=>{canvas.width=0;canvas.height=0;});
 try{
  const actual=await Promise.race([probe,new Promise<never>((_,reject)=>{timer=setTimeout(()=>{reject(Error('Referenz-Zeitlimit erreicht'));controller.abort();},5000);})]);
  const expected=new Uint8Array(REF_SIZE*REF_SIZE*4);for(let i=0;i<expected.length;i+=4)expected.set(REF_RGBA,i);
  const mismatch=pixelMismatch(actual,REF_SIZE,REF_SIZE,expected,backend,'Browser-Referenz');
  if(mismatch)return {backend,status:'mismatch',detail:`${mismatch.count} von ${REF_SIZE*REF_SIZE} Referenzpixeln abweichend. ${mismatch.first.replace('vom Go-Frame','von der festen Referenzfarbe')}`};
  return {backend,status:'exact',detail:`${REF_SIZE*REF_SIZE} Referenzpixel bytegenau`};
 }catch(e){return {backend,status:'error',detail:e instanceof Error?e.message:String(e)};}
 finally{if(timer!==undefined)clearTimeout(timer);}
}

export async function runLabTest(surface:HTMLElement,mode:LabRenderer):Promise<LabResult>{
 stopLabTest();
 const vectors=await Promise.all(names.map(async name=>{const r=await fetch(new URL(`../../../vectors/${name}.bin`,import.meta.url),{credentials:'same-origin',cache:'no-store'});if(!r.ok)throw Error(`Fixture ${name}: ${r.status}`);return new Uint8Array(await r.arrayBuffer());}));
 // The Go/NGW byte comparison, malformed frames, ACKs and transport checks
 // remain mandatory before any browser readback classification.
 testProtocol(vectors);
 const [welcome,snapshot,full,ready,damage,expected,,,,initial]=vectors;
 const sent:Uint8Array[]=[];let backend:RendererName|undefined,frames=0;
 const samples:{backend:RendererName;frame:string;mismatch?:PixelMismatch}[]=[];
 let pending:{resolve:()=>void;reject:(e:Error)=>void;pixels:Uint8Array;frame:string;sample?:{backend:RendererName;mismatch?:PixelMismatch;error?:Error}}|undefined;
 const view=new GraphicsView(b=>sent.push(b),{
  reconcile(){},surface(){return surface;},
  renderer(_id,name){const p=pending;if(!p)return;
   if(name==='unavailable'){p.reject(Error(`${mode} ${p.frame}: Renderer nicht verfügbar`));return;}
   if(!p.sample||p.sample.backend!==name){p.reject(Error(`${name} ${p.frame}: Pixelprobe fehlt`));return;}
   if(p.sample.error){p.reject(p.sample.error);return;}
   samples.push({backend:name,frame:p.frame,mismatch:p.sample.mismatch});backend=name;frames++;p.resolve();
  },cursor(){},synchronized(){}
 },false,mode==='auto'?['webgpu','webgl2','canvas2d']:[mode],(actual,w,h,name)=>{
  const p=pending;if(!p)return;
  p.sample={backend:name};try{assert(w===130&&h===129,`${name} ${p.frame}: falsche Fixture-Bildgröße ${w}×${h}`);p.sample.mismatch=pixelMismatch(actual,w,h,p.pixels,name,p.frame);}catch(e){p.sample.error=e instanceof Error?e:Error(String(e));}
 });
 active=view;
 const draw=(frame:string,pixels:Uint8Array,feed:()=>void)=>new Promise<void>((resolve,reject)=>{
  const timer=setTimeout(()=>{pending=undefined;reject(Error(`${mode} ${frame}: Renderer-Zeitlimit erreicht`));},10000);
  const finish=(error?:Error)=>{clearTimeout(timer);pending=undefined;if(error)reject(error);else resolve();};
  pending={pixels,frame,resolve:()=>finish(),reject:e=>finish(e)};
  try{feed();const lease=view.receiver.acquireFrame(1n);assert(lease,`${frame}: kanonischer Frame fehlt`);try{assert(equal(lease!.pixels,pixels),`${frame}: NGW-Rekonstruktion weicht vom Go-Frame ab`);}finally{lease!.release();}}catch(e){finish(e instanceof Error?e:Error(String(e)));}
 });
 try{
  view.receiver.start();view.receiver.receive(welcome);view.receiver.receive(snapshot);
  await draw('Full',initial,()=>{view.receiver.receive(full);view.receiver.receive(ready);});
  assert(view.receiver.ready,'NGS nicht synchronisiert');
  await draw('Damage',expected,()=>view.receiver.receive(damage));
  const acks=sent.filter(b=>envelope(b,'NGS1').type===22).length;
  assert(acks===2&&frames===2&&backend,'Frame-Bestätigung oder Darstellung fehlt');
  const references:ReferenceResult[]=[];for(const name of new Set(samples.map(s=>s.backend)))references.push(await probeReference(name));
  const rendered=samples.map(s=>classifyReadback(s.backend,s.frame,s.mismatch,references.find(r=>r.backend===s.backend)!));
  return {backend:backend!,frames,acks,protocol:'NGS1 / Full + Damage / RTC-Fragmente / PCM-Protokoll',readback:summarizeReadback(rendered),references,rendered};
 }catch(e){if(active===view)stopLabTest();throw e;}
}
