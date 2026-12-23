import {envelope,hello,message,Reader,requireWire} from './wire.js';
export const PCM_SAMPLES=960;
export const PCM_BYTES=3840;
export interface PlaybackObserver {format():void;packet(index:bigint,samples:Int16Array):void;reset(index:bigint):void;closed():void;}
const opusConfig:AudioDecoderConfig={codec:'opus',sampleRate:48000,numberOfChannels:2};
export async function supportsOpusPlayback(){try{return typeof AudioDecoder!=='undefined'&&(await AudioDecoder.isConfigSupported(opusConfig)).supported===true;}catch{return false;}}
/** Separately admitted media connection. No getUserMedia or implicit capture.
 * Opus is negotiated only if the browser reports a usable decoder. PCM is mandatory. */
export class PCMReceiver {
  private started=false;private epoch=0n;private rx=1n;private tx=1n;private formatted=false;private closed=false;private index=0n;private received:number[]=[];
  private caps=0;private codec=1;private decoder?:AudioDecoder;private generation=0;private pending=new Map<number,bigint>();
  constructor(private readonly send:(bytes:Uint8Array)=>void,private readonly observer:PlaybackObserver,private readonly preferOpus=false,private readonly decoderFailed:()=>void=()=>{}){}
  start(){requireWire(!this.started&&!this.closed&&this.epoch===0n);this.started=true;this.send(hello('NMS1',this.preferOpus?3:1));}
  private disposeDecoder(){++this.generation;this.pending.clear();if(this.decoder&&this.decoder.state!=='closed')this.decoder.close();this.decoder=undefined;}
  close(){if(!this.closed){this.closed=true;this.disposeDecoder();this.observer.closed();}}
  private failDecoder(){if(!this.closed){this.close();this.decoderFailed();}}
  private configureDecoder(){this.disposeDecoder();const generation=this.generation;const decoder=new AudioDecoder({output:data=>{try{if(this.closed||generation!==this.generation)return;const index=this.pending.get(data.timestamp);requireWire(index!==undefined&&data.numberOfFrames===PCM_SAMPLES&&data.numberOfChannels===2&&data.sampleRate===48000);this.pending.delete(data.timestamp);const left=new Float32Array(PCM_SAMPLES),right=new Float32Array(PCM_SAMPLES),samples=new Int16Array(PCM_SAMPLES*2);data.copyTo(left,{planeIndex:0,format:'f32-planar'});data.copyTo(right,{planeIndex:1,format:'f32-planar'});for(let i=0;i<PCM_SAMPLES;i++){samples[i*2]=Math.max(-32768,Math.min(32767,Math.round(left[i]*32768)));samples[i*2+1]=Math.max(-32768,Math.min(32767,Math.round(right[i]*32768)));}this.observer.packet(index,samples);}catch{this.failDecoder();}finally{data.close();}},error:()=>{if(generation===this.generation)this.failDecoder();}});this.decoder=decoder;decoder.configure(opusConfig);}
  private reset(index:bigint){this.index=index;this.observer.reset(index);if(this.codec===2)this.configureDecoder();}
  receive(bytes:Uint8Array,now=performance.now()){
    requireWire(this.started&&!this.closed);try{const e=envelope(bytes,'NMS1'),r=new Reader(e.payload);requireWire(e.sequence===this.rx&&(!this.epoch?e.type===2:e.epoch===this.epoch&&e.type!==2));
      switch(e.type){
      case 2:requireWire(r.u16()===1&&r.u16()===0);this.caps=r.u32();requireWire(this.caps===1||(this.preferOpus&&this.caps===3));r.end();this.epoch=e.epoch;break;
      case 4:requireWire(r.remaining===8);this.send(message('NMS1',5,this.epoch,this.tx++,e.payload));break;
      case 5:requireWire(r.remaining===8);break;
      case 16:requireWire(!this.formatted&&r.u32()===48000&&r.u8()===2);this.codec=r.u8();requireWire(this.codec===(this.caps===3?2:1)&&r.u8()===16&&r.u8()===20);r.end();if(this.codec===2)this.configureDecoder();this.formatted=true;this.observer.format();break;
      case 17:{requireWire(this.formatted);const index=r.u64();requireWire(index%960n===0n&&index>=this.index&&index<=0xffffffffffffffffn-960n);this.received=this.received.filter(t=>now-t<1000);requireWire(this.received.length<60);this.received.push(now);if(index!==this.index)this.reset(index);
        if(this.codec===1){requireWire(r.remaining===PCM_BYTES);const raw=r.raw(PCM_BYTES),v=new DataView(raw.buffer,raw.byteOffset,raw.byteLength),samples=new Int16Array(PCM_SAMPLES*2);for(let i=0;i<samples.length;i++)samples[i]=v.getInt16(i*2,true);this.observer.packet(index,samples);}
        else{requireWire(r.remaining>0&&r.remaining<=1275&&this.decoder?.state==='configured');const stamp=index*1000000n/48000n;requireWire(stamp<=BigInt(Number.MAX_SAFE_INTEGER));if(this.pending.size>=8||this.decoder.decodeQueueSize>=8)this.reset(index);const timestamp=Number(stamp);requireWire(this.decoder?.state==='configured'&&!this.pending.has(timestamp));this.pending.set(timestamp,index);this.decoder.decode(new EncodedAudioChunk({type:'key',timestamp,duration:20000,data:r.raw(r.remaining)}));}r.end();this.index=index+960n;break;}
      case 19:{const state=r.u8(),grant=r.u64(),reason=r.u16();r.end();requireWire((state===0||state===3)&&grant===0n&&reason<=6);break;}
      case 23:{const direction=r.u8(),index=r.u64();r.end();requireWire(this.formatted&&direction===1&&index%960n===0n&&index>=this.index);this.reset(index);break;}
      default:requireWire(false);
      }this.rx++;
    }catch(e){if(this.codec===2)this.failDecoder();else this.close();throw e;}
  }
  get encoding(){return this.codec===2?'Opus':'PCM';}
}
/** Bounded PCM playback. AudioWorklet pulls from a maximum ten packet ring.
 * The owning trusted shell supplies the static, same-build worklet module URL. */
