import assert from 'node:assert/strict';
import { createHash, randomUUID } from 'node:crypto';
import { readFileSync, mkdtempSync, rmSync } from 'node:fs';
import * as fs from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { runInNewContext } from 'node:vm';

const root = path.resolve(import.meta.dirname, '../..');
const source = readFileSync(path.join(root,'src/desktop/electron/main.cjs'),'utf8');
const begin = source.indexOf('const APP_CACHE_LIMIT =');
const end = source.indexOf('function registerIpc() {', begin);
assert.ok(begin > 0 && end > begin);
const directory = mkdtempSync(path.join(tmpdir(), 'nelvi-client-cache-'));
let remoteWorkspace = false;
let encryptionAvailable = true;
let sessionActive = true;
let storedEncryptions = 0;
const storage = {
  isEncryptionAvailable: () => encryptionAvailable,
  encryptString: text => { storedEncryptions++; return Buffer.from(`sealed:${text}`); },
  decryptString: buffer => {
    const value = buffer.toString();
    if (!value.startsWith('sealed:')) throw Error('Unsealed cache contents');
    return value.slice(7);
  }
};
try {
  const cache = runInNewContext(`${source.slice(begin,end)}; ({readAppResourceCache,writeAppResourceCache,clearAppResourceCache})`, {
    fs, path, crypto: {createHash, randomUUID}, serverUrl:'https://nelvi.example.org',
    userFile: name => path.join(directory,name),
    get remoteWorkspace() {return remoteWorkspace},
    safeStorage: storage,
    readSession: () => sessionActive ? 'mock-session' : null
  });
  const key = {scope:JSON.stringify(['user-1','org-1']),appId:'nelvi.files',bundleVersion:'1.0.2',resourceId:'ui.main'};
  const value = {appId:'nelvi.files',resourceId:'ui.main',content:'<nelvi-app/>'};
  assert.equal(cache.writeAppResourceCache(key,value),true);
  assert.equal(storedEncryptions,1,'cache must be sealed through safeStorage');
  assert.equal(cache.readAppResourceCache(key).content,value.content);
  assert.equal(cache.readAppResourceCache({...key,scope:JSON.stringify(['user-2','org-1'])}),null, 'isolate users');
  assert.equal(cache.readAppResourceCache({...key,bundleVersion:'1.0.3'}),null, 'isolate revisions');
  assert.equal(cache.readAppResourceCache({...key,resourceId:'controller.main'}),null, 'isolate resources');
  assert.throws(() => cache.writeAppResourceCache({...key,appId:''},value), /Invalid resource key component/);
  encryptionAvailable = false;
  assert.equal(cache.readAppResourceCache(key),null,'no unencrypted fallback');
  encryptionAvailable = true;
  remoteWorkspace = true;
  assert.equal(cache.readAppResourceCache(key),null,'serverside does not persist app resources');
  remoteWorkspace = false;
  cache.clearAppResourceCache();
  sessionActive = false;
  assert.equal(cache.readAppResourceCache(key),null,'logout clears all local app resources');
  assert.equal(cache.writeAppResourceCache(key,value),false,'queued writes after logout must be denied');
  sessionActive = true;
  assert.equal(cache.readAppResourceCache(key),null,'re-login must not see deleted previous-session entries');
} finally {
  rmSync(directory,{recursive:true,force:true});
}
console.log('OK native client resource cache encryption, identity/revision isolation and strict cache keys');
