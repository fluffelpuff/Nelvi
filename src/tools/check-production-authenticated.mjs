// RC10.24: destructive AUTHENTICATED persistence test for a disposable production topology.
// Phase `seed` writes state via Core + File Service; phase `verify` must run AFTER the
// Core and File Service containers restart with the SAME Postgres/Redis/S3 volumes.
// Never run against a real production deployment. Credentials are passed via env.
import assert from 'node:assert/strict';
import { createHash, randomBytes } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import WebSocket from 'ws';

const phase = process.argv[2];
if (!['seed', 'verify'].includes(phase)) throw new Error('Usage: node check-production-authenticated.mjs seed|verify');
if (process.env.NELVI_INTEGRATION_DISPOSABLE !== 'YES') throw new Error('Refusing mutations: NELVI_INTEGRATION_DISPOSABLE must explicitly be YES');
const file = process.env.NELVI_INTEGRATION_STATE_FILE;
const adminName = process.env.NELVI_INTEGRATION_ADMIN_USER;
const adminPass = process.env.NELVI_INTEGRATION_ADMIN_PASSWORD;
const childPass = process.env.NELVI_INTEGRATION_CHILD_PASSWORD;
if (!file || !adminName || !adminPass || !childPass) throw new Error('Missing isolated test state path or integration credentials');
const url = new URL(process.env.NELVI_INTEGRATION_URL || '');
if (!['http:', 'https:'].includes(url.protocol)) throw new Error('NELVI_INTEGRATION_URL must be HTTP(S)');
const origin = process.env.NELVI_INTEGRATION_ORIGIN || url.origin;
const wsUrl = new URL('/ws', url);
wsUrl.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
const TIMEOUT = 12000;
let serial = 0;
const check = (value, message) => assert.ok(value, message);
const expectOk = (response, action) => {
  assert.equal(response.ok, true, `${action}: ${JSON.stringify(response.error || response)}`);
  return response.result;
};
const digest = bytes => createHash('sha256').update(bytes).digest('hex');
const fileURL = path => {
  check(typeof path === 'string' && path.startsWith('/_nelvi/files/'), 'Unsafe/missing file service URL');
  return new URL(path, url);
};

