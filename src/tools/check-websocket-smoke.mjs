import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { request as httpRequest } from 'node:http';
import { execFileSync, spawn, spawnSync } from 'node:child_process';
import net from 'node:net';
import { createServer as createHTTPServer } from 'node:http';
import { createHash } from 'node:crypto';

const SECRETS_MASTER_KEY = Buffer.alloc(32, 0x2a).toString('base64');

const PROTOCOL = 'nelvi/1';
const RELEASE_VERSION = readFileSync('../VERSION', 'utf8').trim();
const temp = mkdtempSync(join(tmpdir(), 'nelvi-protocol-smoke-'));
const web = join(temp, 'web');
const data = join(temp, 'data');
const bundles = join(temp, 'bundles');
mkdirSync(web); mkdirSync(data); mkdirSync(bundles);
writeFileSync(join(web, 'index.html'), '<!doctype html><title>NELVI protocol smoke</title>');

const port = await new Promise((resolve, reject) => {
  const server = net.createServer();
  server.once('error', reject);
  server.listen(0, '127.0.0.1', () => {
    const address = server.address();
    const value = typeof address === 'object' && address ? address.port : 0;
    server.close(() => resolve(value));
  });
});

const fileServicePort = await new Promise((resolve, reject) => {
  const server = net.createServer();
  server.once('error', reject);
  server.listen(0, '127.0.0.1', () => {
    const address = server.address();
    const value = typeof address === 'object' && address ? address.port : 0;
    server.close(() => resolve(value));
  });
});

const upstream = createHTTPServer((req, res) => {
  const authorization = String(req.headers.authorization || '');
  res.setHeader('Content-Type', 'application/json');
  res.setHeader('X-Echo-Authorization', authorization);
  res.end(JSON.stringify({ authorization, path: req.url || '/' }));
});
const upstreamPort = await new Promise((resolve, reject) => {
  upstream.once('error', reject);
  upstream.listen(0, '127.0.0.1', () => {
    const address = upstream.address();
    resolve(typeof address === 'object' && address ? address.port : 0);
  });
});

const binary = join(temp, 'nelvi');
execFileSync('go', ['build', '-o', binary, './cmd/nelvi-smoke-server'], { cwd: 'backend', stdio: 'inherit' });
const child = spawn(binary, [], {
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
    NELVI_BOOTSTRAP_USER: 'admin',
    NELVI_BOOTSTRAP_PASSWORD: 'SmokePass123!',
    NELVI_SECRETS_MASTER_KEY: SECRETS_MASTER_KEY,
    NELVI_NETWORK_ALLOWED_HOSTS: `127.0.0.1:${upstreamPort}`,
    NELVI_NETWORK_ALLOW_PRIVATE_HOSTS: '127.0.0.1',
    NELVI_NETWORK_ALLOW_HTTP: 'true',
    NELVI_WS_HEARTBEAT_INTERVAL: '300ms',
    NELVI_WS_HEARTBEAT_TIMEOUT: '1200ms',
    NELVI_RUNTIME_EVENT_INTERVAL: '350ms'
  },
  stdio: ['ignore', 'pipe', 'pipe']
});
let stderr = '';
child.stderr.on('data', chunk => { stderr += String(chunk); });

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const connect = async (origin = '') => {
  for (let attempt = 0; attempt < 60; attempt += 1) {
    try {
      return await new Promise((resolve, reject) => {
        const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, origin ? { headers: { Origin: origin } } : undefined);
        const timer = setTimeout(() => { try { ws.close(); } catch {} reject(new Error('timeout')); }, 300);
        ws.addEventListener('open', () => { clearTimeout(timer); resolve(ws); }, { once: true });
        ws.addEventListener('error', () => { clearTimeout(timer); reject(new Error('connect')); }, { once: true });
      });
    } catch { await sleep(100); }
  }
  throw new Error(`Go backend did not open WebSocket. ${stderr}`);
};

const createInbox = socket => {
  const queue = [];
  const waiters = [];
  socket.addEventListener('message', event => {
    const payload = JSON.parse(String(event.data));
    if (payload.type === 'heartbeat') {
      socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'heartbeat.ack', id: payload.id, sequence: payload.sequence, clientTime: new Date().toISOString() }));
    }
    for (let i = 0; i < waiters.length; i += 1) {
      if (waiters[i].predicate(payload)) {
        const waiter = waiters.splice(i, 1)[0];
        clearTimeout(waiter.timer);
        waiter.resolve(payload);
        return;
      }
    }
    queue.push(payload);
  });
  return predicate => {
    const index = queue.findIndex(predicate);
    if (index >= 0) return Promise.resolve(queue.splice(index, 1)[0]);
    const timeout = new Error(`message timeout: ${predicate}`);
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        const index = waiters.findIndex(item => item.resolve === resolve);
        if (index >= 0) waiters.splice(index, 1);
        reject(timeout);
      }, 5000);
      waiters.push({ predicate, resolve, reject, timer });
    });
  };
};

let sequence = 0;
const id = prefix => `${prefix}-${++sequence}`;
const sendRequest = (socket, method, params = {}, requestId = id('req'), timeoutMs = 5000, idempotencyKey = '') => {
  const message = { protocol: PROTOCOL, type: 'request', id: requestId, method, params, timeoutMs };
  if (idempotencyKey) message.idempotencyKey = idempotencyKey;
  socket.send(JSON.stringify(message));
  return requestId;
};
const sendAppRequest = (socket, method, params = {}, requestId = id('app-req')) => {
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'request', id: requestId, method, params, timeoutMs: 5000, context: { appId: 'nelvi.files', windowId: 'smoke-window' } }));
  return requestId;
};

const uploadFileThroughDataPlane = async (socket, next, filename, bytes) => {
  const sha256 = createHash('sha256').update(bytes).digest('hex');
  const ticketId = sendRequest(socket, 'files.upload.create', { scope: 'temp', path: `/${filename}`, size: bytes.length, sha256, overwrite: true });
  const ticket = await next(message => message.type === 'response' && message.id === ticketId);
  if (!ticket.ok || !ticket.result?.transferToken || !ticket.result?.uploadUrl) throw new Error(`file upload ticket failed: ${JSON.stringify(ticket)}`);
  // Upload tickets are bound to the Workspace host. The public proxy keeps that
  // Host while routing to the file service, which fetch() cannot reproduce.
  const { status, text } = await new Promise((resolve, reject) => {
    const request = httpRequest({
      host: '127.0.0.1', port: fileServicePort, path: ticket.result.uploadUrl, method: 'PUT',
      headers: { Host: `127.0.0.1:${port}`, Authorization: `NelviFile ${ticket.result.transferToken}`, 'Content-Type': 'application/octet-stream', 'Content-Length': bytes.length }
    }, response => {
      const chunks = [];
      response.on('data', chunk => chunks.push(chunk));
      response.on('error', reject);
      response.on('end', () => resolve({ status: response.statusCode, text: Buffer.concat(chunks).toString('utf8') }));
    });
    request.on('error', reject);
    request.end(bytes);
  });
  if (status < 200 || status > 299) throw new Error(`file data-plane upload failed (${status}): ${text}`);
  const file = JSON.parse(text);
  if (!file?.id || file.sha256 !== sha256) throw new Error('file data-plane upload returned invalid metadata');
  return file;
};

