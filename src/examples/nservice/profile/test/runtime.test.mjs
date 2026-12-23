import {test} from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import {join} from 'node:path';

function listen(server) {
  return new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve(server.address().port));
  });
}

test('NDK-generated service starts the real nelvi.service/1 listener and calls the Core bridge', {timeout: 10000}, async () => {
  const requests = [];
  const core = http.createServer(async (req, res) => {
    assert.equal(req.url, '/_nelvi/internal/services/host-call');
    assert.equal(req.headers.authorization, 'Bearer sample-token');
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const {method, params} = JSON.parse(Buffer.concat(chunks).toString());
    requests.push(method);
    let result;
    if (method === 'config.get') result = {values:{label:'Test Organization'}};
    else if (method === 'data.get') result = {found:false};
    else if (method === 'data.set') { assert.deepEqual(params, {key:'describeCount',value:1}); result = {revision:1}; }
    else throw new Error(`unexpected host method ${method}`);
    res.writeHead(200, {'Content-Type':'application/json'}).end(JSON.stringify({ok:true,result}));
  });
  const port = await listen(core);
  const api = http.createServer();
  const apiPort = await listen(api);
  await new Promise(resolve=>api.close(resolve));
  const child = spawn(process.execPath, ['main.mjs'], {
    cwd: join(import.meta.dirname, '..'),
    env:{...process.env, NELVI_CORE_URL:`http://127.0.0.1:${port}/_nelvi/internal/services/host-call`, NELVI_SERVICE_TOKEN:'sample-token', NELVI_SERVICE_API_PORT:String(apiPort)},
    stdio:'ignore',
  });
  try {
    let response;
    for (let attempt = 0; attempt < 60; attempt++) {
      try {
        response = await fetch(`http://127.0.0.1:${apiPort}/v1/invoke`, {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({protocol:'nelvi.service/1',type:'invoke',id:'test-call',method:'describe',params:{}})});
        break;
      } catch {
        if (child.exitCode !== null) throw new Error(`service exited with ${child.exitCode}`);
        await new Promise(resolve=>setTimeout(resolve, 50));
      }
    }
    assert.ok(response, 'service listener never became ready');
    assert.equal(response.status, 200);
    assert.deepEqual(await response.json(), {protocol:'nelvi.service/1',type:'result',id:'test-call',result:{label:'Test Organization',describeCount:1}});
    assert.deepEqual(requests, ['config.get','data.get','data.set']);
  } finally {
    child.kill('SIGTERM');
    if (child.exitCode === null && child.signalCode === null) await once(child, 'exit');
    await new Promise(resolve=>core.close(resolve));
  }
});
