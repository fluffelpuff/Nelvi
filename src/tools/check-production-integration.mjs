// Integration probe for an ALREADY RUNNING production-topology deployment.
// It does not replace the local WebSocket smoke: this tests the public gateway
// that fronts separately deployed Core, file service, Redis, Postgres and S3.
import assert from 'node:assert/strict';
import WebSocket from 'ws';

const base = process.env.NELVI_INTEGRATION_URL;
if (!base) throw new Error('Set NELVI_INTEGRATION_URL to the dedicated test deployment (e.g. http://127.0.0.1:8080)');
const url = new URL(base);
if (!['http:', 'https:'].includes(url.protocol)) throw new Error('Expected HTTP(S) URL');
const wsUrl = new URL('/ws', url);
wsUrl.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
const origin = process.env.NELVI_INTEGRATION_ORIGIN || url.origin;
const timeoutMs = 12000;
const deadline = AbortSignal.timeout(timeoutMs);

async function checkHealth(path) {
  const response = await fetch(new URL(path, url), { signal: deadline });
  assert.equal(response.status, 200, `${path} was not healthy (HTTP ${response.status})`);
  console.log(`OK ${path} through public gateway`);
}

function createSocket() {
  return new Promise((resolve, reject) => {
    const socket = new WebSocket(wsUrl, { origin, handshakeTimeout: timeoutMs });
    const timer = setTimeout(() => { socket.close(); reject(new Error('WebSocket open timeout')); }, timeoutMs);
    socket.addEventListener('open', () => { clearTimeout(timer); resolve(socket); }, { once: true });
    socket.addEventListener('error', () => { clearTimeout(timer); reject(new Error('WebSocket handshake failed')); }, { once: true });
  });
}

async function withSession(test) {
  const socket = await createSocket();
  const queue = [];
  const waiting = new Set();
  socket.addEventListener('message', event => {
    const message = JSON.parse(String(event.data));
    if (message.type === 'heartbeat') {
      socket.send(JSON.stringify({ protocol: 'nelvi/1', type: 'heartbeat.ack', id: message.id, sequence: message.sequence, clientTime: new Date().toISOString() }));
      return;
    }
    for (const waiter of waiting) {
      if (waiter.match(message)) {
        waiting.delete(waiter);
        clearTimeout(waiter.timer);
        waiter.resolve(message);
        return;
      }
    }
    queue.push(message);
  });
  const wait = match => {
    const found = queue.findIndex(match);
    if (found !== -1) return Promise.resolve(queue.splice(found, 1)[0]);
    return new Promise((resolve, reject) => {
      const waiter = { match, resolve, timer: null };
      waiter.timer = setTimeout(() => { waiting.delete(waiter); reject(new Error('Timed out waiting for protocol response')); }, timeoutMs);
      waiting.add(waiter);
    });
  };
  let counter = 0;
  const send = (type, fields) => {
    const id = `production-smoke-${++counter}`;
    socket.send(JSON.stringify({ protocol: 'nelvi/1', type, id, ...fields }));
    return wait(msg => msg.id === id && (msg.type === 'welcome' || msg.type === 'response'));
  };
  try { await test(send); }
  finally {
    for (const waiter of waiting) clearTimeout(waiter.timer);
    socket.close(1000, 'integration probe complete');
  }
}

await checkHealth('/');
for (let round = 0; round < 2; round++) {
  await withSession(async send => {
    const hello = await send('hello', { supported: ['nelvi/1'], client: { name: 'production-integration', version: '1.0.0', kind: 'web' } });
    assert.equal(hello.protocol, 'nelvi/1');
    assert.equal(hello.session?.authenticated, false, 'new connection must be unauthenticated');
    const protocol = await send('request', { method: 'protocol.info', params: {}, timeoutMs });
    assert.equal(protocol.ok, true, 'protocol.info failed');
    assert.equal(protocol.result?.name, 'nelvi/1');
    const setup = await send('request', { method: 'system.setup.status', params: {}, timeoutMs });
    assert.equal(setup.ok, true, 'setup status unavailable');
    assert.equal(typeof setup.result?.required, 'boolean');
    // Public access must not allow a privileged API without authentication.
    const protectedCall = await send('request', { method: 'users.list', params: {}, timeoutMs });
    assert.equal(protectedCall.ok, false, 'unauthenticated users.list was accepted');
  });
  console.log(`OK WebSocket protocol + unauthenticated isolation + reconnect round ${round + 1}`);
}
console.log('NELVI PRODUCTION INTEGRATION PROBE OK');