async function connect(label) {
  const socket = await new Promise((resolve, reject) => {
    const ws = new WebSocket(wsUrl, { origin, handshakeTimeout: TIMEOUT });
    const timer = setTimeout(() => { ws.terminate(); reject(new Error(`WS handshake timeout (${label})`)); }, TIMEOUT);
    ws.once('open', () => { clearTimeout(timer); resolve(ws); });
    ws.once('error', error => { clearTimeout(timer); reject(error); });
  });
  const backlog = [];
  const waiters = new Set();
  const failPending = error => {
    for (const w of waiters) { clearTimeout(w.timer); w.reject(error); }
    waiters.clear();
  };
  socket.on('message', data => {
    let msg;
    try { msg = JSON.parse(String(data)); }
    catch (error) { failPending(error); return; }
    if (msg.type === 'heartbeat') {
      socket.send(JSON.stringify({ protocol: 'nelvi/1', type: 'heartbeat.ack', id: msg.id, sequence: msg.sequence, clientTime: new Date().toISOString() }));
      return;
    }
    const waiter = [...waiters].find(item => item.test(msg));
    if (waiter) { waiters.delete(waiter); clearTimeout(waiter.timer); waiter.resolve(msg); }
    else if (msg.type === 'welcome' || msg.type === 'response') backlog.push(msg);
  });
  socket.on('close', () => failPending(new Error(`WS closed (${label})`)));
  socket.on('error', failPending);
  const wait = test => {
    const i = backlog.findIndex(test);
    if (i !== -1) return Promise.resolve(backlog.splice(i, 1)[0]);
    return new Promise((resolve, reject) => {
      const w = { test, resolve, reject, timer: null };
      w.timer = setTimeout(() => { waiters.delete(w); reject(new Error(`Timed out on ${label}`)); }, TIMEOUT);
      waiters.add(w);
    });
  };
  const send = (type, fields = {}) => {
    const id = `integration-${++serial}`;
    socket.send(JSON.stringify({ protocol: 'nelvi/1', type, id, ...fields }));
    return wait(msg => msg.id === id && msg.type === (type === 'hello' ? 'welcome' : 'response'));
  };
  const welcome = await send('hello', { supported: ['nelvi/1'], client: { name: 'rc1024-persistence', version: '1.0.0', kind: 'web', clientInstanceId: `rc1024-${label}-${randomBytes(6).toString('hex')}` } });
  check(welcome.protocol === 'nelvi/1', 'Nelvi protocol negotiation failed');
  const request = (method, params = {}) => send('request', { method, params, timeoutMs: TIMEOUT });
  const close = () => { failPending(new Error('closed by test')); socket.close(1000, 'RC10.24 probe complete'); };
  return { request, close };
}
async function adminLogin(client, requireSetup) {
  const setup = expectOk(await client.request('system.setup.status'), 'setup.status');
  if (requireSetup) {
    check(setup.required === true, 'Integration target must be a newly initialized, disposable instance');
    const result = expectOk(await client.request('system.setup.complete', { username: adminName, displayName: 'RC10.24 Integration Administrator', password: adminPass, setupToken: process.env.NELVI_INTEGRATION_SETUP_TOKEN, organizationName: 'Nelvi Integration' }), 'setup.complete');
    check(result.user?.role === 'admin' && result.user?.username === adminName && result.token, 'Initial admin provisioning failed');
    return result;
  }
  check(setup.required === false, 'Admin setup state disappeared after restart');
  const result = expectOk(await client.request('auth.login', { username: adminName, password: adminPass }), 'auth.login');
  check(result.user?.role === 'admin' && result.token, 'Admin session invalid');
  return result;
}
async function upload(client, filename, bytes) {
  const ticket = expectOk(await client.request('files.upload.create', { scope: 'user', path: `/${filename}`, size: bytes.length, sha256: digest(bytes) }), 'files.upload.create');
  check(ticket.transferToken, 'Upload ticket token missing');
  const response = await fetch(fileURL(ticket.uploadUrl), { method: 'PUT', signal: AbortSignal.timeout(TIMEOUT), headers: { Authorization: `NelviFile ${ticket.transferToken}`, 'Content-Type': 'application/octet-stream' }, body: bytes });
  check(response.status === 201, `File service PUT returned HTTP ${response.status}: ${await response.text()}`);
  const metadata = await response.json();
  check(metadata.id && metadata.sha256 === digest(bytes), 'S3 upload metadata/hash mismatch');
  return metadata;
}
async function download(client, fileId, expectedBytes) {
  const ticket = expectOk(await client.request('files.download.create', { id: fileId }), 'files.download.create');
  check(ticket.transferToken, 'Download ticket token missing');
  const response = await fetch(fileURL(ticket.downloadUrl), { signal: AbortSignal.timeout(TIMEOUT), headers: { Authorization: `NelviFile ${ticket.transferToken}` } });
  assert.equal(response.status, 200, `File service GET returned HTTP ${response.status}`);
  const content = Buffer.from(await response.arrayBuffer());
  assert.equal(digest(content), digest(expectedBytes), 'Downloaded S3 blob mismatch');
}
async function seed() {
  const admin = await connect('seed-admin');
  let child;
  try {
    const login = await adminLogin(admin, true);
    const nonce = randomBytes(6).toString('hex');
    const org = expectOk(await admin.request('organizations.create', { name: `RC10.24 Test ${nonce}`, slug: `rc1024-${nonce}` }), 'organizations.create');
    check(org.id && org.id !== 'org-default', 'Child organization missing');
    const username = `rc1024_${nonce}`;
    const user = expectOk(await admin.request('users.create', { username, displayName: 'RC10.24 Child', password: childPass, role: 'user', groupIds: [], organizationId: org.id, organizationRole: 'member' }), 'users.create');
    assert.equal(user.homeOrganizationId, org.id, 'Home organization assignment missing');
    child = await connect('seed-child');
    const childLogin = expectOk(await child.request('auth.login', { username, password: childPass }), 'child auth.login');
    assert.equal(childLogin.user?.homeOrganizationId, org.id, 'Child context not scoped to home organization');
    const forbidden = await child.request('organizations.select', { id: 'org-default' });
    assert.equal(forbidden.ok, false, 'Child user escalated to parent organization');
    assert.equal(forbidden.error?.code, 'ORGANIZATION_ACCESS_DENIED', 'Unexpected hierarchy-denial code');

    const secretValue = `rc1024-secret-${randomBytes(32).toString('hex')}`;
    const secret = expectOk(await admin.request('secrets.create', { name: `rc1024-secret-${nonce}`, scope: 'organization', description: 'RC10.24 disposable integration check', value: secretValue }), 'secrets.create');
    check(secret.id && secret.revision === 1 && secret.reference?.startsWith('secret://'), 'Secret metadata invalid');
    check(!JSON.stringify(secret).includes(secretValue), 'Secret plaintext returned in create response');
    const listed = expectOk(await admin.request('secrets.list'), 'secrets.list');
    check(listed.items?.some(item => item.id === secret.id), 'Created secret missing from list');
    check(!JSON.stringify(listed).includes(secretValue), 'Secret plaintext returned in list');
    const status = expectOk(await admin.request('files.status'), 'files.status');
    assert.equal(status.backend, 's3', 'Production integration must use S3 blob backend');
    const filename = `rc1024-${nonce}.txt`;
    const bytes = Buffer.from(`NELVI RC10.24 binary persistence ${nonce}\n${randomBytes(48).toString('hex')}\n`);
    const uploaded = await upload(admin, filename, bytes);
    await download(admin, uploaded.id, bytes);
    // A child organization's credentials must not read its parent's private file or secret.
    const blockedFile = await child.request('files.stat', { id: uploaded.id });
    assert.equal(blockedFile.ok, false, 'Child principal read parent file metadata');
    const childSecrets = await child.request('secrets.list');
    check(!childSecrets.ok || !childSecrets.result?.items?.some(item => item.id === secret.id), 'Child principal read parent secret metadata');
    child.close(); child = undefined;

    const attached = expectOk(await admin.request('workspace.session.create'), 'workspace.session.create');
    check(attached.session?.id && attached.lease?.generation, 'Workspace creation/lease missing');
    const payload = { version: 1, marker: nonce, windows: [{ id: 'rc1024-test-window', minimized: true }] };
    const applied = expectOk(await admin.request('workspace.recovery.apply', { expectedRevision: 0, mutationId: `rc1024-mutation-${nonce}`, providers: [{ providerId: 'shell:rc1024-integration', providerKind: 'shell', schemaVersion: 1, payload }] }), 'workspace.recovery.apply');
    assert.equal(applied.revision, 1, 'Workspace revision did not advance');
    const snapshot = expectOk(await admin.request('workspace.recovery.snapshot'), 'workspace.recovery.snapshot');
    check(snapshot.providers?.some(p => p.providerId === 'shell:rc1024-integration' && p.payload?.marker === nonce), 'Workspace payload not committed');
    const checkpoint = expectOk(await admin.request('workspace.recovery.checkpoint', { expectedRevision: 1 }), 'workspace.recovery.checkpoint');
    assert.equal(checkpoint.revision, 1, 'Workspace checkpoint barrier failed');
    const released = expectOk(await admin.request('workspace.session.release'), 'workspace.session.release');
    check(released.released === true, 'Workspace lease not released before restart');

    // State contains public identifiers only; never passwords/tokens/secret material.
    const record = { nonce, username, orgId: org.id, userId: user.id, secretId: secret.id, secretReference: secret.reference, filename, fileId: uploaded.id, fileSha256: digest(bytes), fileBase64: bytes.toString('base64'), workspaceId: attached.session.id, adminId: login.user?.id };
    writeFileSync(file, JSON.stringify(record), { mode: 0o600, flag: 'wx' });
    console.log('OK RC10.24 seed: admin/child hierarchy, secrets, S3 upload/download, workspace mutation/checkpoint');
  } finally { child?.close(); admin.close(); }
}
async function verify() {
  const record = JSON.parse(readFileSync(file, 'utf8'));
  const admin = await connect('verify-admin');
  let child;
  try {
    const login = await adminLogin(admin, false);
    assert.equal(login.user?.id, record.adminId, 'Admin identity was not durable in PostgreSQL');
    const orgs = expectOk(await admin.request('organizations.list'), 'organizations.list');
    check(orgs.items?.some(item => item.id === record.orgId), 'Created organization missing after restart');
    const users = expectOk(await admin.request('users.list'), 'users.list');
    check(users.items?.some(item => item.id === record.userId && item.homeOrganizationId === record.orgId), 'Child user/home organization not durable');
    child = await connect('verify-child');
    const childSession = expectOk(await child.request('auth.login', { username: record.username, password: childPass }), 'child login after restart');
    assert.equal(childSession.user?.homeOrganizationId, record.orgId, 'Child scope changed after restart');
    const denied = await child.request('organizations.select', { id: 'org-default' });
    assert.equal(denied.error?.code, 'ORGANIZATION_ACCESS_DENIED', 'Child accessed parent after restart');

    const secrets = expectOk(await admin.request('secrets.list'), 'secrets.list after restart');
    const secret = secrets.items?.find(item => item.id === record.secretId);
    check(secret && secret.reference === record.secretReference && secret.revision === 1, 'Secret metadata was not durable');
    check(!('value' in secret) && !('ciphertext' in secret), 'Secret material leaked after restart');
    const filesStatus = expectOk(await admin.request('files.status'), 'files.status after restart');
    assert.equal(filesStatus.backend, 's3', 'Restart used wrong blob backend');
    const metadata = expectOk(await admin.request('files.stat', { id: record.fileId }), 'files.stat after restart');
    assert.equal(metadata.sha256, record.fileSha256, 'File metadata not durable in PostgreSQL');
    await download(admin, record.fileId, Buffer.from(record.fileBase64, 'base64'));
    const blockedFile = await child.request('files.stat', { id: record.fileId });
    assert.equal(blockedFile.ok, false, 'Child principal read parent file after restart');
    const childSecrets = await child.request('secrets.list');
    check(!childSecrets.ok || !childSecrets.result?.items?.some(item => item.id === record.secretId), 'Child principal read parent secret after restart');
    child.close(); child = undefined;

    const options = expectOk(await admin.request('workspace.session.restore-options'), 'workspace.restore-options after restart');
    const found = options.sessions?.find(item => item.id === record.workspaceId);
    check(found && found.revision === 1 && found.checkpointRevision === 1 && found.recoverable, 'Workspace restore option not durable');
    const attached = expectOk(await admin.request('workspace.session.attach', { sessionId: record.workspaceId }), 'workspace.session.attach after restart');
    assert.equal(attached.session?.id, record.workspaceId, 'Wrong workspace restored');
    const snapshot = expectOk(await admin.request('workspace.recovery.snapshot'), 'workspace recovery snapshot after restart');
    check(snapshot.providers?.some(item => item.providerId === 'shell:rc1024-integration' && item.payload?.marker === record.nonce), 'Workspace recovery payload lost across restart');
    expectOk(await admin.request('workspace.session.release'), 'workspace.session.release after restore');
    console.log('OK RC10.24 verify: PostgreSQL IAM/org/secret/workspace + persisted S3 binary content after service restart');
  } finally { child?.close(); admin.close(); }
}

await (phase === 'seed' ? seed() : verify());
