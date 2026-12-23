// Compiled with the shared NGW build. No browser globals or device discovery.
declare const sampleRate:number;
declare abstract class AudioWorkletProcessor {readonly port:MessagePort;abstract process(inputs:Float32Array[][],outputs:Float32Array[][]):boolean;}
declare function registerProcessor(name:string,ctor:new()=>AudioWorkletProcessor):void;
class NelviPlayback extends AudioWorkletProcessor {
  private readonly queue:Int16Array[]=[];private position=0;private primed=false;
  constructor(){super();this.port.onmessage=e=>{if(e.data==='reset'){const n=this.queue.length;this.queue.length=0;this.position=0;this.primed=false;for(let i=0;i<n;i++)this.port.postMessage('credit');return;}if(!(e.data instanceof Int16Array)||e.data.length!==1920||this.queue.length>=10){this.port.postMessage('credit');return;}this.queue.push(e.data);if(this.queue.length>=3)this.primed=true;};}
  process(_inputs:Float32Array[][],outputs:Float32Array[][]){const output=outputs[0];if(!output||output.length!==2)return true;const left=output[0],right=output[1],step=48000/sampleRate;
    for(let i=0;i<left.length;i++){left[i]=right[i]=0;if(!this.primed||!this.queue.length)continue;const frame=this.queue[0],p=Math.floor(this.position);left[i]=frame[2*p]/32768;right[i]=frame[2*p+1]/32768;this.position+=step;while(this.position>=960&&this.queue.length){this.position-=960;this.queue.shift();this.port.postMessage('credit');}if(!this.queue.length){this.primed=false;this.position=0;}}
    return true;}
}
registerProcessor('nelvi-ngw-playback',NelviPlayback);
export {};
