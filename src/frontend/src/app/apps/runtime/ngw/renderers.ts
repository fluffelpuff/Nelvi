import {PixelBudget,requireWire} from './wire.js';
export type RendererName='webgpu'|'webgl2'|'canvas2d';
type PixelSample=(pixels:Uint8Array)=>void;
interface Backend { readonly name:RendererName; draw(p:Uint8Array,w:number,h:number,sample?:PixelSample):Promise<void>|void; close():void; }
type CanvasFactory=()=>HTMLCanvasElement;
// Optional developer-only readback from the actual render target, not a second
// canvas (which can introduce color conversion or drawing-buffer lifetime races).
// The Lab uses opaque RGBA8 fixtures, so straight/premultiplied alpha coincide.
export type FrameSample=(pixels:Uint8Array,w:number,h:number,name:RendererName)=>void;

// Native graphics is premultiplied RGBA. Canvas ImageData accepts straight
// alpha; conversion happens in explicitly budgeted scratch, never in backing.
class CanvasBackend implements Backend {
  readonly name='canvas2d' as const;
  private readonly ctx:CanvasRenderingContext2D;
  constructor(private readonly canvas:HTMLCanvasElement,private readonly budget:PixelBudget){const ctx=canvas.getContext('2d',{alpha:true});requireWire(ctx);this.ctx=ctx;}
  draw(p:Uint8Array,w:number,h:number,sample?:PixelSample){const release=this.budget.reserve(p.length);try{const image=this.ctx.createImageData(w,h);for(let i=0;i<p.length;i+=4){const a=p[i+3];image.data[i+3]=a;for(let c=0;c<3;c++)image.data[i+c]=a?Math.min(255,Math.round(p[i+c]*255/a)):0;}this.ctx.putImageData(image,0,0);if(sample)sample(new Uint8Array(this.ctx.getImageData(0,0,w,h,{colorSpace:'srgb'}).data.buffer));}finally{release();}}
  close(){this.canvas.width=0;this.canvas.height=0;}
}
class GLBackend implements Backend {
  readonly name='webgl2' as const;
  private readonly gl:WebGL2RenderingContext;
  private program?:WebGLProgram;private texture?:WebGLTexture;private vao?:WebGLVertexArrayObject;
  private failed=false;
  private readonly onLost=(event:Event)=>{event.preventDefault();if(!this.failed){this.failed=true;this.invalidated();}};
  constructor(private readonly canvas:HTMLCanvasElement,private readonly invalidated:()=>void){
    const gl=canvas.getContext('webgl2',{alpha:true,premultipliedAlpha:true,antialias:false,depth:false,stencil:false});requireWire(gl);this.gl=gl;
    canvas.addEventListener('webglcontextlost',this.onLost);
    let vertex:WebGLShader|undefined,fragment:WebGLShader|undefined;
    try{
      vertex=this.shader(gl.VERTEX_SHADER,`#version 300 es
      out vec2 uv;
      void main(){vec2 pos=vec2(float((gl_VertexID << 1)&2),float(gl_VertexID&2));gl_Position=vec4(pos*2.0-1.0,0.0,1.0);uv=vec2(pos.x,1.0-pos.y);}`);
      fragment=this.shader(gl.FRAGMENT_SHADER,`#version 300 es
      precision highp float;uniform sampler2D image;in vec2 uv;out vec4 color;
      void main(){color=texture(image,uv);}`);
      const program=gl.createProgram();requireWire(program);this.program=program;gl.attachShader(program,vertex);gl.attachShader(program,fragment);gl.linkProgram(program);requireWire(gl.getProgramParameter(program,gl.LINK_STATUS));
      const texture=gl.createTexture(),vao=gl.createVertexArray();requireWire(texture&&vao);this.texture=texture;this.vao=vao;gl.bindVertexArray(vao);gl.useProgram(program);gl.activeTexture(gl.TEXTURE0);gl.bindTexture(gl.TEXTURE_2D,texture);gl.uniform1i(gl.getUniformLocation(program,'image'),0);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_MIN_FILTER,gl.NEAREST);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_MAG_FILTER,gl.NEAREST);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_WRAP_S,gl.CLAMP_TO_EDGE);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_WRAP_T,gl.CLAMP_TO_EDGE);gl.pixelStorei(gl.UNPACK_ALIGNMENT,1);gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL,false);gl.pixelStorei(gl.UNPACK_COLORSPACE_CONVERSION_WEBGL,gl.NONE);requireWire(gl.getError()===gl.NO_ERROR);
    }catch(e){this.close();throw e;}finally{if(vertex)gl.deleteShader(vertex);if(fragment)gl.deleteShader(fragment);}
  }
  private shader(type:number,source:string){const gl=this.gl,s=gl.createShader(type);requireWire(s);gl.shaderSource(s,source);gl.compileShader(s);if(!gl.getShaderParameter(s,gl.COMPILE_STATUS)){gl.deleteShader(s);throw new Error('NGW_SHADER_FAILED');}return s;}
  draw(p:Uint8Array,w:number,h:number,sample?:PixelSample){const gl=this.gl;requireWire(!this.failed&&!gl.isContextLost());gl.viewport(0,0,w,h);gl.bindTexture(gl.TEXTURE_2D,this.texture!);gl.texImage2D(gl.TEXTURE_2D,0,gl.RGBA8,w,h,0,gl.RGBA,gl.UNSIGNED_BYTE,p);gl.disable(gl.DITHER);gl.clearColor(0,0,0,0);gl.clear(gl.COLOR_BUFFER_BIT);gl.drawArrays(gl.TRIANGLES,0,3);requireWire(!gl.isContextLost()&&gl.getError()===gl.NO_ERROR);if(sample){const actual=new Uint8Array(p.length);gl.readPixels(0,0,w,h,gl.RGBA,gl.UNSIGNED_BYTE,actual);requireWire(!gl.isContextLost()&&gl.getError()===gl.NO_ERROR);const stride=w*4;for(let y=0;y<Math.floor(h/2);y++)for(let x=0;x<stride;x++){const a=y*stride+x,b=(h-1-y)*stride+x,v=actual[a];actual[a]=actual[b];actual[b]=v;}sample(actual);}}
  close(){const gl=this.gl;this.canvas.removeEventListener('webglcontextlost',this.onLost);if(this.texture)gl.deleteTexture(this.texture);if(this.vao)gl.deleteVertexArray(this.vao);if(this.program)gl.deleteProgram(this.program);gl.getExtension('WEBGL_lose_context')?.loseContext();this.canvas.width=0;this.canvas.height=0;}
}
// The current TS DOM library does not yet include WebGPU. These structural
// definitions describe only the fixed browser APIs used below, not new APIs.
interface GPUTexture {createView():unknown;destroy():void;}
interface GPUPass {setPipeline(p:unknown):void;setBindGroup(index:number,b:unknown):void;draw(n:number):void;end():void;}
interface GPUBuffer {mapAsync(mode:number):Promise<void>;getMappedRange():ArrayBuffer;unmap():void;destroy():void;}
interface GPUEncoder {beginRenderPass(d:unknown):GPUPass;copyTextureToBuffer(src:unknown,dst:unknown,size:unknown):void;finish():unknown;}
interface GPUPipeline {getBindGroupLayout(index:number):unknown;}
interface GPUDevice {
  readonly lost:Promise<unknown>;readonly queue:{writeTexture(dst:unknown,data:Uint8Array,layout:unknown,size:unknown):void;submit(commands:unknown[]):void;onSubmittedWorkDone():Promise<void>};
  pushErrorScope(filter:string):void;popErrorScope():Promise<unknown>;createShaderModule(d:unknown):{getCompilationInfo():Promise<{messages:readonly {type:string}[]}>};createRenderPipelineAsync(d:unknown):Promise<GPUPipeline>;
  createTexture(d:unknown):GPUTexture;createBuffer(d:unknown):GPUBuffer;createSampler(d:unknown):unknown;createBindGroup(d:unknown):unknown;createCommandEncoder():GPUEncoder;destroy():void;
}
interface GPUContext {configure(d:unknown):void;getCurrentTexture():GPUTexture;unconfigure():void;}
interface GPUApi {requestAdapter():Promise<{requestDevice():Promise<GPUDevice>}|null>;getPreferredCanvasFormat():string;}
class GPUBackend implements Backend {
  readonly name='webgpu' as const;
  private failed=false;private texture?:GPUTexture;private size='';private group?:unknown;
  private constructor(private readonly canvas:HTMLCanvasElement,private readonly ctx:GPUContext,private readonly dev:GPUDevice,private readonly pipeline:GPUPipeline,private readonly sampler:unknown,private readonly format:string,invalidated:()=>void){void dev.lost.then(()=>{if(!this.failed){this.failed=true;invalidated();}});}
  static async create(canvas:HTMLCanvasElement,readback:boolean,invalidated:()=>void){const gpu=(navigator as Navigator&{gpu?:GPUApi}).gpu;requireWire(gpu);const adapter=await gpu.requestAdapter();requireWire(adapter);const dev=await adapter.requestDevice();let ctx:GPUContext|undefined;
    try{ctx=canvas.getContext('webgpu' as never) as unknown as GPUContext;requireWire(ctx);const format=gpu.getPreferredCanvasFormat();requireWire(format==='rgba8unorm'||format==='bgra8unorm');ctx.configure({device:dev,format,alphaMode:'premultiplied',...(readback?{usage:0x10|0x01}:{})});
      const module=dev.createShaderModule({code:`struct Vertex { @builtin(position) pos:vec4f, @location(0) uv:vec2f };
      @vertex fn vertex(@builtin(vertex_index) i:u32)->Vertex {var a=array<vec2f,3>(vec2f(-1.,-1.),vec2f(3.,-1.),vec2f(-1.,3.));var p=a[i];return Vertex(vec4f(p,0.,1.),vec2f((p.x+1.)*0.5,(1.-p.y)*0.5));}
      @group(0) @binding(0) var tex:texture_2d<f32>; @group(0) @binding(1) var smp:sampler;
      @fragment fn fragment(v:Vertex)->@location(0) vec4f {return textureSample(tex,smp,v.uv);}`});
      const info=await module.getCompilationInfo();requireWire(!info.messages.some(m=>m.type==='error'));const pipeline=await dev.createRenderPipelineAsync({layout:'auto',vertex:{module,entryPoint:'vertex'},fragment:{module,entryPoint:'fragment',targets:[{format}]},primitive:{topology:'triangle-list'}});return new GPUBackend(canvas,ctx,dev,pipeline,dev.createSampler({magFilter:'nearest',minFilter:'nearest'}),format,invalidated);
    }catch(e){ctx?.unconfigure();dev.destroy();throw e;}
  }
  async draw(p:Uint8Array,w:number,h:number,sample?:PixelSample){requireWire(!this.failed);const dev=this.dev;dev.pushErrorScope('validation');dev.pushErrorScope('out-of-memory');let error:unknown,readback:GPUBuffer|undefined,mapped=false;
    try{const size=`${w}:${h}`;if(size!==this.size){this.texture?.destroy();this.texture=dev.createTexture({size:[w,h,1],format:'rgba8unorm',usage:2|4});this.group=dev.createBindGroup({layout:this.pipeline.getBindGroupLayout(0),entries:[{binding:0,resource:this.texture.createView()},{binding:1,resource:this.sampler}]});this.size=size;}
      dev.queue.writeTexture({texture:this.texture},p,{bytesPerRow:w*4,rowsPerImage:h},[w,h,1]);const encoder=dev.createCommandEncoder(),target=this.ctx.getCurrentTexture(),pass=encoder.beginRenderPass({colorAttachments:[{view:target.createView(),clearValue:{r:0,g:0,b:0,a:0},loadOp:'clear',storeOp:'store'}]});pass.setPipeline(this.pipeline);pass.setBindGroup(0,this.group);pass.draw(3);pass.end();
      const stride=Math.ceil(w*4/256)*256;if(sample){readback=dev.createBuffer({size:stride*h,usage:0x01|0x08});encoder.copyTextureToBuffer({texture:target},{buffer:readback,bytesPerRow:stride,rowsPerImage:h},[w,h,1]);}dev.queue.submit([encoder.finish()]);
      if(readback&&sample){await readback.mapAsync(1);mapped=true;const data=new Uint8Array(readback.getMappedRange()),actual=new Uint8Array(p.length);for(let y=0;y<h;y++)actual.set(data.subarray(y*stride,y*stride+w*4),y*w*4);if(this.format==='bgra8unorm')for(let i=0;i<actual.length;i+=4){const r=actual[i];actual[i]=actual[i+2];actual[i+2]=r;}sample(actual);}await dev.queue.onSubmittedWorkDone();
    }catch(e){error=e;}finally{if(mapped)readback?.unmap();readback?.destroy();const oom=await dev.popErrorScope(),validation=await dev.popErrorScope();requireWire(!oom&&!validation&&!error&&!this.failed);}
  }
  close(){this.failed=true;this.texture?.destroy();this.ctx.unconfigure();this.dev.destroy();this.canvas.width=0;this.canvas.height=0;}
}
/** Window-local renderer with ordered, real backend fallback on a fresh canvas.
 * The owning view supplies one shared allocation budget for all windows. */
