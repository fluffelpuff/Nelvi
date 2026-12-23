import {Envelope, envelope, NGS_MAX, PixelBudget, Reader, requireWire} from './wire.js';

export const RTC_CHUNK=16352;
export type FrameLane='full'|'damage';
interface Transfer { id:bigint; data:Uint8Array; seen:Uint8Array; received:number; release:()=>void; deadline:number; window:bigint; }
/** One bounded receiver per negotiated lane. No partial data escapes this class. */
export class RTCFrameLane {
  private active?:Transfer; private last=0n;
  constructor(private readonly lane:FrameLane,private readonly epoch:bigint,private readonly budget:PixelBudget,
    private readonly complete:(e:Envelope,now:number)=>void,private readonly lost:(wid:bigint,now:number)=>void) {requireWire(epoch!==0n);}
  private discard(notify:boolean,now=0){const t=this.active;this.active=undefined;if(t){t.release();if(notify)this.lost(t.window,now);}}
  close(){this.discard(false);}
  /** A reliable WS notice also covers transfers whose first chunk never arrived. */
  discardThrough(id:bigint){requireWire(this.lane==='damage');if(id>this.last)this.last=id;if(this.active&&this.active.id<=id)this.discard(false);}
  expire(now:number){if(this.active&&now>=this.active.deadline){const t=this.active;this.last=t.id;this.discard(this.lane==='damage',now);requireWire(this.lane==='damage');}}
  receive(chunk:Uint8Array,now:number){
    try{this.expire(now);requireWire(chunk.length>32&&chunk.length<=16384);const r=new Reader(chunk);requireWire(String.fromCharCode(...r.raw(4))==='NGC1');const epoch=r.u64(),id=r.u64(),total=r.u32(),offset=r.u32(),length=r.u32();
      requireWire(epoch===this.epoch&&id!==0n&&total>=32&&total<=NGS_MAX+32&&offset<total&&offset%RTC_CHUNK===0&&length===Math.min(RTC_CHUNK,total-offset)&&length===r.remaining);const data=r.raw(length);r.end();
      if(id<=this.last){requireWire(this.lane==='damage');return;}
      if(this.active&&id<this.active.id){requireWire(this.lane==='damage');return;}
      if(!this.active||id!==this.active.id){
        if(this.lane==='full')requireWire(!this.active&&id===this.last+1n&&offset===0);
        if(offset!==0)return; // unordered damage: never reserve on noninitial chunks
        const h=envelope(data,'NGS1',true);requireWire(h.epoch===epoch&&h.sequence===id&&h.length+32===total&&h.type===(this.lane==='full'?20:21)&&data.length>=56);
        if(this.active){this.last=this.active.id;this.discard(true,now);}
        const wid=new Reader(data.subarray(32)).u64();requireWire(wid!==0n);const count=Math.ceil(total/RTC_CHUNK),release=this.budget.reserve(total+count);
        try{this.active={id,data:new Uint8Array(total),seen:new Uint8Array(count),received:0,release,deadline:now+(this.lane==='full'?5000:250),window:wid};}catch(e){release();throw e;}
      }
      const t=this.active;requireWire(t&&t.id===id&&t.data.length===total);const index=offset/RTC_CHUNK;
      if(t.seen[index]){for(let i=0;i<length;i++)requireWire(t.data[offset+i]===data[i]);return;}
      if(this.lane==='full')requireWire(offset===t.received);
      t.data.set(data,offset);t.seen[index]=1;t.received+=length;
      if(t.received===total){this.active=undefined;this.last=id;try{this.complete(envelope(t.data,'NGS1'),now);}finally{t.release();}}
    }catch(e){this.close();throw e;}
  }
}
/** Client input messages fit at most 64 KiB, use exact NGC1 chunks. */
export function fragmentInput(bytes:Uint8Array,emit:(chunk:ArrayBuffer)=>void){const e=envelope(bytes,'NGS1');requireWire((e.type===24||e.type===35)&&bytes.length<=65536);for(let offset=0;offset<bytes.length;offset+=RTC_CHUNK){const n=Math.min(RTC_CHUNK,bytes.length-offset),b=new Uint8Array(32+n),d=new DataView(b.buffer);b.set([78,71,67,49]);d.setBigUint64(4,e.epoch,true);d.setBigUint64(12,e.sequence,true);d.setUint32(20,bytes.length,true);d.setUint32(24,offset,true);d.setUint32(28,n,true);b.set(bytes.subarray(offset,offset+n),32);emit(b.buffer);}}

export interface RTCSelection {attempt:bigint; iceServers:RTCIceServer[];}
export interface RTCTransport {
  select(selection:RTCSelection):void;
  answer(attempt:bigint,sdp:string):void;
  input(bytes:Uint8Array):void;
  close():void;
}
export interface RTCPeerEvents {
  offer(attempt:bigint,sdp:string):void;
  ready(attempt:bigint):void;
  chunk(lane:FrameLane,bytes:Uint8Array):void;
  failed():void;
}
/** A single authenticated attachment owns this peer. No trickle ICE, external
 * ICE defaults, media tracks or in-band channels. Closing fences callbacks. */
