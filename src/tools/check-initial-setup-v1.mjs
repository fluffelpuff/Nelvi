import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFileSync, spawn } from 'node:child_process';
import net from 'node:net';

const PROTOCOL = 'nelvi/1';
const PASSWORD = 'OwnerPass123!';
const temp = mkdtempSync(join(tmpdir(), 'nelvi-setup-smoke-'));
const web = join(temp, 'web');
const data = join(temp, 'data');
const bundles = join(temp, 'bundles');
mkdirSync(web); mkdirSync(data); mkdirSync(bundles);
writeFileSync(join(web, 'index.html'), '<!doctype html><title>NELVI setup smoke</title>');

const freePort = () => new Promise((resolve, reject) => {
  const server = net.createServer();
  server.once('error', reject);
  server.listen(0, '127.0.0.1', () => {
    const address = server.address();
    const port = typeof address === 'object' && address ? address.port : 0;
    server.close(() => resolve(port));
  });
});
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const binary = join(temp, 'nelvi');
// The production Core needs the Linux host channel. The smoke server runs the
// same Core handlers and file persistence without it.
execFileSync('go', ['build', '-o', binary, './cmd/nelvi-smoke-server'], { cwd: 'backend', stdio: 'inherit' });

let child;
let stderr = '';
const start = async port => {
  stderr = '';
  const fileServicePort = await freePort();
  child = spawn(binary, [], {
    cwd: 'backend',
    env: {
      ...process.env,
      NELVI_ADDR: `127.0.0.1:${port}`,
      NELVI_FILE_SERVICE_ADDR: `127.0.0.1:${fileServicePort}`,
      NELVI_WS_ALLOW_MISSING_ORIGIN: 'true',
      NELVI_STATIC_DIR: web,
      NELVI_DATA_DIR: data,
      NELVI_BUNDLE_DIR: bundles,
      NELVI_DISTRIBUTION_DIR: '../distributions/nelvi',
      NELVI_BOOTSTRAP_USER: '',
      NELVI_BOOTSTRAP_PASSWORD: '',
      NELVI_BOOTSTRAP_PASSWORD_FILE: ''
    },
    stdio: ['ignore', 'pipe', 'pipe']
  });
  child.stderr.on('data', chunk => { stderr += String(chunk); });
};
const stop = async () => {
  if (!child || child.exitCode !== null) return;
  child.kill('SIGTERM');
  await Promise.race([new Promise(resolve => child.once('exit', resolve)), sleep(3000)]);
  if (child.exitCode === null) child.kill('SIGKILL');
};
const connect = async port => {
  for (let attempt = 0; attempt < 60; attempt += 1) {
    try {
      return await new Promise((resolve, reject) => {
        const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`);
        const timer = setTimeout(() => { try { ws.close(); } catch {} reject(new Error('timeout')); }, 300);
        ws.addEventListener('open', () => { clearTimeout(timer); resolve(ws); }, { once: true });
        ws.addEventListener('error', () => { clearTimeout(timer); reject(new Error('connect')); }, { once: true });
      });
    } catch { await sleep(100); }
  }
  throw new Error(`Nelvi did not start. ${stderr}`);
};
const inbox = socket => {
  const queue = [];
  const waiters = [];
  socket.addEventListener('message', event => {
    const message = JSON.parse(String(event.data));
    if (message.type === 'heartbeat') socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'heartbeat.ack', id: message.id, sequence: message.sequence, clientTime: new Date().toISOString() }));
    const index = waiters.findIndex(waiter => waiter.predicate(message));
    if (index >= 0) {
      const waiter = waiters.splice(index, 1)[0]; clearTimeout(waiter.timer); waiter.resolve(message); return;
    }
    queue.push(message);
  });
  return predicate => {
    const index = queue.findIndex(predicate);
    if (index >= 0) return Promise.resolve(queue.splice(index, 1)[0]);
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('message timeout')), 5000);
      waiters.push({ predicate, resolve, timer });
    });
  };
};
let sequence = 0;
const request = (socket, method, params = {}) => {
  const id = `setup-${++sequence}`;
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'request', id, method, params, timeoutMs: 5000 }));
  return id;
};
const hello = async socket => {
  const next = inbox(socket);
  const id = `hello-${++sequence}`;
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id, supported: [PROTOCOL], client: { name: 'setup-smoke', version: '0.17.0', kind: 'web' } }));
  const welcome = await next(message => message.type === 'welcome' && message.id === id);
  if (welcome.session?.authenticated !== false) throw new Error('fresh setup connection unexpectedly authenticated');
  return next;
};

try {
  let port = await freePort();
  await start(port);
  let socket = await connect(port);
  let next = await hello(socket);

  let id = request(socket, 'system.setup.status');
  let response = await next(message => message.type === 'response' && message.id === id);
  if (!response.ok || response.result?.required !== true) throw new Error('fresh installation did not require setup');

  id = request(socket, 'auth.login', { username: 'admin', password: PASSWORD });
  response = await next(message => message.type === 'response' && message.id === id);
  if (response.ok !== false || response.error?.code !== 'SETUP_REQUIRED') throw new Error('login was not blocked before initial setup');

  id = request(socket, 'system.setup.complete', { username: 'owner', displayName: 'Owner', password: PASSWORD });
  response = await next(message => message.type === 'response' && message.id === id);
  if (!response.ok || !response.result?.webSessionTicket || response.result?.user?.role !== 'admin' || response.result?.user?.username !== 'owner') throw new Error(`initial setup failed: ${JSON.stringify(response)}`);

  id = request(socket, 'system.setup.status');
  response = await next(message => message.type === 'response' && message.id === id);
  if (!response.ok || response.result?.required !== false) throw new Error('setup remained required after completion');

  id = request(socket, 'system.setup.complete', { username: 'second', displayName: 'Second', password: 'SecondPass123!' });
  response = await next(message => message.type === 'response' && message.id === id);
  if (response.ok !== false || response.error?.code !== 'SETUP_ALREADY_COMPLETE') throw new Error('second initial setup was not rejected');

  socket.close(1000, 'restart test');
  await stop();
  const state = readFileSync(join(data, 'nelvi-state.json'), 'utf8');
  if (state.includes(PASSWORD)) throw new Error('initial administrator plaintext password leaked into state');
  if (stderr.includes(PASSWORD) || /password=.*\S/i.test(stderr)) throw new Error('initial administrator password leaked into logs');

  port = await freePort();
  await start(port);
  socket = await connect(port);
  next = await hello(socket);
  id = request(socket, 'system.setup.status');
  response = await next(message => message.type === 'response' && message.id === id);
  if (!response.ok || response.result?.required !== false) throw new Error('completed setup was not durable');
  id = request(socket, 'auth.login', { username: 'owner', password: PASSWORD });
  response = await next(message => message.type === 'response' && message.id === id);
  if (!response.ok || !response.result?.webSessionTicket) throw new Error('setup administrator could not log in after restart');
  socket.close(1000, 'done');
  console.log('OK  first-start setup creates the administrator without generated/logged credentials');
  console.log('Nelvi INITIAL SETUP V1 CHECK OK');
} finally {
  await stop();
  rmSync(temp, { recursive: true, force: true });
}
