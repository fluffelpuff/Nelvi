import {GraphicsView} from "../../frontend/src/app/apps/runtime/ngw/view.js";
import {WindowRenderer,RendererName} from '../../frontend/src/app/apps/runtime/ngw/renderers.js';
import {PixelBudget} from '../../frontend/src/app/apps/runtime/ngw/wire.js';
import {names,assert,testProtocol} from './ngw-protocol-test.js';
import {runLabTest,stopLabTest,pixelMismatch,probeReference,classifyReadback,PixelMismatch} from './ngw-lab-test.js';
const fixture=async(name:string)=>new Uint8Array(await (await fetch(`./vectors/${name}.bin`)).arrayBuffer());
async function test(){
 const vectors=await Promise.all(names.map(fixture));testProtocol(vectors);const expected=vectors[5];
 const result:string[]=[];let unverified=false;const surface=document.createElement('div');document.body.appendChild(surface);
 // The exact same full/damage/ACK/pixel pipeline as the Native Lab, for each
 // real backend. Do not classify a WebGPU pixel mismatch as unavailable.
 try{
  for(const mode of ['canvas2d','webgl2','webgpu','auto'] as const){
   try{const proof=await runLabTest(surface,mode);assert(proof.frames===2&&proof.acks===2&&(mode==='auto'||proof.backend===mode),`${mode}: unexpected proof`);assert(proof.readback!=='failed',proof.rendered.map(f=>f.detail).join('; '));unverified ||= proof.readback==='unverified';result.push(`${mode}:${proof.backend}:${proof.readback}`);}
   catch(e){if(mode==='webgpu'&&String(e)==='Error: webgpu Full: Renderer nicht verfügbar'){result.push('webgpu-unavailable');continue;}throw e;}
  }
 }finally{stopLabTest();surface.remove();}
 // Verify actual fallback on fresh canvases, including the readback from the
 // backend that actually succeeded (never from the failed backend).
 const budget=new PixelBudget();const testBackend=async(order:RendererName[],forceFailure:RendererName)=>{
  let actual:RendererName|undefined,sample:RendererName|undefined,sampleError:unknown,mismatch:PixelMismatch|undefined;
  const renderer=new WindowRenderer(()=>{const canvas=document.createElement('canvas');const original=canvas.getContext.bind(canvas);canvas.getContext=((kind:string,...args:unknown[])=>{if(kind===forceFailure)throw new Error('forced backend failure');return (original as (...args:unknown[])=>unknown)(kind,...args);}) as typeof canvas.getContext;return canvas;},(_canvas,name)=>{actual=name;},budget,order,(pixels,w,h,name)=>{sample=name;sampleError=undefined;try{assert(w===130&&h===129,'fallback fixture size');mismatch=pixelMismatch(pixels,w,h,expected,name,'Fallback');}catch(e){sampleError=e;}});
  try{const name=await renderer.draw(expected,130,129);if(sampleError)throw sampleError;assert(sample===name&&actual===name,`actual ${name} pixel probe missing`);const proof=classifyReadback(name,'Fallback',mismatch,await probeReference(name));assert(proof.status!=='failed',proof.detail);unverified ||= proof.status==='unverified';return name;}finally{renderer.close();assert(budget.bytes===0,'renderer budget leaked');}
 };
 assert(await testBackend(['webgpu','webgl2','canvas2d'],'webgpu')==='webgl2','forced WebGPU fallback');assert(await testBackend(['webgl2','canvas2d'],'webgl2')==='canvas2d','forced WebGL fallback');result.push('forced-fallback');
 const liveSurface=document.createElement("div");document.body.appendChild(liveSurface);let backend="",presented=0,invalidated=0;const messages:Uint8Array[]=[];
 const live=new GraphicsView(b=>messages.push(b),{reconcile(){},surface:()=>liveSurface,renderer(_id,name){backend=name;},cursor(){},synchronized(){},invalidated(){invalidated++;},presented(){presented++;}},false,["webgl2","canvas2d"]);
 const until=async(predicate:()=>boolean)=>{for(let n=0;n<120;n++){if(predicate())return;await new Promise<void>(resolve=>requestAnimationFrame(()=>resolve()));}throw Error("idle renderer recovery timed out");};
 try{live.receiver.start();for(const i of [0,1,2,3])live.receiver.receive(vectors[i]);await until(()=>presented===1);assert(backend==="webgl2","initial real GL draw");const old=liveSurface.querySelector("canvas")!,ext=old.getContext("webgl2")?.getExtension("WEBGL_lose_context");assert(ext,"GL loss extension unavailable");const before=messages.length;ext!.loseContext();await until(()=>backend==="canvas2d"&&presented===2);assert(invalidated===1&&liveSurface.querySelector("canvas")!==old&&messages.length===before,"real idle context recovery");result.push("idle-gl-loss");}finally{live.close();liveSurface.remove();}
 return {result:result.join(','),status:unverified?'UNVERIFIED':'PASS'};
}
void test().then(({result,status})=>{document.body.dataset.result=status;document.body.textContent=`${status} ${result}`;}).catch(e=>{document.body.dataset.result='FAIL';document.body.textContent=`FAIL ${String(e)}`;});