export class BrowserRTCPeer implements RTCTransport {
  private peer?:RTCPeerConnection;private channels:RTCDataChannel[]=[];private attempt=0n;private timer?:ReturnType<typeof setTimeout>;private closed=false;private answered=false;private answerApplied=false;private offered=false;private active=false;
  constructor(private readonly events:RTCPeerEvents,private readonly create:(configuration:RTCConfiguration)=>RTCPeerConnection=c=>new RTCPeerConnection(c)){}
  private deadline(ms:number){clearTimeout(this.timer);this.timer=setTimeout(()=>this.fail(),ms);}
  private fail(){if(this.closed)return;this.close();this.events.failed();}
  private guard(fn:()=>void){if(this.closed)return;try{fn();}catch{this.fail();}}
  select(selection:RTCSelection){requireWire(!this.closed&&!this.peer&&selection.attempt!==0n);this.attempt=selection.attempt;
    try{const p=this.create({iceServers:selection.iceServers,bundlePolicy:'max-bundle',iceCandidatePoolSize:0});this.peer=p;
      p.ondatachannel=e=>{e.channel.close();this.fail();};p.ontrack=()=>this.fail();p.onconnectionstatechange=()=>this.guard(()=>{if(['failed','closed','disconnected'].includes(p.connectionState))this.fail();else this.checkReady();});
      p.oniceconnectionstatechange=()=>this.guard(()=>{if(['failed','closed'].includes(p.iceConnectionState))this.fail();});
      for(const [label,id,ordered] of [['nelvi.full',0,true],['nelvi.damage',2,false],['nelvi.input',4,true]] as const){const ch=p.createDataChannel(label,{id,negotiated:true,protocol:'nelvi-ngs-v1',ordered,...(ordered?{}:{maxRetransmits:0})});this.channels.push(ch);ch.binaryType='arraybuffer';ch.onopen=()=>this.guard(()=>this.checkReady());ch.onclose=()=>this.fail();ch.onerror=()=>this.fail();ch.onmessage=e=>this.guard(()=>{requireWire(this.active&&id!==4&&e.data instanceof ArrayBuffer&&e.data.byteLength<=16384);this.events.chunk(id===0?'full':'damage',new Uint8Array(e.data));});}
      this.deadline(10000);void this.makeOffer(p);
    }catch{this.fail();}
  }
  private async makeOffer(p:RTCPeerConnection){try{const offer=await p.createOffer();if(this.closed)return;await p.setLocalDescription(offer);if(this.closed)return;
      // Gathering may finish before setLocalDescription resolves. Install the
      // callback then recheck; close clears it and the phase deadline.
      const gathered=()=>this.guard(()=>{if(this.offered||p.iceGatheringState!=='complete')return;const sdp=p.localDescription?.sdp;requireWire(sdp&&validSDPText(sdp));this.offered=true;p.onicegatheringstatechange=null;this.deadline(10000);this.events.offer(this.attempt,sdp);});p.onicegatheringstatechange=gathered;gathered();
    }catch{this.fail();}}
  answer(attempt:bigint,sdp:string){requireWire(!this.closed&&this.peer&&this.offered&&!this.answered&&attempt===this.attempt&&validSDPText(sdp));this.answered=true;this.deadline(10000);const p=this.peer;void p.setRemoteDescription({type:'answer',sdp}).then(()=>this.guard(()=>{this.answerApplied=true;this.checkReady();})).catch(()=>this.fail());}
  private checkReady(){const p=this.peer;if(this.active||!this.answerApplied||!p||p.connectionState!=='connected'||this.channels.length!==3||!this.channels.every(c=>c.readyState==='open'))return;
    requireWire(p.sctp&&p.sctp.maxMessageSize>=16384);this.active=true;clearTimeout(this.timer);this.events.ready(this.attempt);
  }
  input(bytes:Uint8Array){requireWire(this.active&&!this.closed);const ch=this.channels[2];requireWire(ch.readyState==='open');fragmentInput(bytes,chunk=>{requireWire(this.channels.reduce((sum,c)=>sum+c.bufferedAmount,0)+chunk.byteLength<=1024*1024);ch.send(chunk);});}
  close(){if(this.closed)return;this.closed=true;this.active=false;clearTimeout(this.timer);for(const c of this.channels){c.onopen=c.onclose=c.onerror=c.onmessage=null;c.close();}this.channels=[];const p=this.peer;this.peer=undefined;if(p){p.ondatachannel=p.ontrack=p.onconnectionstatechange=p.oniceconnectionstatechange=p.onicegatheringstatechange=null;p.close();}}
}
export function validSDPText(sdp:string){return sdp.length>0&&sdp.length<=49152&&!sdp.includes('\0')&&new TextEncoder().encode(sdp).length<=49152;}
