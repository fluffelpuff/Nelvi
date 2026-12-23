import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import net from 'node:net';

const PROTOCOL = 'nelvi/1';
const OLD_PASSWORD = 'OldAdminPass123!';
const NEW_PASSWORD = 'RecoveredPass123!';
const temp = mkdtempSync(join(tmpdir(), 'nelvi-admin-recovery-'));
const web = join(temp, 'web');
const data = join(temp, 'data');
const bundles = join(temp, 'bundles');
mkdirSync(web); mkdirSync(data); mkdirSync(bundles);
writeFileSync(join(web, 'index.html'), '<!doctype html><title>NELVI recovery smoke</title>');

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
execFileSync('go', ['build', '-o', binary, './cmd/nelvi'], { cwd: 'backend', stdio: 'inherit' });

let child;
let stderr = '';
const baseEnv = port => ({
  ...process.env,
  NELVI_ADDR: `127.0.0.1:${port}`,
  NELVI_WS_ALLOW_MISSING_ORIGIN: 'true',
  NELVI_STATIC_DIR: web,
  NELVI_DATA_DIR: data,
  NELVI_BUNDLE_DIR: bundles,
  NELVI_DISTRIBUTION_DIR: '../distributions/nelvi',
  NELVI_BOOTSTRAP_USER: 'admin',
  NELVI_BOOTSTRAP_PASSWORD_FILE: ''
});
// The production Core needs the Linux host channel. The smoke server runs the
// same Core handlers and file persistence without it.
const server = join(temp, 'nelvi-smoke-server');
execFileSync('go', ['build', '-o', server, './cmd/nelvi-smoke-server'], { cwd: 'backend', stdio: 'inherit' });
const start = async (port, bootstrapPassword = '') => {
  stderr = '';
  const fileServicePort = await freePort();
  child = spawn(server, [], {
    cwd: 'backend',
    env: { ...baseEnv(port), NELVI_FILE_SERVICE_ADDR: `127.0.0.1:${fileServicePort}`, NELVI_BOOTSTRAP_PASSWORD: bootstrapPassword },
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
  const queue = []; const waiters = [];
  socket.addEventListener('message', event => {
    const message = JSON.parse(String(event.data));
    if (message.type === 'heartbeat') socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'heartbeat.ack', id: message.id, sequence: message.sequence, clientTime: new Date().toISOString() }));
    const index = waiters.findIndex(waiter => waiter.predicate(message));
    if (index >= 0) { const waiter = waiters.splice(index, 1)[0]; clearTimeout(waiter.timer); waiter.resolve(message); return; }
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
const hello = async socket => {
  const next = inbox(socket);
  const id = `hello-${++sequence}`;
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id, supported: [PROTOCOL], client: { name: 'admin-recovery-smoke', version: '0.17.0', kind: 'web' } }));
  await next(message => message.type === 'welcome' && message.id === id);
  return next;
};
const login = async (socket, next, password) => {
  const id = `login-${++sequence}`;
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'request', id, method: 'auth.login', params: { username: 'admin', password }, timeoutMs: 5000 }));
  return next(message => message.type === 'response' && message.id === id);
};

try {
  let port = await freePort();
  await start(port, OLD_PASSWORD);
  let socket = await connect(port);
  let next = await hello(socket);
  let response = await login(socket, next, OLD_PASSWORD);
  if (!response.ok) throw new Error('bootstrap admin could not authenticate before recovery');

  const onlineAttempt = spawnSync(binary, ['admin', 'reset-password', 'admin', '--password-stdin'], {
    cwd: 'backend', env: { ...baseEnv(port), NELVI_BOOTSTRAP_PASSWORD: '' }, input: `${NEW_PASSWORD}\n`, encoding: 'utf8'
  });
  if (onlineAttempt.status === 0 || !String(onlineAttempt.stderr).includes('Nelvi scheint noch zu laufen')) {
    throw new Error(`online recovery was not refused: ${onlineAttempt.stdout} ${onlineAttempt.stderr}`);
  }
  socket.close(1000, 'offline recovery');
  await stop();

  const offlinePort = await freePort();
  const recovery = spawnSync(binary, ['admin', 'reset-password', 'admin', '--password-stdin'], {
    cwd: 'backend', env: { ...baseEnv(offlinePort), NELVI_BOOTSTRAP_PASSWORD: '' }, input: `${NEW_PASSWORD}\n`, encoding: 'utf8'
  });
  if (recovery.status !== 0) throw new Error(`offline recovery failed: ${recovery.stdout} ${recovery.stderr}`);
  if (String(recovery.stdout).includes(NEW_PASSWORD) || String(recovery.stderr).includes(NEW_PASSWORD)) throw new Error('new password leaked in CLI output');
  const state = readFileSync(join(data, 'nelvi-state.json'), 'utf8');
  if (state.includes(OLD_PASSWORD) || state.includes(NEW_PASSWORD)) throw new Error('plaintext password leaked into state');

  port = await freePort();
  await start(port, '');
  socket = await connect(port);
  next = await hello(socket);
  response = await login(socket, next, OLD_PASSWORD);
  if (response.ok !== false) throw new Error('old password still authenticates after recovery');
  response = await login(socket, next, NEW_PASSWORD);
  if (!response.ok || !response.result?.webSessionTicket) throw new Error('new password does not authenticate after recovery');
  socket.close(1000, 'done');
  console.log('OK  offline administrator recovery resets credentials without exposing plaintext');
  console.log('Nelvi ADMIN RECOVERY V1 CHECK OK');
} finally {
  await stop();
  rmSync(temp, { recursive: true, force: true });
}