const prepareBundleFromFileService = async (socket, next, filename, bytes) => {
  const file = await uploadFileThroughDataPlane(socket, next, filename, bytes);
  const prepareId = sendRequest(socket, 'bundles.prepare', { fileId: file.id }, undefined, 15000);
  const prepared = await next(message => message.type === 'response' && message.id === prepareId);
  if (!prepared.ok || prepared.result?.dryRun !== 'passed') throw new Error(`bundle prepare failed: ${JSON.stringify(prepared)}`);
  return prepared;
};

let socket;
let desktopSocket;
try {
  const incompatible = await connect();
  const incompatibleNext = createInbox(incompatible);
  incompatible.send(JSON.stringify({ protocol: 'nelvi/9', type: 'hello', id: 'bad-hello', supported: ['nelvi/9'], client: { name: 'smoke', version: '9.0.0' } }));
  const negotiationError = await incompatibleNext(message => message.type === 'protocol.error');
  if (negotiationError.fatal !== true || negotiationError.error?.code !== 'UNSUPPORTED_PROTOCOL') throw new Error('unsupported protocol was not rejected');
  await sleep(50);

  socket = await connect();
  let next = createInbox(socket);

  const helloId = id('hello');
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id: helloId, supported: [PROTOCOL], client: { name: 'smoke', version: '1.0.0', kind: 'service', platform: 'node' } }));
  const welcome = await next(message => message.type === 'welcome' && message.id === helloId);
  if (welcome.protocol !== PROTOCOL || welcome.version !== '1.0.0') throw new Error('protocol negotiation failed');
  if (!welcome.capabilities?.requests || !welcome.capabilities?.streams || !welcome.capabilities?.progress || !welcome.capabilities?.cancel || !welcome.capabilities?.eventReplay) throw new Error('protocol capabilities incomplete');
  if (welcome.session?.authenticated !== false) throw new Error('fresh connection unexpectedly authenticated');

  const infoId = sendRequest(socket, 'protocol.info');
  const info = await next(message => message.type === 'response' && message.id === infoId);
  if (!info.ok || info.result?.name !== PROTOCOL) throw new Error('protocol.info failed');

  const loginId = sendRequest(socket, 'auth.login', { username: 'admin', password: 'SmokePass123!' });
  const login = await next(message => message.type === 'response' && message.id === loginId);
  if (!login.ok || !login.result?.token || login.result.user?.role !== 'admin') throw new Error('login contract failed');
  if (login.context?.auth?.authenticated !== true || !login.context.auth.sessionId) throw new Error('server auth/session context missing');
  const token = login.result.token;

  // 0.18 Core contract: one method registry feeds API introspection.
  const apiDescribeId = sendRequest(socket, 'system.api.describe');
  const apiDescribe = await next(message => message.type === 'response' && message.id === apiDescribeId);
  if (!apiDescribe.ok || apiDescribe.result?.version !== '1' || !apiDescribe.result?.methods?.some(item => item.name === 'bundles.prepare') || !apiDescribe.result?.methods?.some(item => item.name === 'settings.get')) throw new Error('0.18 API introspection contract failed');

  const scopedSettingUpdateId = sendRequest(socket, 'settings.update', { scope: 'user', namespace: 'smoke', key: 'contract', value: { enabled: true } });
  const scopedSettingUpdate = await next(message => message.type === 'response' && message.id === scopedSettingUpdateId);
  if (!scopedSettingUpdate.ok || scopedSettingUpdate.result?.scope !== 'user' || scopedSettingUpdate.result?.revision !== 1) throw new Error('scoped settings update failed');
  const scopedSettingGetId = sendRequest(socket, 'settings.get', { scope: 'user', namespace: 'smoke', key: 'contract' });
  const scopedSettingGet = await next(message => message.type === 'response' && message.id === scopedSettingGetId);
  if (!scopedSettingGet.ok || scopedSettingGet.result?.value?.enabled !== true) throw new Error('scoped settings read failed');

  // Secrets Service v1: plaintext may enter create/rotate, but never comes back
  // through RPC metadata and never appears in the durable JSON state.
  const secretStatusId = sendRequest(socket, 'secrets.status');
  const secretStatus = await next(message => message.type === 'response' && message.id === secretStatusId);
  if (!secretStatus.ok || secretStatus.result?.locked !== false || secretStatus.result?.provider !== 'aes-256-gcm-v1') throw new Error('Secrets Service did not unlock with smoke master key');

  const secretValue = 'SmokeSecretValue-123!';
  const secretCreateId = sendRequest(socket, 'secrets.create', { name: 'smoke-api-key', description: 'smoke', scope: 'organization', value: secretValue });
  const secretCreate = await next(message => message.type === 'response' && message.id === secretCreateId);
  if (!secretCreate.ok || !secretCreate.result?.reference?.startsWith('secret://sec-') || secretCreate.result?.revision !== 1) throw new Error(`secret creation failed: ${JSON.stringify(secretCreate)}`);
  if ('value' in secretCreate.result || 'ciphertext' in secretCreate.result || JSON.stringify(secretCreate.result).includes(secretValue)) throw new Error('secret create response leaked plaintext/ciphertext');
  const secretId = secretCreate.result.id;

  const secretListId = sendRequest(socket, 'secrets.list');
  const secretList = await next(message => message.type === 'response' && message.id === secretListId);
  const listedSecret = secretList.result?.items?.find(item => item.id === secretId);
  if (!secretList.ok || !listedSecret || 'value' in listedSecret || 'ciphertext' in listedSecret) throw new Error('secret list leaked secret material');
  const persistedSecretState = readFileSync(join(data, 'nelvi-state.json'), 'utf8');
  if (persistedSecretState.includes(secretValue)) throw new Error('plaintext secret leaked into nelvi-state.json');

  const rotatedValue = 'SmokeSecretValue-Rotated-456!';
  const secretRotateId = sendRequest(socket, 'secrets.rotate', { id: secretId, value: rotatedValue });
  const secretRotate = await next(message => message.type === 'response' && message.id === secretRotateId);
  if (!secretRotate.ok || secretRotate.result?.revision !== 2 || JSON.stringify(secretRotate.result).includes(rotatedValue)) throw new Error('secret rotation contract failed or leaked plaintext');

  const secretAuditId = sendRequest(socket, 'secrets.audit.list', { limit: 20 });
  const secretAudit = await next(message => message.type === 'response' && message.id === secretAuditId);
  const secretAuditText = JSON.stringify(secretAudit.result);
  if (!secretAudit.ok || !secretAudit.result?.items?.some(item => item.secretId === secretId && item.action === 'create') || !secretAudit.result?.items?.some(item => item.secretId === secretId && item.action === 'rotate')) throw new Error('secret audit contract failed');
  if (secretAuditText.includes(secretValue) || secretAuditText.includes(rotatedValue)) throw new Error('secret audit leaked plaintext');

  const networkStatusId = sendRequest(socket, 'network.status');
  const networkStatus = await next(message => message.type === 'response' && message.id === networkStatusId);
  if (!networkStatus.ok || networkStatus.result?.gateway?.version !== '1' || !networkStatus.result?.systemPolicy?.targets?.some(target => target.host === '127.0.0.1' && target.ports?.includes(upstreamPort))) throw new Error('Network Gateway status/policy contract failed');

  const networkRequestId = sendRequest(socket, 'network.request', {
    method: 'GET',
    url: `http://127.0.0.1:${upstreamPort}/echo?audit_should_omit=this`,
    secretHeaders: [{ name: 'Authorization', secret: secretCreate.result.reference, prefix: 'Bearer ' }]
  });
  const networkResponse = await next(message => message.type === 'response' && message.id === networkRequestId);
  if (!networkResponse.ok || networkResponse.result?.status !== 200) throw new Error(`Network Gateway request failed: ${JSON.stringify(networkResponse)}`);
  const networkBody = Buffer.from(networkResponse.result.bodyBase64 || '', 'base64').toString('utf8');
  if (networkBody.includes(rotatedValue) || JSON.stringify(networkResponse.result.headers || {}).includes(rotatedValue)) throw new Error('Network Gateway reflected an injected Secret to the client');
  if (!networkBody.includes('[REDACTED]')) throw new Error('Network Gateway did not redact exact Secret reflection');

  const networkAuditId = sendRequest(socket, 'network.audit.list', { limit: 20 });
  const networkAudit = await next(message => message.type === 'response' && message.id === networkAuditId);
  const networkAuditText = JSON.stringify(networkAudit.result || {});
  if (!networkAudit.ok || !networkAudit.result?.items?.some(item => item.requestId === networkRequestId && item.host === '127.0.0.1' && item.path === '/echo' && item.statusCode === 200)) throw new Error('Network Gateway audit contract failed');
  if (networkAuditText.includes('audit_should_omit') || networkAuditText.includes(rotatedValue)) throw new Error('Network audit stored query string or Secret material');

  const secretDeleteId = sendRequest(socket, 'secrets.delete', { id: secretId });
  const secretDelete = await next(message => message.type === 'response' && message.id === secretDeleteId);
  if (!secretDelete.ok || secretDelete.result?.deleted !== true) throw new Error('secret delete failed');

  // Desktop-ready authentication: same IAM session model, but explicit client/device metadata.
  // Only the native shell origin may select the desktop client kind.
  desktopSocket = await connect('nelvi://app');
  const desktopNext = createInbox(desktopSocket);
  const desktopHello = id('hello-desktop');
  desktopSocket.send(JSON.stringify({
    protocol: PROTOCOL, type: 'hello', id: desktopHello, supported: [PROTOCOL],
    client: { name: 'nelvi-desktop-smoke', version: RELEASE_VERSION, kind: 'desktop', platform: 'smoke-native', installationId: 'desktop-smoke-installation-01' }
  }));
  await desktopNext(message => message.type === 'welcome' && message.id === desktopHello);
  const desktopLoginId = sendRequest(desktopSocket, 'auth.login', { username: 'admin', password: 'SmokePass123!' });
  const desktopLogin = await desktopNext(message => message.type === 'response' && message.id === desktopLoginId);
  if (!desktopLogin.ok || desktopLogin.result?.session?.clientKind !== 'desktop' || desktopLogin.result?.session?.installationId !== 'desktop-smoke-installation-01') throw new Error('desktop login/session metadata contract failed');
  const desktopSessionsId = sendRequest(socket, 'sessions.list', { all: true });
  const desktopSessions = await next(message => message.type === 'response' && message.id === desktopSessionsId);
  const desktopSession = desktopSessions.result?.items?.find(item => item.installationId === 'desktop-smoke-installation-01');
  if (!desktopSessions.ok || !desktopSession?.id || desktopSession.clientKind !== 'desktop' || desktopSession.clientPlatform !== 'smoke-native') throw new Error('desktop session is not identifiable in session administration');
  const desktopRevokeId = sendRequest(socket, 'sessions.revoke', { id: desktopSession.id });
  const desktopRevoke = await next(message => message.type === 'response' && message.id === desktopRevokeId);
  if (!desktopRevoke.ok || desktopRevoke.result?.revoked !== true) throw new Error('desktop session revoke failed');
  const revokedDesktopRequestId = sendRequest(desktopSocket, 'system.info');
  const revokedDesktopRequest = await desktopNext(message => message.type === 'response' && message.id === revokedDesktopRequestId);
  if (revokedDesktopRequest.ok !== false || revokedDesktopRequest.error?.code !== 'AUTH_REQUIRED') throw new Error('revoked desktop session retained authorization');
  desktopSocket.close(1000, 'desktop session test complete');
  desktopSocket = undefined;

  // IAM Runtime v1: keep authorization on the existing registry/group model, but add
  // service principals, one-time API tokens and durable sessions.
  const iamDecisionId = sendRequest(socket, 'permissions.check', { permissions: ['nelvi.serviceAccounts.manage', 'nelvi.tokens.manage', 'nelvi.sessions.manage'] });
  const iamDecision = await next(message => message.type === 'response' && message.id === iamDecisionId);
  if (!iamDecision.ok || iamDecision.result?.decisions?.length !== 3 || iamDecision.result.decisions.some(item => !item.registered || !item.allowed)) throw new Error('IAM permission decision contract failed');
  if (!iamDecision.result.decisions.every(item => item.sources?.some(source => source.kind === 'technical-role'))) throw new Error('IAM decision grant source missing');

  const serviceCreateId = sendRequest(socket, 'service-accounts.create', { username: 'smoke-bot', displayName: 'Smoke Bot', groupIds: [] });
  const serviceCreate = await next(message => message.type === 'response' && message.id === serviceCreateId);
  if (!serviceCreate.ok || serviceCreate.result?.kind !== 'service' || serviceCreate.result?.role !== 'user') throw new Error(`service account creation failed: ${JSON.stringify(serviceCreate)}`);
  const serviceAccount = serviceCreate.result;

  const apiTokenCreateId = sendRequest(socket, 'tokens.create', { userId: serviceAccount.id, name: 'smoke-token', expiresInSeconds: 3600 });
  const apiTokenCreate = await next(message => message.type === 'response' && message.id === apiTokenCreateId);
  if (!apiTokenCreate.ok || !apiTokenCreate.result?.token?.startsWith('nvt1.') || apiTokenCreate.result?.displayOnce !== true || !apiTokenCreate.result?.metadata?.id) throw new Error('API token creation contract failed');
  const apiToken = apiTokenCreate.result.token;
  const apiTokenMetadata = apiTokenCreate.result.metadata;

  const tokenListId = sendRequest(socket, 'tokens.list', { userId: serviceAccount.id });
  const tokenList = await next(message => message.type === 'response' && message.id === tokenListId);
  if (!tokenList.ok || tokenList.result?.items?.length !== 1 || tokenList.result.items[0]?.id !== apiTokenMetadata.id || 'token' in tokenList.result.items[0] || 'secretHash' in tokenList.result.items[0]) throw new Error('API token metadata leaked a secret or list contract failed');

  const serviceSocket = await connect();
  const serviceNext = createInbox(serviceSocket);
  const serviceHello = id('hello-service');
  serviceSocket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id: serviceHello, supported: [PROTOCOL], client: { name: 'service-smoke', version: '1.0.0', kind: 'service' } }));
  await serviceNext(message => message.type === 'welcome' && message.id === serviceHello);
  const serviceAuthId = sendRequest(serviceSocket, 'auth.token', { token: apiToken });
  const serviceAuth = await serviceNext(message => message.type === 'response' && message.id === serviceAuthId);
  if (!serviceAuth.ok || serviceAuth.result?.user?.kind !== 'service' || !serviceAuth.result?.session?.id || !serviceAuth.result?.token?.startsWith('nvs1.')) throw new Error('service API-token authentication failed');

  const servicePermissionId = sendRequest(serviceSocket, 'permissions.check', { permissions: ['nelvi.system.read', 'nelvi.tokens.manage'] });
  const servicePermission = await serviceNext(message => message.type === 'response' && message.id === servicePermissionId);
  const systemReadDecision = servicePermission.result?.decisions?.find(item => item.permission === 'nelvi.system.read');
  const tokenManageDecision = servicePermission.result?.decisions?.find(item => item.permission === 'nelvi.tokens.manage');
  if (!servicePermission.ok || !systemReadDecision?.allowed || tokenManageDecision?.allowed !== false) throw new Error('service principal did not inherit only its group permissions');

  const serviceInfoId = sendRequest(serviceSocket, 'system.info');
  const serviceInfo = await serviceNext(message => message.type === 'response' && message.id === serviceInfoId);
  if (!serviceInfo.ok) throw new Error('service principal could not use granted system permission');

  const sessionListId = sendRequest(socket, 'sessions.list', { all: true });
  const sessionList = await next(message => message.type === 'response' && message.id === sessionListId);
  const serviceSession = sessionList.result?.items?.find(item => item.principal?.id === serviceAccount.id);
  if (!sessionList.ok || !serviceSession?.id || serviceSession.current === true) throw new Error('durable service session missing from admin list');

  const tokenRevokeId = sendRequest(socket, 'tokens.revoke', { id: apiTokenMetadata.id });
  const tokenRevoke = await next(message => message.type === 'response' && message.id === tokenRevokeId);
  if (!tokenRevoke.ok || tokenRevoke.result?.revoked !== true) throw new Error('API token revoke failed');

  const rejectedSocket = await connect();
  const rejectedNext = createInbox(rejectedSocket);
  const rejectedHello = id('hello-rejected-token');
  rejectedSocket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id: rejectedHello, supported: [PROTOCOL], client: { name: 'rejected-token-smoke', version: '1.0.0', kind: 'service' } }));
  await rejectedNext(message => message.type === 'welcome' && message.id === rejectedHello);
  const rejectedAuthId = sendRequest(rejectedSocket, 'auth.token', { token: apiToken });
  const rejectedAuth = await rejectedNext(message => message.type === 'response' && message.id === rejectedAuthId);
  if (rejectedAuth.ok !== false || rejectedAuth.error?.code !== 'API_TOKEN_INVALID') throw new Error('revoked API token remained usable');
  rejectedSocket.close(1000, 'revoked token test complete');

  const serviceSessionRevokeId = sendRequest(socket, 'sessions.revoke', { id: serviceSession.id });
  const serviceSessionRevoke = await next(message => message.type === 'response' && message.id === serviceSessionRevokeId);
  if (!serviceSessionRevoke.ok || serviceSessionRevoke.result?.revoked !== true) throw new Error('service session revoke failed');
  const revokedServiceRequestId = sendRequest(serviceSocket, 'system.info');
  const revokedServiceRequest = await serviceNext(message => message.type === 'response' && message.id === revokedServiceRequestId);
  if (revokedServiceRequest.ok !== false || revokedServiceRequest.error?.code !== 'AUTH_REQUIRED') throw new Error('revoked service session retained authorization');
  serviceSocket.close(1000, 'service session test complete');

  const serviceDeleteId = sendRequest(socket, 'service-accounts.delete', { id: serviceAccount.id });
  const serviceDelete = await next(message => message.type === 'response' && message.id === serviceDeleteId);
  if (!serviceDelete.ok || serviceDelete.result?.deleted !== true) throw new Error('service account cleanup failed');

  // Bundle bytes enter through the existing File Service data plane. The
  // installer receives only the resulting virtual File ID and reuses the same
  // secure validation/staging path as before.
  const removedLegacyUploadId = sendRequest(socket, 'bundles.upload.start', { filename: 'legacy.nelvi', size: 1 });
  const removedLegacyUpload = await next(message => message.type === 'response' && message.id === removedLegacyUploadId);
  if (removedLegacyUpload.ok !== false || removedLegacyUpload.error?.code !== 'METHOD_NOT_FOUND') throw new Error('legacy bundle control-plane upload RPC is still exposed');

  const packageBytes = readFileSync('examples/packages/example-notes-1.0.0.nelvi');
  const uploadFinish = await prepareBundleFromFileService(socket, next, 'example-notes-1.0.0.nelvi', packageBytes);
  if (uploadFinish.result?.review?.manifest?.id !== 'example.notes') throw new Error('bundle dry-run returned wrong manifest');
  if (uploadFinish.result.review.signed !== false) throw new Error('unsigned bundle should remain allowed');
  const bundleInstallId = sendRequest(socket, 'bundles.install', { stageId: uploadFinish.result.review.stageId, installationId: 'notes-prod' }, undefined, 15000);
  const bundleInstall = await next(message => message.type === 'response' && message.id === bundleInstallId);
  if (!bundleInstall.ok || bundleInstall.result?.installation?.currentVersion !== '1.0.0' || !bundleInstall.result?.installation?.enabled) throw new Error('bundle installation failed');
  const bundleEvent = await next(message => message.type === 'event' && message.topic === 'nelvi.bundle.installed');
  if (bundleEvent.data?.installation?.id !== 'notes-prod') throw new Error('bundle install event missing');
  const bundleListId = sendRequest(socket, 'bundles.list');
  const bundleList = await next(message => message.type === 'response' && message.id === bundleListId);
  if (!bundleList.ok || bundleList.result?.installations?.[0]?.bundleId !== 'example.notes' || bundleList.result?.upload !== 'file-service') throw new Error('bundle list/file-service contract failed');

  // The worker example needs a PHP interpreter; without one only this part is skipped.
  const phpAvailable = spawnSync('php', ['-v'], { stdio: 'ignore' }).status === 0;
  if (phpAvailable) {
    // Install the PHP example through the same file-to-installer flow and execute
    // its worker-mode command through the persistent Worker Engine.
    const workerPackageBytes = readFileSync('examples/packages/example-phpecho-1.0.0.nelvi');
    const workerFinish = await prepareBundleFromFileService(socket, next, 'example-phpecho-1.0.0.nelvi', workerPackageBytes);
    if (workerFinish.result?.review?.manifest?.id !== 'example.phpecho') throw new Error(`worker example dry-run failed: ${JSON.stringify(workerFinish)}`);
    const workerInstallId = sendRequest(socket, 'bundles.install', { stageId: workerFinish.result.review.stageId, installationId: 'php-worker' }, undefined, 15000);
    const workerInstall = await next(message => message.type === 'response' && message.id === workerInstallId);
    if (!workerInstall.ok) throw new Error(`worker example install failed: ${JSON.stringify(workerInstall)}`);
    await next(message => message.type === 'event' && message.topic === 'nelvi.bundle.installed' && message.data?.installation?.id === 'php-worker');

    const queuedCommandId = sendRequest(socket, 'commands.execute', { command: 'example.phpecho.echoqueued', input: { message: 'Worker hello' } }, undefined, 10000, 'smoke-worker-enqueue-1');
    const queuedCommand = await next(message => message.type === 'response' && message.id === queuedCommandId);
    const queuedJobId = queuedCommand.result?.job?.id;
    if (!queuedCommand.ok || !queuedJobId || queuedCommand.result?.job?.state !== 'queued') throw new Error(`worker command was not queued: ${JSON.stringify(queuedCommand)}`);

    let completedJob;
    for (let attempt = 0; attempt < 80; attempt += 1) {
      const jobGetId = sendRequest(socket, 'jobs.get', { id: queuedJobId });
      const jobGet = await next(message => message.type === 'response' && message.id === jobGetId);
      if (!jobGet.ok) throw new Error(`jobs.get failed: ${JSON.stringify(jobGet)}`);
      if (jobGet.result?.state === 'success') { completedJob = jobGet.result; break; }
      if (['failed','dead','cancelled'].includes(jobGet.result?.state)) throw new Error(`worker job ended unexpectedly: ${JSON.stringify(jobGet.result)}`);
      await sleep(50);
    }
    if (!completedJob || completedJob.result?.message !== 'Worker hello' || completedJob.result?.runtime !== 'php' || completedJob.attempts !== 1) throw new Error(`worker result contract failed: ${JSON.stringify(completedJob)}`);
    const jobsStatusId = sendRequest(socket, 'jobs.status');
    const jobsStatus = await next(message => message.type === 'response' && message.id === jobsStatusId);
    if (!jobsStatus.ok || jobsStatus.result?.engine?.concurrency < 1 || (jobsStatus.result?.counts?.success || 0) < 1) throw new Error('worker status contract failed');
  } else {
    console.log('SKIP  PHP worker execution was not tested: php is not installed');
  }

  const bootstrapId = sendRequest(socket, 'system.bootstrap');
  const progress = await next(message => message.type === 'progress' && message.requestId === bootstrapId);
  if (!progress.progress?.phase) throw new Error('progress contract failed');
  const bootstrap = await next(message => message.type === 'response' && message.id === bootstrapId);
  if (!bootstrap.ok || bootstrap.result?.version !== RELEASE_VERSION || bootstrap.result?.protocol?.name !== PROTOCOL) throw new Error('bootstrap contract failed');
  if (!bootstrap.meta?.traceId || typeof bootstrap.meta.durationMs !== 'number') throw new Error('response metadata missing');

  const registryId = sendRequest(socket, 'registry.snapshot');
  const registryResponse = await next(message => message.type === 'response' && message.id === registryId);
  if (!registryResponse.ok || registryResponse.result?.coreModel !== '1' || registryResponse.result?.bundles?.[0]?.id !== 'example.notes') throw new Error('core registry did not load example bundle');
  if (!registryResponse.result.entities?.some(item => item.definition?.id === 'example.notes.note')) throw new Error('registered notes entity missing');
  if (!registryResponse.result.schemas?.some(item => item.id === 'example.notes.note.data' && item.kind === 'entity-data')) throw new Error('generated entity schema missing from registry snapshot');
  if (!registryResponse.result.schemas?.some(item => item.id === 'example.notes.create.input' && item.kind === 'command-input')) throw new Error('generated command input schema missing');
  if (!registryResponse.result.schemas?.some(item => item.id === 'example.notes.settings' && item.kind === 'settings')) throw new Error('explicit settings schema missing');
  const schemasListId = sendRequest(socket, 'schemas.list');
  const schemasList = await next(message => message.type === 'response' && message.id === schemasListId);
  if (!schemasList.ok || !schemasList.result?.some(item => item.id === 'example.notes.created.payload')) throw new Error('schemas.list failed');
  const schemaGetId = sendRequest(socket, 'schemas.get', { id: 'example.notes.note.data' });
  const schemaGet = await next(message => message.type === 'response' && message.id === schemaGetId);
  if (!schemaGet.ok || schemaGet.result?.summary?.version !== '1.0.0' || schemaGet.result?.document?.['$schema'] !== 'https://json-schema.org/draft/2020-12/schema') throw new Error('schemas.get contract failed');

  const health = await fetch(`http://127.0.0.1:${port}/healthz`);
  const ready = await fetch(`http://127.0.0.1:${port}/readyz`);
  if (!health.ok || !ready.ok || (await ready.json())?.status !== 'ready') throw new Error('container health/readiness endpoints failed');

  const forbiddenAppId = sendAppRequest(socket, 'users.list');
  const forbiddenApp = await next(message => message.type === 'response' && message.id === forbiddenAppId);
  if (forbiddenApp.ok !== false || forbiddenApp.error?.code !== 'APP_PERMISSION_NOT_DECLARED') throw new Error('app context escaped core method allowlist');

  const unknownAppId = id('app-req');
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'request', id: unknownAppId, method: 'health.ping', params: {}, timeoutMs: 5000, context: { appId: 'example.notes.app', windowId: 'smoke-window' } }));
  const unknownApp = await next(message => message.type === 'response' && message.id === unknownAppId);
  if (unknownApp.ok !== false || unknownApp.error?.code !== 'APP_NOT_FOUND') throw new Error('unregistered app context was accepted');

  const nonIdempotentCommandId = sendRequest(socket, 'commands.execute', { command: 'example.notes.create', input: { title: 'Must Not Run', status: 'open' } }, undefined, 5000, 'smoke-command-idempotency');
  const nonIdempotentCommand = await next(message => message.type === 'response' && message.id === nonIdempotentCommandId);
  if (nonIdempotentCommand.ok !== false || nonIdempotentCommand.error?.code !== 'IDEMPOTENCY_NOT_SUPPORTED') throw new Error('non-idempotent command accepted an idempotency key');

  const txKey = 'smoke-command-transaction-1';
  const txParams = { command: 'example.notes.create-idempotent', input: { title: 'Transactional Note', body: 'Created inside the 0.9 command boundary.', status: 'open' } };
  const txId = sendRequest(socket, 'commands.execute', txParams, undefined, 5000, txKey);
  const txResponse = await next(message => message.type === 'response' && message.id === txId);
  if (!txResponse.ok || txResponse.result?.type !== 'example.notes.note' || !txResponse.result?.id) throw new Error('transactional idempotent command failed');
  const txNote = txResponse.result;
  const txCustomEvent = await next(message => message.type === 'event' && message.topic === 'example.notes.created' && message.data?.id === txNote.id);
  if (!txCustomEvent.id || txCustomEvent.data?.id !== txNote.id) throw new Error('transactional custom event was not delivered from outbox');
  const txReplayId = sendRequest(socket, 'commands.execute', txParams, undefined, 5000, txKey);
  const txReplay = await next(message => message.type === 'response' && message.id === txReplayId);
  if (!txReplay.ok || txReplay.result?.id !== txNote.id) throw new Error('idempotent command replay did not return original result');
  const txConflictId = sendRequest(socket, 'commands.execute', { command: 'example.notes.create-idempotent', input: { title: 'Different transaction', status: 'open' } }, undefined, 5000, txKey);
  const txConflict = await next(message => message.type === 'response' && message.id === txConflictId);
  if (txConflict.ok !== false || txConflict.error?.code !== 'IDEMPOTENCY_CONFLICT') throw new Error('command idempotency conflict was not rejected');
  const auditId = sendRequest(socket, 'audit.commands.list', { limit: 100 });
  const audit = await next(message => message.type === 'response' && message.id === auditId);
  const txAudit = audit.result?.items?.filter(item => item.commandId === 'example.notes.create-idempotent' && item.requestId === txId) || [];
  if (!audit.ok || txAudit.length !== 1 || txAudit[0]?.mutations?.length !== 1 || !txAudit[0]?.events?.includes('nelvi.entity.created') || !txAudit[0]?.events?.includes('example.notes.created') || !txAudit[0]?.resultSha256) throw new Error('command transaction audit contract failed');

  const createNoteId = sendRequest(socket, 'commands.execute', { command: 'example.notes.create', input: { title: 'Protocol Note', body: 'Created through the registered command.', status: 'open' } });
  const createNoteResponse = await next(message => message.type === 'response' && message.id === createNoteId);
  if (!createNoteResponse.ok || createNoteResponse.result?.type !== 'example.notes.note' || createNoteResponse.result?.revision !== 1) throw new Error('registered declarative command did not create entity');
  const note = createNoteResponse.result;
  const customEvent = await next(message => message.type === 'event' && message.topic === 'example.notes.created');
  if (customEvent.data?.id !== note.id) throw new Error('registered custom event payload mismatch');

  const queryId = sendRequest(socket, 'entities.query', { type: 'example.notes.note', query: 'Protocol', limit: 20 });
  const queryResponse = await next(message => message.type === 'response' && message.id === queryId);
  if (!queryResponse.ok || queryResponse.result?.total !== 1 || queryResponse.result.items?.[0]?.id !== note.id) throw new Error('schema-driven entity query failed');

  const updateParams = { type: 'example.notes.note', id: note.id, expectedRevision: 1, data: { title: 'Updated Note', body: 'Revision two', status: 'done' } };
  const updateKey = 'smoke-note-update-1';
  const updateId = sendRequest(socket, 'entities.update', updateParams, undefined, 5000, updateKey);
  const updateResponse = await next(message => message.type === 'response' && message.id === updateId);
  if (!updateResponse.ok || updateResponse.result?.revision !== 2) throw new Error('entity optimistic update failed');
  const replayUpdateId = sendRequest(socket, 'entities.update', updateParams, undefined, 5000, updateKey);
  const replayUpdate = await next(message => message.type === 'response' && message.id === replayUpdateId);
  if (!replayUpdate.ok || replayUpdate.result?.id !== note.id || replayUpdate.result?.revision !== 2) throw new Error('idempotent entity update did not replay the original result');
  const conflictingUpdateId = sendRequest(socket, 'entities.update', { ...updateParams, data: { title: 'Different logical request', status: 'done' } }, undefined, 5000, updateKey);
  const conflictingUpdate = await next(message => message.type === 'response' && message.id === conflictingUpdateId);
  if (conflictingUpdate.ok !== false || conflictingUpdate.error?.code !== 'IDEMPOTENCY_CONFLICT') throw new Error('idempotency key reuse with different parameters was not rejected');
  const reliabilityStatusId = sendRequest(socket, 'background.status');
  const reliabilityStatus = await next(message => message.type === 'response' && message.id === reliabilityStatusId);
  // Organization-scoped status intentionally omits global reliability counters.
  // Validate the tenant-safe audit counter and prevent cross-organization metric disclosure.
  if (!reliabilityStatus.ok || reliabilityStatus.result?.organizationId !== 'org-default' ||
      !(reliabilityStatus.result?.commandAuditRecords >= 1) ||
      Object.hasOwn(reliabilityStatus.result, 'outboxPending') ||
      Object.hasOwn(reliabilityStatus.result, 'idempotencyRecords')) {
    throw new Error('organization-scoped reliability status contract is inconsistent: ' + JSON.stringify(reliabilityStatus.result));
  }

  const staleId = sendRequest(socket, 'entities.update', { type: 'example.notes.note', id: note.id, expectedRevision: 1, data: { title: 'Stale', status: 'open' } });
  const staleResponse = await next(message => message.type === 'response' && message.id === staleId);
  if (staleResponse.ok !== false || staleResponse.error?.code !== 'REVISION_CONFLICT') throw new Error('stale entity revision was not rejected');

  const groupId = sendRequest(socket, 'groups.create', { name: 'Notes Readers', description: 'Smoke test group', permissions: ['example.notes.read'] });
  const groupResponse = await next(message => message.type === 'response' && message.id === groupId);
  if (!groupResponse.ok || !groupResponse.result?.id) throw new Error('permission group creation failed');
  const userId = sendRequest(socket, 'users.create', { username: 'reader', displayName: 'Reader', role: 'user', password: 'ReaderPass123!', groupIds: [groupResponse.result.id] });
  const userResponse = await next(message => message.type === 'response' && message.id === userId);
  if (!userResponse.ok || !userResponse.result?.groupIds?.includes(groupResponse.result.id)) throw new Error('user group assignment failed');

  // Delegated management permissions must not turn into technical-admin escalation.
  const delegatedGroupId = sendRequest(socket, 'groups.create', { name: 'Delegated Managers', description: 'Smoke privilege-boundary group', permissions: ['nelvi.users.manage', 'nelvi.groups.manage'] });
  const delegatedGroup = await next(message => message.type === 'response' && message.id === delegatedGroupId);
  if (!delegatedGroup.ok || !delegatedGroup.result?.id) throw new Error('delegated manager group creation failed');
  const delegatedUserId = sendRequest(socket, 'users.create', { username: 'manager', displayName: 'Manager', role: 'user', password: 'ManagerPass123!', groupIds: [delegatedGroup.result.id] });
  const delegatedUser = await next(message => message.type === 'response' && message.id === delegatedUserId);
  if (!delegatedUser.ok) throw new Error('delegated manager user creation failed');

  const reloadId = sendRequest(socket, 'registry.reload');
  const reloadResponse = await next(message => message.type === 'response' && message.id === reloadId);
  if (!reloadResponse.ok || reloadResponse.result?.generation < 2) throw new Error('atomic registry reload failed');

  const streamRequestId = sendRequest(socket, 'background.stream', { intervalMs: 250, samples: 3 });
  const streamResponse = await next(message => message.type === 'response' && message.id === streamRequestId);
  const streamId = streamResponse.result?.streamId;
  if (!streamResponse.ok || !streamId) throw new Error('stream descriptor missing');
  const chunks = [];
  while (chunks.length < 3) chunks.push(await next(message => message.type === 'stream.chunk' && message.streamId === streamId));
  const streamEnd = await next(message => message.type === 'stream.end' && message.streamId === streamId);
  if (streamEnd.summary?.reason !== 'completed') throw new Error('stream end contract failed');

  const openStreamId = sendRequest(socket, 'background.stream', { intervalMs: 250, samples: 0 });
  const openStreamResponse = await next(message => message.type === 'response' && message.id === openStreamId);
  const cancellableStreamId = openStreamResponse.result?.streamId;
  await next(message => message.type === 'stream.chunk' && message.streamId === cancellableStreamId);
  const streamCancelId = id('stream-cancel');
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'stream.cancel', id: streamCancelId, streamId: cancellableStreamId, reason: 'smoke stream cancellation' }));
  const streamCancelAck = await next(message => message.type === 'stream.cancel.ack' && message.id === streamCancelId);
  if (streamCancelAck.accepted !== true) throw new Error('stream cancellation was not accepted');
  const cancelledStreamEnd = await next(message => message.type === 'stream.end' && message.streamId === cancellableStreamId);
  if (cancelledStreamEnd.summary?.reason !== 'cancelled') throw new Error('cancelled stream did not end cleanly');

  const cancelRequestId = sendRequest(socket, 'protocol.wait', { durationMs: 5000 }, id('wait'), 10000);
  await next(message => message.type === 'progress' && message.requestId === cancelRequestId);
  const cancelId = id('cancel');
  socket.send(JSON.stringify({ protocol: PROTOCOL, type: 'cancel', id: cancelId, requestId: cancelRequestId, reason: 'smoke cancellation' }));
  const cancelAck = await next(message => message.type === 'cancel.ack' && message.id === cancelId);
  if (cancelAck.accepted !== true) throw new Error('request cancellation was not accepted');
  const cancelled = await next(message => message.type === 'response' && message.id === cancelRequestId);
  if (cancelled.ok !== false || cancelled.error?.code !== 'CANCELLED') throw new Error('cancelled request did not return structured CANCELLED error');

  const managerSocket = await connect();
  const managerNext = createInbox(managerSocket);
  const managerHello = id('hello-manager');
  managerSocket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id: managerHello, supported: [PROTOCOL], client: { name: 'manager-smoke', version: '1.0.0', kind: 'service' } }));
  await managerNext(message => message.type === 'welcome' && message.id === managerHello);
  const managerLoginId = sendRequest(managerSocket, 'auth.login', { username: 'manager', password: 'ManagerPass123!' });
  const managerLogin = await managerNext(message => message.type === 'response' && message.id === managerLoginId);
  if (!managerLogin.ok) throw new Error('delegated manager login failed');

  const escalateUserId = sendRequest(managerSocket, 'users.create', { username: 'eviladmin', displayName: 'Nope', role: 'admin', password: 'NopePass123!', groupIds: [] });
  const escalateUser = await managerNext(message => message.type === 'response' && message.id === escalateUserId);
  if (escalateUser.ok !== false || escalateUser.error?.code !== 'PRIVILEGE_ESCALATION_DENIED') throw new Error('delegated user manager could create technical admin');

  const escalateGroupId = sendRequest(managerSocket, 'groups.create', { name: 'Escalated', permissions: ['nelvi.registry.reload'] });
  const escalateGroup = await managerNext(message => message.type === 'response' && message.id === escalateGroupId);
  if (escalateGroup.ok !== false || escalateGroup.error?.code !== 'PRIVILEGE_ESCALATION_DENIED') throw new Error('delegated group manager could grant dangerous permission');

  const resetAdminId = sendRequest(managerSocket, 'users.password', { ID: login.result.user.id, Password: 'HijackedPass123!' });
  const resetAdmin = await managerNext(message => message.type === 'response' && message.id === resetAdminId);
  if (resetAdmin.ok !== false || resetAdmin.error?.code !== 'PRIVILEGE_ESCALATION_DENIED') throw new Error('delegated user manager could reset admin password');

  const disableManagerId = sendRequest(socket, 'users.update', { id: delegatedUser.result.id, displayName: 'Manager', role: 'user', enabled: false, groupIds: [delegatedGroup.result.id] });
  const disableManager = await next(message => message.type === 'response' && message.id === disableManagerId);
  if (!disableManager.ok || disableManager.result?.enabled !== false) throw new Error('admin could not disable delegated manager');
  const revokedRequestId = sendRequest(managerSocket, 'users.list');
  const revokedRequest = await managerNext(message => message.type === 'response' && message.id === revokedRequestId);
  if (revokedRequest.ok !== false || revokedRequest.error?.code !== 'AUTH_REQUIRED') throw new Error('disabled account retained authorization on an existing WebSocket');
  managerSocket.close(1000, 'manager privilege test complete');

  // Organization hierarchy: every identity has exactly one home organization.
  // A root identity can enter descendants; an identity homed in a child cannot enter its parent.
  const secondOrgId = sendRequest(socket, 'organizations.create', { name: 'Smoke Research', slug: 'smoke-research' });
  const secondOrg = await next(message => message.type === 'response' && message.id === secondOrgId);
  if (!secondOrg.ok || !secondOrg.result?.id || secondOrg.result.id === 'org-default') throw new Error('second organization creation failed');
  const branchUserId = sendRequest(socket, 'users.create', { username: 'branchreader', displayName: 'Branch Reader', role: 'user', password: 'BranchReaderPass123!', groupIds: [], organizationId: secondOrg.result.id, organizationRole: 'member' });
  const branchUser = await next(message => message.type === 'response' && message.id === branchUserId);
  if (!branchUser.ok || branchUser.result?.homeOrganizationId !== secondOrg.result.id) throw new Error('child organization user creation failed');
  const selectSecondId = sendRequest(socket, 'organizations.select', { id: secondOrg.result.id });
  const selectSecond = await next(message => message.type === 'response' && message.id === selectSecondId);
  if (!selectSecond.ok || selectSecond.result?.organization?.id !== secondOrg.result.id) throw new Error('admin descendant organization switch failed');
  const selectDefaultId = sendRequest(socket, 'organizations.select', { id: 'org-default' });
  const selectDefault = await next(message => message.type === 'response' && message.id === selectDefaultId);
  if (!selectDefault.ok || selectDefault.result?.organization?.id !== 'org-default') throw new Error('admin organization switch back failed');

  const branchSocket = await connect();
  const branchNext = createInbox(branchSocket);
  const branchHello = id('hello-branch-reader');
  branchSocket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id: branchHello, supported: [PROTOCOL], client: { name: 'branch-reader-smoke', version: '1.0.0', kind: 'service' } }));
  await branchNext(message => message.type === 'welcome' && message.id === branchHello);
  const branchLoginId = sendRequest(branchSocket, 'auth.login', { username: 'branchreader', password: 'BranchReaderPass123!' });
  const branchLogin = await branchNext(message => message.type === 'response' && message.id === branchLoginId);
  if (!branchLogin.ok || branchLogin.result?.user?.homeOrganizationId !== secondOrg.result.id || branchLogin.result?.organization?.organizations?.length !== 1) throw new Error('child user did not start inside its home subtree');
  const branchSelectParentId = sendRequest(branchSocket, 'organizations.select', { id: 'org-default' });
  const branchSelectParent = await branchNext(message => message.type === 'response' && message.id === branchSelectParentId);
  if (branchSelectParent.ok !== false || branchSelectParent.error?.code !== 'ORGANIZATION_ACCESS_DENIED') throw new Error('child user could switch to parent organization');
  branchSocket.close(1000, 'branch scope test complete');

  const readerSocket = await connect();
  const readerNext = createInbox(readerSocket);
  const readerHello = id('hello-reader');
  readerSocket.send(JSON.stringify({ protocol: PROTOCOL, type: 'hello', id: readerHello, supported: [PROTOCOL], client: { name: 'reader-smoke', version: '1.0.0', kind: 'service' } }));
  await readerNext(message => message.type === 'welcome' && message.id === readerHello);
  const readerLoginId = sendRequest(readerSocket, 'auth.login', { username: 'reader', password: 'ReaderPass123!' });
  const readerLogin = await readerNext(message => message.type === 'response' && message.id === readerLoginId);
  if (!readerLogin.ok || readerLogin.result?.organization?.selectionRequired !== false || readerLogin.result?.user?.homeOrganizationId !== 'org-default' || readerLogin.result?.organization?.organizations?.length !== 2) throw new Error('root-home organization login hierarchy is incorrect');
  const readerSelectDefaultId = sendRequest(readerSocket, 'organizations.select', { id: 'org-default' });
  const readerSelectDefault = await readerNext(message => message.type === 'response' && message.id === readerSelectDefaultId);
  if (!readerSelectDefault.ok || readerSelectDefault.result?.organization?.id !== 'org-default') throw new Error('reader default organization selection failed');
  const readerPermissionsId = sendRequest(readerSocket, 'permissions.effective');
  const readerPermissions = await readerNext(message => message.type === 'response' && message.id === readerPermissionsId);
  if (!readerPermissions.result?.permissions?.includes('example.notes.read') || readerPermissions.result.permissions.includes('example.notes.write')) throw new Error('effective group permissions incorrect');
  const readerCatalogId = sendRequest(readerSocket, 'apps.catalog');
  const readerCatalog = await readerNext(message => message.type === 'response' && message.id === readerCatalogId);
  if (!readerCatalog.ok || !readerCatalog.result?.apps?.some(item => item.app?.definition?.id === 'nelvi.files')) throw new Error('launchable app catalog unavailable to non-admin user');
  if (readerCatalog.result.apps.some(item => item.entityTypes?.includes('example.notes.note'))) throw new Error('app catalog names an entity type the app has no permission for');
  const readerQueryId = sendRequest(readerSocket, 'entities.query', { type: 'example.notes.note', limit: 10 });
  const readerQuery = await readerNext(message => message.type === 'response' && message.id === readerQueryId);
  if (!readerQuery.ok || readerQuery.result?.total !== 2) throw new Error('reader could not read granted entity');
  const readerAppQueryId = `reader-app-${++sequence}`;
  readerSocket.send(JSON.stringify({ protocol: PROTOCOL, type: 'request', id: readerAppQueryId, method: 'entities.query', params: { type: 'example.notes.note', limit: 10 }, timeoutMs: 5000, context: { appId: 'nelvi.files', windowId: 'reader-window' } }));
  const readerAppQuery = await readerNext(message => message.type === 'response' && message.id === readerAppQueryId);
  if (readerAppQuery.ok !== false || readerAppQuery.error?.code !== 'APP_PERMISSION_NOT_DECLARED') throw new Error('an app read data without declaring the permission of its user');
  const deniedCommandId = sendRequest(readerSocket, 'commands.execute', { command: 'example.notes.create', input: { title: 'Denied' } });
  const deniedCommand = await readerNext(message => message.type === 'response' && message.id === deniedCommandId);
  if (deniedCommand.ok !== false || deniedCommand.error?.code !== 'PERMISSION_DENIED') throw new Error('write command bypassed user permissions');
  const readerSelectSecondId = sendRequest(readerSocket, 'organizations.select', { id: secondOrg.result.id });
  const readerSelectSecond = await readerNext(message => message.type === 'response' && message.id === readerSelectSecondId);
  if (!readerSelectSecond.ok || readerSelectSecond.result?.organization?.id !== secondOrg.result.id) throw new Error('reader organization switch failed');
  const isolatedQueryId = sendRequest(readerSocket, 'entities.query', { type: 'example.notes.note', limit: 10 });
  const isolatedQuery = await readerNext(message => message.type === 'response' && message.id === isolatedQueryId);
  if (isolatedQuery.ok !== false) throw new Error('organization-isolated entity type remained queryable in another organization');
  readerSocket.close(1000, 'reader test complete');

  const heartbeat = await next(message => message.type === 'heartbeat');
  if (!heartbeat.id || !heartbeat.sequence) throw new Error('heartbeat contract failed');

  const cursor = customEvent.cursor;
  if (!Number.isInteger(cursor) || cursor < 1) throw new Error('event cursor missing');

  const closed = new Promise(resolve => socket.addEventListener('close', resolve, { once: true }));
  socket.close(1000, 'reconnect test');
  await Promise.race([closed, sleep(600)]);
  await sleep(700);

  socket = await connect();
  next = createInbox(socket);
  const resumeHello = id('hello');
  socket.send(JSON.stringify({
    protocol: PROTOCOL,
    type: 'hello',
    id: resumeHello,
    supported: [PROTOCOL],
    client: { name: 'smoke', version: '1.0.0', kind: 'service', platform: 'node' },
    resume: { sessionToken: token, lastEventCursor: cursor }
  }));
  const resumed = await next(message => message.type === 'welcome' && message.id === resumeHello);
  if (resumed.session?.authenticated !== true || resumed.session?.resumed !== true) throw new Error('session resume failed');
  if (resumed.replay?.count < 1) throw new Error('event replay did not report missed events');
  const replayed = await next(message => message.type === 'event' && message.replay === true && message.cursor > cursor);
  if (replayed.replay !== true || !(replayed.cursor > cursor) || !replayed.topic) throw new Error('replayed event contract failed');

  console.log(`OK  Nelvi live smoke: Protocol v1 + API contract + scoped settings + IAM v1 + Multi-Organization selection/isolation + Reliability + File Service bundle install${phpAvailable ? ' + Worker Engine' : ''} + reconnect/replay`);
} finally {
  if (desktopSocket && desktopSocket.readyState < 2) {
    try { desktopSocket.close(1000, 'smoke complete'); } catch {}
  }
  if (socket && socket.readyState < 2) {
    const closed = new Promise(resolve => socket.addEventListener('close', resolve, { once: true }));
    try { socket.close(1000, 'smoke complete'); } catch {}
    await Promise.race([closed, sleep(300)]);
  }
  child.kill('SIGTERM');
  const exited = await Promise.race([new Promise(resolve => child.once('exit', () => resolve(true))), sleep(1500).then(() => false)]);
  if (!exited) child.kill('SIGKILL');
  await new Promise(resolve => upstream.close(() => resolve()));
  rmSync(temp, { recursive: true, force: true });
}