export class PCMPlayback implements PlaybackObserver {
  private context?:AudioContext;private node?:AudioWorkletNode;private live=false;private formatted=false;private generation=0;private credits=0;
  constructor(private readonly moduleURL:URL,private readonly status:(state:'muted'|'playing'|'unavailable')=>void){}
  format(){this.formatted=true;}
  async enableFromGesture(){if(this.live||this.context)return;const generation=++this.generation;try{requireWire(isSecureContext&&this.moduleURL.origin===location.origin);const ctx=new AudioContext({sampleRate:48000});this.context=ctx;await ctx.resume();await ctx.audioWorklet.addModule(this.moduleURL.href);if(generation!==this.generation){await ctx.close();return;}const node=new AudioWorkletNode(ctx,'nelvi-ngw-playback',{numberOfInputs:0,numberOfOutputs:1,outputChannelCount:[2]});this.node=node;this.credits=10;node.port.onmessage=e=>{if(generation===this.generation&&e.data==='credit')this.credits=Math.min(10,this.credits+1);};node.connect(ctx.destination);this.live=true;this.status(ctx.state==='running'?'playing':'muted');}catch{if(generation===this.generation){this.closed();this.status('unavailable');}}}
  packet(_index:bigint,samples:Int16Array){if(!this.live||!this.formatted||!this.node||this.credits<=0)return;this.credits--;this.node.port.postMessage(samples,[samples.buffer]);}
  reset(_index:bigint){this.node?.port.postMessage('reset');}
  closed(){++this.generation;this.live=false;this.formatted=false;this.node?.disconnect();this.node?.port.close();this.node=undefined;const ctx=this.context;this.context=undefined;if(ctx&&ctx.state!=='closed')void ctx.close().catch(()=>{});this.status('muted');}
}