export class WindowRenderer {
  private backend?:Backend;private canvas?:HTMLCanvasElement;private release?:()=>void;private dimensions='';private closed=false;private drawing=false;private next=0;private invalidated=false;
  private readonly order:readonly RendererName[];
  constructor(private readonly factory:CanvasFactory,private readonly present:(canvas:HTMLCanvasElement,name:RendererName)=>void,private readonly budget:PixelBudget,order:readonly RendererName[]=['webgpu','webgl2','canvas2d'],private readonly sample?:FrameSample,private readonly onInvalidated?:()=>void){this.order=[...order];}
  private drop(){const backend=this.backend,canvas=this.canvas,release=this.release;this.backend=undefined;this.canvas=undefined;this.release=undefined;this.dimensions="";this.invalidated=false;try{backend?.close();}finally{canvas?.remove();release?.();}}
  // A retired canvas or intentional device destruction must never invalidate a newer target.
  // Loss while idle is also observable: the view redraws its last immutable lease.
  private lost(canvas:HTMLCanvasElement){if(this.closed||this.canvas!==canvas||this.invalidated)return;this.invalidated=true;this.onInvalidated?.();}
  async draw(p:Uint8Array,w:number,h:number):Promise<RendererName>{requireWire(!this.closed&&!this.drawing&&Number.isInteger(w)&&Number.isInteger(h)&&w>0&&w<=3840&&h>0&&h<=2160&&p.length===w*h*4);this.drawing=true;
    try{while(this.next<this.order.length){const name=this.order[this.next];try{requireWire(!this.invalidated);const dimensions=`${w}:${h}`;if(!this.backend||dimensions!==this.dimensions){this.drop();this.release=this.budget.reserve(p.length*(name==='canvas2d'?1:3));const canvas=this.factory();this.canvas=canvas;canvas.width=w;canvas.height=h;const backend=name==='webgpu'?await GPUBackend.create(canvas,!!this.sample,()=>this.lost(canvas)):name==='webgl2'?new GLBackend(canvas,()=>this.lost(canvas)):new CanvasBackend(canvas,this.budget);if(this.closed){backend.close();throw new Error('NGW_CLOSED');}this.backend=backend;this.dimensions=dimensions;}
          const releaseSample=this.sample?this.budget.reserve(p.length+(name==='webgpu'?Math.ceil(w*4/256)*256*h:0)):undefined;try{await this.backend.draw(p,w,h,this.sample?actual=>{if(!this.closed)this.sample!(actual,w,h,name);}:undefined);}finally{releaseSample?.();}requireWire(!this.closed&&!this.invalidated);this.present(this.canvas!,name);return name;
        }catch(e){if(this.backend&&this.canvas)this.lost(this.canvas);this.drop();if(this.closed)throw e;this.next++;}}
      throw new Error('NGW_RENDERER_UNAVAILABLE');
    }finally{this.drawing=false;if(this.closed)this.drop();}}
  close(){this.closed=true;this.canvas?.remove();if(!this.drawing)this.drop();}
}
