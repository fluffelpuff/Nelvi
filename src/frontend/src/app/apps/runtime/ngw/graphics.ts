import {inflateRectangle} from "./compression.js";
import {Envelope, envelope, fields, hello, message, PixelBudget, Reader, requireWire} from './wire.js';
import {RTCFrameLane, FrameLane, RTCTransport, validSDPText} from './rtc.js';

const motionConfig:VideoDecoderConfig={codec:"vp8",hardwareAcceleration:"prefer-hardware",optimizeForLatency:true};
export async function supportsMotionPlayback(){try{return typeof VideoDecoder!=="undefined"&&typeof EncodedVideoChunk!=="undefined"&&typeof OffscreenCanvas!=="undefined"&&(await VideoDecoder.isConfigSupported(motionConfig)).supported===true;}catch{return false;}}
export interface WindowDescriptor { readonly id:bigint; readonly parent:bigint; readonly revision:bigint; readonly x:number; readonly y:number; readonly rootWidth:number; readonly rootHeight:number; readonly scale:number; readonly ox:number; readonly oy:number; readonly canvasWidth:number; readonly canvasHeight:number; readonly width:number; readonly height:number; readonly decoration:number; readonly state:number; readonly title:string; readonly appId:string; }
interface Image { frame:bigint; revision:bigint; pixels:Uint8Array; refs:number; release:()=>void; }
export interface FrameLease {readonly window:WindowDescriptor;readonly pixels:Uint8Array;release():void;}
interface WindowState { descriptor:WindowDescriptor; image?:Image; lastFrame:bigint; }
interface DamageNotice {wid:bigint;revision:bigint;frame:bigint;base:bigint;transfer:bigint;total:number;}
interface PendingDamage extends DamageNotice {deadline:number;}
function damageInfo(r:Reader,transfer:bigint,total:number):DamageNotice {return {wid:r.u64(),revision:r.u64(),frame:r.u64(),base:r.u64(),transfer,total};}
function sameDamage(a:DamageNotice,b:DamageNotice){return a.wid===b.wid&&a.revision===b.revision&&a.frame===b.frame&&a.base===b.base&&a.transfer===b.transfer&&a.total===b.total;}
export interface GraphicsObserver { windows(windows:readonly WindowDescriptor[]):void; frame(window:WindowDescriptor):void; cursor(window:bigint,hotX:number,hotY:number,width:number,height:number,pixels:Uint8Array,shape?:number):void; ready(ready:boolean):void; inputBlocked?(id:bigint):void; }
function windowDescriptor(r:Reader): WindowDescriptor {
  const id=r.u64(),parent=r.u64(),revision=r.u64(),x=r.i32(),y=r.i32(),rootWidth=r.u32(),rootHeight=r.u32(),scale=r.u32(),ox=r.i32(),oy=r.i32(),canvasWidth=r.u32(),canvasHeight=r.u32(),decoration=r.u8(),state=r.u16(),title=r.str(),appId=r.str();
  requireWire(id!==0n&&id!==parent&&revision!==0n&&rootWidth>0&&rootHeight>0&&scale>=120&&scale<=480&&ox<=0&&oy<=0&&canvasWidth>0&&canvasHeight>0&&ox+canvasWidth>=rootWidth&&oy+canvasHeight>=rootHeight&&decoration<=2&&(state&~31)===0);
  const width=Math.ceil(canvasWidth*scale/120),height=Math.ceil(canvasHeight*scale/120); requireWire(width>0&&width<=3840&&height>0&&height<=2160);
  return Object.freeze({id,parent,revision,x,y,rootWidth,rootHeight,scale,ox,oy,canvasWidth,canvasHeight,width,height,decoration,state,title,appId});
}
function sameGeometry(a:WindowDescriptor,b:WindowDescriptor) { return a.rootWidth===b.rootWidth&&a.rootHeight===b.rootHeight&&a.scale===b.scale&&a.ox===b.ox&&a.oy===b.oy&&a.canvasWidth===b.canvasWidth&&a.canvasHeight===b.canvasHeight; }
function rawPixels(r:Reader,w:number,h:number,budget:PixelBudget,compressed:boolean,temporary:(()=>void)[]) { const tag=r.u8(),n=w*h*4;requireWire(tag===1||tag===3&&compressed);let b=r.blob(n);if(tag===3){requireWire(b.length<n);temporary.push(budget.reserve(n));const pixels=new Uint8Array(n);inflateRectangle(b,pixels);b=pixels;}requireWire(b.length===n);for(let i=0;i<n;i+=4)requireWire(b[i]<=b[i+3]&&b[i+1]<=b[i+3]&&b[i+2]<=b[i+3]);return b; }
/** One ordered attachment. A new instance is required on reconnect; never reuse input or ACK state. */
export class GraphicsReceiver {
  private readonly states=new Map<bigint,WindowState>();
  private started=false;private epoch=0n; private rx=1n; private tx=1n; private readonly retired=new Set<bigint>(); private snap=false; private synced=false; private closed=false;
  private motionDecoder?:VideoDecoder;private motionStorageRelease?:()=>void;private motionID=0n;private motionRevision=0n;private motionPending?:{id:bigint;rev:bigint;frame:bigint;w:number;h:number;timestamp:number;deadline:number;release:()=>void};private motionSerial=0;private motionFrames=0;
  private resizeId=0n;private capabilities=0;private offered=0;private encodedPixelBytes=0;private decodedPixelBytes=0;private compressedRects=0;
  onPong?: (nonce:bigint)=>void;
  ping(nonce:bigint){requireWire(this.ready);this.emit(4,fields([nonce]));}
  private lanes?:Record<FrameLane,RTCFrameLane>;
  private readonly notices=new Map<bigint,PendingDamage>();private readonly completedDamage=new Map<bigint,PendingDamage>();private readonly recovering=new Map<bigint,number>();
  readonly budget:PixelBudget;
  private modeConfirmed=false;private rtcAttempt=0n;private offerSent=false;private answerReceived=false;private inputSeq=1n;private fence=0n;private pendingControl?:{type:number;payload:Uint8Array;fence:bigint;sent:boolean;applied:boolean;revision:bigint;deadline:number};
  constructor(private readonly send:(bytes:Uint8Array)=>void,private readonly observer:GraphicsObserver,private readonly metadataAck=false,budget=new PixelBudget(),private readonly negotiateTransport=false,private readonly rtc?:RTCTransport,private readonly allowMotion=false) {requireWire((!negotiateTransport||metadataAck)&&(!rtc||negotiateTransport));this.budget=budget;}
  compressionSample(){const result={encoded:this.encodedPixelBytes,decoded:this.decodedPixelBytes,compressedRects:this.compressedRects,motionFrames:this.motionFrames};this.encodedPixelBytes=this.decodedPixelBytes=this.compressedRects=this.motionFrames=0;return result;}
  private pixels(r:Reader,w:number,h:number,temporary:(()=>void)[]){const before=r.remaining,wasCompressed=r.bytes[r.bytes.length-before]===3;const pixels=rawPixels(r,w,h,this.budget,(this.capabilities&16)!==0,temporary);this.encodedPixelBytes+=before-r.remaining-5;this.decodedPixelBytes+=pixels.length;if(wasCompressed)this.compressedRects++;return pixels;}
  get ready() {return this.synced&&!this.closed;}
  get transportEpoch(){return this.epoch;}
  get rtcSelected(){return this.rtcAttempt!==0n;}
  get transportMode(){return this.lanes&&this.rtc?'WebRTC':'WebSocket';}
  get controlPending(){return !!this.pendingControl;}
  get touchAvailable(){return !this.closed&&(this.capabilities&4)!==0;}
  start(viewport?:Uint8Array){requireWire(!this.started&&!this.closed&&this.epoch===0n);this.started=true;this.offered=(this.rtc?13:5)|(viewport?48:0)|(this.allowMotion?64:0);this.send(hello('NGS1',this.offered,viewport));}
  outputGeometry(viewport:Uint8Array){if(this.ready&&(this.capabilities&32)!==0&&!this.controlPending){this.emit(38,viewport);return true;}return false;}
  private emit(type:number,payload:Uint8Array){requireWire(!this.closed&&this.epoch!==0n&&this.tx<=0xffffffffffffffffn);this.send(message('NGS1',type,this.epoch,this.tx++,payload));}
  private publish(){this.observer.windows(Array.from(this.states.values(),s=>s.descriptor));}
  private dropImage(s:WindowState){const image=s.image;s.image=undefined;if(image&&--image.refs===0)image.release();}
  acquireFrame(id:bigint):FrameLease|undefined{const s=this.states.get(id);if(!s?.image)return;const image=s.image;image.refs++;let live=true;return {window:s.descriptor,pixels:image.pixels,release:()=>{if(live){live=false;if(--image.refs===0)image.release();}}};}
  close(){if(this.closed)return;this.closed=true;this.stopMotion();this.synced=false;this.rtc?.close();this.pendingControl=undefined;this.lanes?.full.close();this.lanes?.damage.close();this.lanes=undefined;this.notices.clear();this.completedDamage.clear();this.recovering.clear();for(const s of this.states.values())this.dropImage(s);this.states.clear();this.retired.clear();this.observer.ready(false);this.publish();this.observer.cursor(0n,0,0,0,0,new Uint8Array());}
  receive(bytes:Uint8Array,now=performance.now()){
    requireWire(this.started&&!this.closed);let release:()=>void=()=>{};
    try {release=this.budget.reserve(bytes.byteLength);this.expireChunks(now);const e=envelope(bytes,'NGS1');
      requireWire(e.sequence===this.rx&&(!this.epoch?e.type===2:e.epoch===this.epoch&&e.type!==2));this.apply(e,now);this.rx++;
    } catch(e){this.close();throw e;}finally{release();}
  }
  /** Called only by the authenticated transport owner after actual mode confirmation. */
  enableFrameLanes(){
    requireWire((!this.negotiateTransport||this.modeConfirmed&&this.rtcAttempt!==0n)&&this.epoch!==0n&&!this.snap&&!this.lanes&&!this.closed);
    const apply=(e:Envelope,now:number)=>{const r=new Reader(e.payload);if(e.type===21){const info=damageInfo(new Reader(e.payload),e.sequence,e.payload.length+32),s=this.states.get(info.wid);if(!s||info.revision<s.descriptor.revision||info.frame<=s.lastFrame||this.recovering.has(info.wid))return;
      const notice=this.notices.get(info.wid);if(notice){requireWire(sameDamage(notice,info));this.notices.delete(info.wid);}else if(this.rtc){requireWire(!this.completedDamage.has(info.wid));this.completedDamage.set(info.wid,{...info,deadline:now+5000});}}
      this.applyFrame(e.type,r,true,now);};
    const lost=(id:bigint,now:number)=>{if(this.states.has(id)){if(this.rtc)this.requestDamageResync(id,now);else this.emit(26,fields([id]));}};
    this.lanes={full:new RTCFrameLane('full',this.epoch,this.budget,apply,lost),damage:new RTCFrameLane('damage',this.epoch,this.budget,apply,lost)};
  }
  receiveChunk(lane:FrameLane,bytes:Uint8Array,now:number){requireWire(this.lanes&&!this.closed&&this.snap);let release:()=>void=()=>{};try{release=this.budget.reserve(bytes.byteLength);this.expireChunks(now);this.lanes[lane].receive(bytes,now);}catch(e){this.close();throw e;}finally{release();}}
  expireChunks(now:number){try{if(this.motionPending&&now>=this.motionPending.deadline)this.motionFailure();for(const n of this.notices.values())if(now>=n.deadline){this.lanes?.damage.discardThrough(n.transfer);this.requestDamageResync(n.wid,now);}for(const n of this.completedDamage.values())requireWire(now<n.deadline);for(const deadline of this.recovering.values())requireWire(now<deadline);this.lanes?.full.expire(now);this.lanes?.damage.expire(now);requireWire(!this.pendingControl||now<this.pendingControl.deadline);}catch(e){this.close();throw e;}}
  private clearDamage(id:bigint){const n=this.notices.get(id);if(n)this.lanes?.damage.discardThrough(n.transfer);this.notices.delete(id);this.completedDamage.delete(id);this.recovering.delete(id);}
  private requestDamageResync(id:bigint,now:number){const s=this.states.get(id);if(!s||this.recovering.has(id))return;if(!this.pendingControl)this.releaseInput(id);this.observer.inputBlocked?.(id);this.clearDamage(id);this.recovering.set(id,now+5000);this.emit(26,fields([id]));}
  private notice(r:Reader,now:number){requireWire(this.lanes&&this.synced);const info=damageInfo(r,0n,0);info.transfer=r.u64();info.total=r.u32();r.end();requireWire(info.wid!==0n&&info.revision!==0n&&info.base!==0n&&info.frame>info.base&&info.transfer!==0n&&info.total>=91&&info.total<=32*1024*1024+32);const s=this.states.get(info.wid);if(!s||info.revision<s.descriptor.revision)return;requireWire(info.revision===s.descriptor.revision&&(s.descriptor.state&1)!==0);const complete=this.completedDamage.get(info.wid);if(complete){requireWire(sameDamage(complete,info));this.completedDamage.delete(info.wid);return;}if(this.recovering.has(info.wid)||info.frame<=s.lastFrame)return;const previous=this.notices.get(info.wid);if(previous){requireWire(sameDamage(previous,info));return;}if(s.image?.frame!==info.base){this.lanes.damage.discardThrough(info.transfer);this.requestDamageResync(info.wid,now);return;}this.notices.set(info.wid,{...info,deadline:now+250});}
  rtcOffer(attempt:bigint,sdp:string){requireWire(this.rtc&&attempt!==0n&&attempt===this.rtcAttempt&&!this.modeConfirmed&&!this.offerSent&&validSDPText(sdp));this.offerSent=true;const text=new TextEncoder().encode(sdp),payload=new Uint8Array(12+text.length);payload.set(fields([attempt]));new DataView(payload.buffer).setUint32(8,text.length,true);payload.set(text,12);this.emit(29,payload);}
  rtcReady(attempt:bigint){requireWire(this.rtc&&attempt===this.rtcAttempt&&!this.modeConfirmed&&this.answerReceived);this.modeConfirmed=true;this.enableFrameLanes();const b=new Uint8Array(10);b.set(fields([attempt]));b[8]=1;this.emit(32,b);}
  private emitInput(type:number,payload:Uint8Array){if(!this.lanes){this.emit(type,payload);return;}requireWire(this.rtc&&this.modeConfirmed&&this.inputSeq<=0xffffffffffffffffn);this.rtc.input(message('NGS1',type,this.epoch,this.inputSeq++,payload));}
  private control(type:number,payload:Uint8Array){if(!this.lanes){this.emit(type,payload);return;}if(this.pendingControl)return;requireWire(this.rtc&&this.fence<0xffffffffffffffffn);const s=this.states.get(new Reader(payload).u64());requireWire(s);const fence=++this.fence;this.pendingControl={type,payload,fence,sent:false,applied:false,revision:s.descriptor.revision,deadline:performance.now()+5000};this.emitInput(35,fields([fence]));}
  private finishControl(){const p=this.pendingControl;if(!p?.applied)return;const r=new Reader(p.payload),s=this.states.get(r.u64());if(!s){this.pendingControl=undefined;return;}const d=s.descriptor;if(p.type===25){r.u64();const width=r.u32(),height=r.u32(),scale=r.u32();if(d.revision===p.revision&&(d.rootWidth!==width||d.rootHeight!==height||d.scale!==scale))return;}else{const action=r.u8();if(action===1&&!(d.state&16)||action===2&&(d.state&1)||action===3&&!(d.state&2)||action===4&&(d.state&14)!==0||action===5&&!(d.state&8)||action===6&&!(d.state&4)||action===7&&(d.state&4))return;}this.pendingControl=undefined;}
  private apply(e:Envelope,now:number){
    const r=new Reader(e.payload);
    if(e.type===2){requireWire(r.u16()===1&&r.u16()===0);const caps=r.u32();requireWire((caps&1)===1&&(caps&~this.offered)===0);r.end();this.capabilities=caps;this.epoch=e.epoch;return;}
    if(e.type===31){requireWire(this.negotiateTransport&&!this.modeConfirmed&&!this.snap&&!this.rtcAttempt);const attempt=r.u64(),mode=r.u8(),media=r.u8(),relay=r.u8();requireWire(attempt!==0n&&media===0&&mode<=1&&relay<=1);
      if(mode===0){requireWire(relay===0);r.end();this.modeConfirmed=true;const confirm=new Uint8Array(10);confirm.set(fields([attempt]));this.emit(32,confirm);return;}
      requireWire(this.rtc&&(this.capabilities&8)!==0);const iceServers:RTCIceServer[]=[];if(relay){const urls=r.str(512),username=r.str(512),credential=r.str(512);requireWire(/^turns:(?:\[[0-9a-fA-F:]+\]|[a-zA-Z0-9.-]+):[0-9]{1,5}\?transport=tcp$/.test(urls)&&username.length>0&&credential.length>0);iceServers.push({urls,username,credential});}r.end();this.rtcAttempt=attempt;this.rtc.select({attempt,iceServers});return;
    }
    if(e.type===30){requireWire(this.rtc&&this.rtcAttempt!==0n&&!this.modeConfirmed&&this.offerSent&&!this.answerReceived);const attempt=r.u64(),b=r.blob(49152);r.end();const sdp=new TextDecoder('utf-8',{fatal:true}).decode(b);requireWire(attempt===this.rtcAttempt&&validSDPText(sdp));this.answerReceived=true;this.rtc.answer(attempt,sdp);return;}
    if(e.type===3){const code=r.u16();requireWire(code>=1&&code<=8);r.str(4096);r.end();throw new Error('NGW_REMOTE_ERROR');}
    requireWire(!this.negotiateTransport||this.modeConfirmed);
    if(e.type===4||e.type===5){requireWire(e.payload.length===8);if(e.type===4)this.emit(5,e.payload);else this.onPong?.(r.u64());return;}
    if(e.type===16){requireWire(!this.snap);const count=r.u16();requireWire(count<=64);const initial=new Map<bigint,WindowState>();for(let i=0;i<count;i++){const w=windowDescriptor(r);requireWire(!initial.has(w.id)&&(w.parent===0n||initial.has(w.parent)));initial.set(w.id,{descriptor:w,lastFrame:0n});}r.end();for(const [id,s] of initial)this.states.set(id,s);this.snap=true;this.publish();this.ackMetadata(e);return;}
    requireWire(this.snap);
    switch(e.type){
      case 17:{requireWire(this.synced);const w=windowDescriptor(r);r.end();requireWire(this.states.size<64&&!this.states.has(w.id)&&!this.retired.has(w.id)&&(w.parent===0n||this.states.has(w.parent)));this.states.set(w.id,{descriptor:w,lastFrame:0n});this.publish();this.ackMetadata(e);break;}
      case 18:{requireWire(this.synced);const w=windowDescriptor(r);r.end();const s=this.states.get(w.id);requireWire(s&&w.revision>=s.descriptor.revision&&(w.revision!==s.descriptor.revision||sameGeometry(w,s.descriptor)));let p=w.parent;const seen=new Set([w.id]);while(p!==0n){const parent=this.states.get(p);requireWire(parent&&!seen.has(p));seen.add(p);p=parent.descriptor.parent;}if(w.revision!==s.descriptor.revision||((s.descriptor.state&8)!==0&&(w.state&8)===0)){if(this.motionID===w.id)this.stopMotion();this.clearDamage(w.id);this.dropImage(s);}s.descriptor=w;this.publish();this.ackMetadata(e);break;}
      case 19:{requireWire(this.synced);const id=r.u64();r.end();const s=this.states.get(id);requireWire(s);for(const q of this.states.values())requireWire(q.descriptor.parent!==id);if(this.motionID===id)this.stopMotion();this.clearDamage(id);this.dropImage(s);this.states.delete(id);this.retired.add(id);if(this.retired.size>64)this.retired.delete(this.retired.values().next().value!);this.publish();break;}
      case 20:case 21:requireWire(!this.lanes);this.applyFrame(e.type,r);break;
      case 23:{const id=r.u64(),visible=r.u8(),x=r.u16(),y=r.u16(),w=r.u16(),h=r.u16(),pixels=r.blob(128*128*4);r.end();requireWire(visible===0?((id===0n||this.states.has(id))&&x===0&&y===0&&w===0&&h===0&&pixels.length===0):visible===2?(this.states.has(id)&&x>=1&&x<=34&&y===0&&w===0&&h===0&&pixels.length===0):(visible===1&&this.states.has(id)&&w>0&&h>0&&w<=128&&h<=128&&x<w&&y<h&&pixels.length===w*h*4));for(let i=0;i<pixels.length;i+=4)requireWire(pixels[i]<=pixels[i+3]&&pixels[i+1]<=pixels[i+3]&&pixels[i+2]<=pixels[i+3]);this.observer.cursor(id,visible===2?0:x,y,w,h,pixels,visible===2?x:undefined);break;}
      case 28:r.end();requireWire(!this.synced);for(const s of this.states.values())requireWire(!(s.descriptor.state&1)||!!s.image);this.synced=true;this.observer.ready(true);break;
      case 34:this.notice(r,now);break;
      case 36:{const fence=r.u64();r.end();const pending=this.pendingControl;requireWire(this.lanes&&pending&&!pending.sent&&pending.fence===fence);pending.sent=true;pending.deadline=performance.now()+5000;this.emit(pending.type,pending.payload);break;}
      case 37:{const fence=r.u64(),result=r.u8();r.end();const pending=this.pendingControl;requireWire(this.lanes&&pending?.sent&&!pending.applied&&pending.fence===fence&&result<=1);if(result===1)this.pendingControl=undefined;else{pending.applied=true;pending.deadline=now+5000;this.finishControl();}break;}
      default:requireWire(false);
    }
    this.finishControl();
  }
  private ackMetadata(e:Envelope){if(this.metadataAck)this.emit(33,fields([e.sequence]));}
  private applyFrame(type:number,r:Reader,lane=false,now=performance.now()){
    const id=r.u64(),rev=r.u64(),frame=r.u64(),s=this.states.get(id);requireWire(frame!==0n);if(lane&&(!s||rev<s.descriptor.revision||frame<=s.lastFrame))return;requireWire(s);const w=s.descriptor;if(lane&&rev!==w.revision){if(this.rtc)this.requestDamageResync(id,now);else this.emit(26,fields([id]));return;}requireWire(rev===w.revision&&frame>s.lastFrame);const n=w.width*w.height*4;const temporary:(()=>void)[]=[];try{
    if(type===20){const width=r.u32(),height=r.u32();requireWire(width===w.width&&height===w.height);if(r.bytes[r.bytes.length-r.remaining]===4){this.receiveMotion(r,s,id,rev,frame,now);return;}if(this.motionID===id)this.stopMotion();const p=this.pixels(r,width,height,temporary);r.end();const release=temporary.pop()||this.budget.reserve(n);let pixels:Uint8Array;try{pixels=p.buffer===r.bytes.buffer?p.slice():p;}catch(e){release();throw e;}this.clearDamage(id);this.dropImage(s);s.image={frame,revision:rev,pixels,refs:1,release};}
    else{requireWire(this.motionID!==id);const base=r.u64(),count=r.u16();requireWire(base!==0n&&base<frame&&count>0&&count<=64);const rects:{x:number;y:number;w:number;h:number;p:Uint8Array}[]=[];
      for(let i=0;i<count;i++){const x=r.u32(),y=r.u32(),rw=r.u32(),rh=r.u32();requireWire(rw>0&&rh>0&&x+rw<=w.width&&y+rh<=w.height);const prev=rects[i-1];requireWire(!prev||prev.y<y||(prev.y===y&&prev.x<x));for(const q of rects)requireWire(x>=q.x+q.w||q.x>=x+rw||y>=q.y+q.h||q.y>=y+rh);rects.push({x,y,w:rw,h:rh,p:this.pixels(r,rw,rh,temporary)});}
      r.end();if(!s.image||s.image.frame!==base||s.image.revision!==rev){if(lane&&this.rtc)this.requestDamageResync(id,now);else this.emit(26,fields([id]));return;}
      // An in-flight renderer may still hold the previous image. Keep that lease
      // immutable; account replacement and previous allocation simultaneously.
      if(s.image.refs>1){let release:()=>void;try{release=this.budget.reserve(n);}catch{if(lane&&this.rtc)this.requestDamageResync(id,now);else this.emit(26,fields([id]));return;}let pixels:Uint8Array;try{pixels=s.image.pixels.slice();}catch(e){release();throw e;}this.dropImage(s);s.image={frame:base,revision:rev,pixels,refs:1,release};}
      // All rectangles, lengths and pixel values are validated before any mutation.
      for(const q of rects)for(let y=0;y<q.h;y++)s.image.pixels.set(q.p.subarray(y*q.w*4,(y+1)*q.w*4),((q.y+y)*w.width+q.x)*4);s.image.frame=frame;
    }
    s.lastFrame=frame;this.emit(22,fields([id,rev,frame]));this.observer.frame(w);
    }finally{for(const release of temporary)release();}
  }
  private stopMotion(){const decoder=this.motionDecoder;this.motionDecoder=undefined;this.motionID=0n;this.motionRevision=0n;const pending=this.motionPending;this.motionPending=undefined;pending?.release();this.motionStorageRelease?.();this.motionStorageRelease=undefined;if(decoder&&decoder.state!=='closed')decoder.close();}
  private motionFailure(){const id=this.motionID;this.stopMotion();if(id!==0n&&!this.closed){try{this.requestDamageResync(id,performance.now());}catch{this.close();}}}
  private receiveMotion(r:Reader,s:WindowState,id:bigint,rev:bigint,frame:bigint,now:number){
    requireWire(this.allowMotion&&(this.capabilities&64)!==0&&r.u8()===4);const b=new Reader(r.blob(512*1024+5));r.end();const key=b.u8(),w=b.u16(),h=b.u16(),packet=b.raw(b.remaining);requireWire(key<=1&&w>=64&&w<=1280&&h>=64&&h<=720&&w%2===0&&h%2===0&&packet.length>=3&&((packet[0]&1)===0)===(key===1));
    if(key===1)requireWire(packet.length>=10&&packet[3]===0x9d&&packet[4]===1&&packet[5]===0x2a&&((packet[6]|packet[7]<<8)&0x3fff)===w&&((packet[8]|packet[9]<<8)&0x3fff)===h);if(this.recovering.has(id))return;
    if(key===1&&(!this.motionDecoder||this.motionID!==id||this.motionRevision!==rev)){this.stopMotion();this.motionID=id;this.motionRevision=rev;try{this.motionStorageRelease=this.budget.reserve(16*1024*1024);const decoder=new VideoDecoder({output:f=>{if(this.motionDecoder!==decoder){f.close();return;}this.presentMotion(f);},error:()=>{if(this.motionDecoder===decoder)this.motionFailure();}});this.motionDecoder=decoder;decoder.configure(motionConfig);}catch{this.motionFailure();return;}}
    if(!this.motionDecoder||this.motionID!==id||this.motionRevision!==rev||this.motionPending){this.stopMotion();this.motionID=id;this.motionFailure();return;}
    let release:()=>void;try{release=this.budget.reserve(packet.length+s.descriptor.width*s.descriptor.height*8);}catch{this.motionFailure();return;}
    const timestamp=++this.motionSerial*33333;this.motionPending={id,rev,frame,w,h,timestamp,deadline:now+1500,release};try{this.motionDecoder.decode(new EncodedVideoChunk({type:key?'key':'delta',timestamp,data:packet}));this.encodedPixelBytes+=packet.length;this.decodedPixelBytes+=s.descriptor.width*s.descriptor.height*4;this.motionFrames++;}catch{this.motionFailure();}
  }
  private presentMotion(decoded:VideoFrame){const p=this.motionPending;try{requireWire(p&&decoded.timestamp===p.timestamp&&decoded.displayWidth===p.w&&decoded.displayHeight===p.h&&decoded.codedWidth<=1280&&decoded.codedHeight<=736);const s=this.states.get(p.id);requireWire(s&&s.descriptor.revision===p.rev&&p.frame>s.lastFrame);const w=s.descriptor;const canvas=new OffscreenCanvas(w.width,w.height),ctx=canvas.getContext('2d',{alpha:false,willReadFrequently:true});requireWire(ctx);ctx.drawImage(decoded,0,0,w.width,w.height);const data=ctx.getImageData(0,0,w.width,w.height).data;const pixels=new Uint8Array(data.buffer,data.byteOffset,data.byteLength);p.release();this.motionPending=undefined;const release=this.budget.reserve(pixels.length);this.dropImage(s);s.image={frame:p.frame,revision:p.rev,pixels,refs:1,release};s.lastFrame=p.frame;this.clearDamage(p.id);this.emit(22,fields([p.id,p.rev,p.frame]));this.observer.frame(w);}catch{this.motionFailure();}finally{decoded.close();}}
  canInput(id:bigint){const s=this.states.get(id);return (!this.lanes||!!this.rtc)&&!this.pendingControl&&!this.recovering.has(id)&&this.ready&&!!s?.image&&(s.descriptor.state&9)===1;}
  private inputWindow(id:bigint){const s=this.states.get(id);requireWire(this.canInput(id)&&s);return s.descriptor;}
  pointer(id:bigint,x:number,y:number){const w=this.inputWindow(id);requireWire(Number.isFinite(x)&&Number.isFinite(y)&&x>=w.ox&&y>=w.oy&&x<w.ox+w.canvasWidth&&y<w.oy+w.canvasHeight);const body=new Uint8Array(8),d=new DataView(body.buffer);d.setInt32(0,Math.round(x*256),true);d.setInt32(4,Math.round(y*256),true);this.input(w,1,body);}
  axis(id:bigint,x:number,y:number){const w=this.inputWindow(id);requireWire(Number.isFinite(x)&&Number.isFinite(y));const b=new Uint8Array(8),d=new DataView(b.buffer);d.setInt32(0,Math.round(Math.max(-120,Math.min(120,x))*256),true);d.setInt32(4,Math.round(Math.max(-120,Math.min(120,y))*256),true);this.input(w,3,b);}
  button(id:bigint,code:number,down:boolean){requireWire(Number.isInteger(code)&&code>=272&&code<=276);this.keyBody(id,2,code,down);}
  key(id:bigint,code:number,down:boolean){requireWire(Number.isInteger(code)&&code>=1&&code<=767);this.keyBody(id,4,code,down);}
  private keyBody(id:bigint,kind:number,code:number,down:boolean){const w=this.inputWindow(id),b=new Uint8Array(3);new DataView(b.buffer).setUint16(0,code,true);b[2]=down?1:0;this.input(w,kind,b);}
  releaseInput(id:bigint){if((!this.lanes||this.rtc)&&this.ready&&this.states.has(id)){if(this.pendingControl){this.close();throw new Error('NGW_INPUT_FENCE_INTERRUPTED');}this.input(this.states.get(id)!.descriptor,9,new Uint8Array());}}
  // The negotiated NGS touch capability is independent of browser device detection.
  touch(id:bigint,kind:5|6|7|8,contact=0,x=0,y=0){
    const w=this.inputWindow(id);requireWire(this.touchAvailable&&[5,6,7,8].includes(kind)&&Number.isInteger(contact)&&contact>=0&&contact<=0xffffffff);
    const body=new Uint8Array(kind===5||kind===6?12:kind===7?4:0),d=new DataView(body.buffer);
    if(kind!==8)d.setUint32(0,contact,true);
    if(kind===5||kind===6){requireWire(Number.isFinite(x)&&Number.isFinite(y)&&x>=w.ox&&y>=w.oy&&x<w.ox+w.canvasWidth&&y<w.oy+w.canvasHeight);d.setInt32(4,Math.min((w.ox+w.canvasWidth)*256-1,Math.round(x*256)),true);d.setInt32(8,Math.min((w.oy+w.canvasHeight)*256-1,Math.round(y*256)),true);}
    this.input(w,kind,body);
  }
  private input(w:WindowDescriptor,kind:number,body:Uint8Array){const b=new Uint8Array(17+body.length);b.set(fields([w.id,w.revision]));b[16]=kind;b.set(body,17);this.emitInput(24,b);}
  resize(id:bigint,lw:number,lh:number,scale:number){this.inputWindow(id);requireWire([lw,lh,scale].every(Number.isInteger)&&lw>0&&lh>0&&scale>=120&&scale<=480&&Math.ceil(lw*scale/120)<=3840&&Math.ceil(lh*scale/120)<=2160);const b=new Uint8Array(28),d=new DataView(b.buffer);b.set(fields([id,++this.resizeId]));d.setUint32(16,lw,true);d.setUint32(20,lh,true);d.setUint32(24,scale,true);this.control(25,b);}
  action(id:bigint,action:number){requireWire((!this.lanes||!!this.rtc)&&this.ready&&this.states.has(id)&&Number.isInteger(action)&&action>=1&&action<=7);const b=new Uint8Array(9);b.set(fields([id]));b[8]=action;this.control(27,b);}
}
