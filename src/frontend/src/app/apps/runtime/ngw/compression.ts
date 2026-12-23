import {inflateInit, inflate, inflateEnd} from '../../../../vendor/novnc/vendor/pako/lib/zlib/inflate.js';
import ZStream from '../../../../vendor/novnc/vendor/pako/lib/zlib/zstream.js';
import {requireWire} from './wire.js';

/** Independent zlib rectangle: bound output before decoding, require exact
 * output and a validated stream trailer; reject trailing bytes and bombs. */
export function inflateRectangle(source:Uint8Array,destination:Uint8Array){
  requireWire(source.length>0&&source.length<destination.length);
  const stream=new ZStream();
  requireWire(inflateInit(stream)===0);
  try{
    Object.assign(stream,{input:source,next_in:0,avail_in:source.length,output:destination,next_out:0,avail_out:destination.length});
    const result=inflate(stream,4); // Z_FINISH
    requireWire(result===1&&stream.next_out===destination.length&&stream.avail_in===0);
  }finally{inflateEnd(stream);}
}
