import {test} from 'node:test';
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import {createServer} from 'node:net';

const delay=(ms)=>new Promise(resolve=>setTimeout(resolve,ms));
async function freePort(){const srv=createServer();await new Promise(resolve=>srv.listen(0,'127.0.0.1',resolve));const port=srv.address().port;await new Promise(resolve=>srv.close(resolve));return port;}
test('real smoke fixture serves NService RPC, HTML and relative assets without privileged endpoints', {timeout:12000},async()=>{
  const port=await freePort();
  const child=spawn(process.execPath,['main.mjs'],{cwd:new URL('..',import.meta.url),env:{...process.env,NELVI_SERVICE_API_PORT:String(port)},stdio:'ignore'});
  try{
    let page;
    for(let i=0;i<70;i++){try{page=await fetch(`http://127.0.0.1:${port}/ui/`);break;}catch{if(child.exitCode!==null)throw Error('fixture failed to start');await delay(50);}}
    assert.ok(page);assert.equal(page.status,200);assert.match(await page.text(),/System-Surface-Smoke/);
    const asset=await fetch(`http://127.0.0.1:${port}/ui/smoke.js`);
    assert.equal(asset.status,200);assert.match(await asset.text(),/nelvi.system-surface\/v1/);
    const rpc=await fetch(`http://127.0.0.1:${port}/v1/invoke`,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({protocol:'nelvi.service/1',type:'invoke',id:'smoke-1',method:'ping'})});
    assert.deepEqual(await rpc.json(),{protocol:'nelvi.service/1',type:'result',id:'smoke-1',result:{ok:true}});
    assert.equal((await fetch(`http://127.0.0.1:${port}/private`)).status,404);
    assert.equal((await fetch(`http://127.0.0.1:${port}/ui/redirect`,{redirect:'manual'})).status,302);
  }finally{child.kill('SIGTERM');if(child.exitCode===null&&child.signalCode===null)await once(child,'exit');}
});
