// Opt-in test fixture. Implements the existing nelvi.service/1 wire contract,
// not a new Core endpoint or second service SDK. It has no outgoing requests.
import http from 'node:http';
import {createHash} from 'node:crypto';

const port = Number(process.env.NELVI_SERVICE_API_PORT);
if (!Number.isInteger(port) || port < 1024 || port > 65535) throw Error('invalid NELVI_SERVICE_API_PORT');
const maxBody = 65536;
const source = `(() => {
  const output = document.querySelector('#status');
  const socketOutput = document.querySelector('#socket');
  const btn = document.querySelector('#close');
  let parentOrigin = '';
  let windowId = '';
  let nonce = '';
  window.addEventListener('message', (event) => {
    if (event.source !== window.parent || !event.data || event.data.protocol !== 'nelvi.system-surface/v1') return;
    if (typeof event.data.nonce !== 'string' || typeof event.data.windowId !== 'string') return;
    if (!parentOrigin) {parentOrigin=event.origin; nonce=event.data.nonce; windowId=event.data.windowId;}
    if (parentOrigin !== event.origin || nonce !== event.data.nonce || windowId !== event.data.windowId) return;
    if (event.data.type === 'hello') {
      output.textContent = 'Surface bereit';
      window.parent.postMessage({protocol:'nelvi.system-surface/v1',type:'ready',windowId,nonce},parentOrigin);
    }
  });
  btn.addEventListener('click', () => {
    if (parentOrigin) window.parent.postMessage({protocol:'nelvi.system-surface/v1',type:'close-request',windowId,nonce},parentOrigin);
  });
  const ws = new WebSocket(new URL('socket',location.href).href.replace(/^http/,'ws'));
  ws.addEventListener('open',()=>ws.send('ping'));
  ws.addEventListener('message', event=>socketOutput.textContent=event.data);
  ws.addEventListener('error',()=>socketOutput.textContent='WebSocket fehlgeschlagen');
})();`;
const html = `<!doctype html><html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>System-Surface-Smoke</title></head><body><h1>Nelvi System-Surface-Smoke</h1><p id="status">Warte auf Workspace-Handshake</p><p id="socket">WebSocket wird verbunden</p><button id="close" type="button">Fenster schließen</button><script src="smoke.js" defer></script></body></html>`;

function send(res, status, type, body) {
  const bytes = Buffer.from(body);
  res.writeHead(status, {'Content-Type':type,'Content-Length':bytes.length,'Cache-Control':'no-store','X-Content-Type-Options':'nosniff'}).end(bytes);
}
async function readLimited(req) {
  let count = 0; const chunks=[];
  for await (const chunk of req) {count+=chunk.length; if(count>maxBody) throw Error('body too large');chunks.push(chunk);}
  return Buffer.concat(chunks).toString('utf8');
}
const server = http.createServer(async (req,res) => {
  const path = new URL(req.url || '/', 'http://service.invalid').pathname;
  if (req.method==='POST' && path==='/v1/invoke') {
    try {
      const request=JSON.parse(await readLimited(req));
      if (request.protocol!=='nelvi.service/1' || request.type!=='invoke' || !request.id || request.method!=='ping') throw Error('invalid invocation');
      send(res,200,'application/json',JSON.stringify({protocol:'nelvi.service/1',type:'result',id:request.id,result:{ok:true}}));
    } catch {send(res,400,'application/json',JSON.stringify({protocol:'nelvi.service/1',type:'error',id:'',error:{code:'INVALID_REQUEST',message:'invalid invocation'}}));}
    return;
  }
  if (req.method!=='GET' && req.method!=='HEAD') {send(res,405,'text/plain','method not allowed');return;}
  if(path==='/ui/' || path==='/ui/index.html') {send(res,200,'text/html; charset=utf-8',req.method==='HEAD'?'':html);return;}
  if(path==='/ui/smoke.js') {send(res,200,'text/javascript; charset=utf-8',req.method==='HEAD'?'':source);return;}
  if(path==='/ui/redirect') {res.writeHead(302,{'Location':'https://untrusted.example.invalid/'}).end();return;}
  send(res,404,'text/plain','not found');
});
server.on('upgrade',(req,socket)=>{
  if(req.url!=='/ui/socket' || req.headers.upgrade?.toLowerCase()!=='websocket' || req.headers['sec-websocket-version']!=='13' || !/^[a-zA-Z0-9+/]{22}==$/.test(req.headers['sec-websocket-key']||'')) {socket.destroy();return;}
  const key=String(req.headers['sec-websocket-key']);
  const accept=createHash('sha1').update(key+'258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64');
  socket.write('HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: '+accept+'\r\n\r\n');
  socket.setTimeout(10000,()=>socket.destroy());
  socket.on('data',bytes=>{
    // Only a single, masked, short text frame is accepted by this fixture.
    if(bytes.length<6 || bytes[0]!==0x81 || (bytes[1]&0x80)===0 || (bytes[1]&0x7f)>125) {socket.destroy();return;}
    const size=bytes[1]&0x7f;
    if(bytes.length!==6+size) {socket.destroy();return;}
    const payload=Buffer.alloc(size);
    for(let i=0;i<size;i++) payload[i]=bytes[6+i]^bytes[2+i%4];
    if(payload.toString()!=='ping') {socket.destroy();return;}
    socket.write(Buffer.concat([Buffer.from([0x81,4]),Buffer.from('pong')]));
  });
});
server.headersTimeout=5000;server.requestTimeout=10000;server.maxHeadersCount=48;
server.listen(port,'0.0.0.0');
process.once('SIGTERM',()=>server.close());
process.once('SIGINT',()=>server.close());
