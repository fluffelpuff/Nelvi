import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { createRequire } from 'node:module';
import { createHash, webcrypto } from 'node:crypto';
import assert from 'node:assert/strict';

// Test the real TypeScript service without Angular UI/DOM, using Node's mocked
// DI edge. npm's existing TypeScript dependency is used; no test runner added.
const require = createRequire(import.meta.url);
let ts;
try { ts = require('typescript'); }
catch { ts = require(path.join(path.dirname(process.execPath), '../lib/node_modules/typescript')); }
const filename = path.join(process.cwd(), 'frontend/src/app/core/nelvi-app-resource-manager.service.ts');
const source = fs.readFileSync(filename, 'utf8');
const output = ts.transpileModule(source, {
  fileName: filename,
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, experimentalDecorators: true },
  reportDiagnostics: true
});
const errors = (output.diagnostics || []).filter(d => d.category === ts.DiagnosticCategory.Error);
assert.equal(errors.length, 0, errors.map(d => ts.flattenDiagnosticMessageText(d.messageText, '\n')).join('\n'));
const commonjs = { exports: {} };
const effects = [];
const sandbox = {
  exports: commonjs.exports,
  require: key => {
    if (key === '@angular/core') return { Injectable: () => clazz => clazz, effect: cb => effects.push(cb) };
    if (key === '@noble/hashes/sha256') return require(key);
    throw new Error(`Unexpected dependency ${key}`);
  },
  TextEncoder,
  Uint8Array,
  atob,
  crypto: webcrypto,
  Object,
  Map,
  Set,
  Promise,
  Error,
  Array,
  JSON,
  console
};
vm.runInNewContext(output.outputText, sandbox, { filename });
const Manager = commonjs.exports.NelviAppResourceManagerService;
assert.equal(typeof Manager, 'function');
let active = true;
let userId = 'user-a';
let orgId = 'org-a';
let version = '1';
const runtime = {
  authenticated: () => active,
  user: () => ({ id: userId }),
  organization: () => ({ id: orgId })
};
const sha = text => createHash('sha256').update(text).digest('hex');
const appId = 'example.app';
const documents = {
  'ui.main': 'program bytes',
  'asset.main': 'asset bytes',
  'locale.en-us': JSON.stringify({ open: 'Open' }),
  'locale.de-de': JSON.stringify({ open: 'Öffnen' })
};
const manifest = () => ({
  appId, version, bundleVersion: version,
  resources: Object.entries(documents).map(([id, content]) => ({
    id, type: id.startsWith('locale.') ? 'locale' : id === 'ui.main' ? 'nexa' : 'asset',
    mediaType: 'text/plain', sha256: sha(content), size: Buffer.byteLength(content)
  })),
  localeResources: { 'en-US': 'locale.en-us', 'de-DE': 'locale.de-de' },
  defaultLocale: 'en-US'
});
let manifestCount = 0;
const gets = new Map();
let holdResource = null;
const core = {
  appResourceManifest: async () => { manifestCount++; return manifest(); },
  appResourceGet: async (id, resourceId) => {
    assert.equal(id, appId);
    gets.set(resourceId, (gets.get(resourceId) || 0) + 1);
    if (holdResource) await holdResource;
    const content = documents[resourceId];
    const meta = manifest().resources.find(value => value.id === resourceId);
    return { ...meta, appId, resourceId, version, bundleVersion: version, encoding: 'utf8', content };
  }
};
const manager = new Manager(core, runtime, { desktopAppCache: () => undefined });
for (const cb of effects) cb();
const catalog = [{ id: appId, bundleVersion: version, sourceKind: 'nar' }];
manager.reconcileCatalog(catalog);

// Multiple windows share one manifest and resource transfer, never a second WS.
const [a, b, c] = await Promise.all([
  manager.text(appId, 'ui.main'), manager.text(appId, 'ui.main'), manager.text(appId, 'asset.main')
]);
assert.equal(a, documents['ui.main']);
assert.equal(b, a);
assert.equal(c, documents['asset.main']);
assert.equal(manifestCount, 1);
assert.equal(gets.get('ui.main'), 1);
assert.equal(gets.get('asset.main'), 1);

// Exactly one locale: missing requested language falls back to app default,
// not to a random variant, without preloading all listed languages.
let current = await manager.locale(appId, 'sq-AL');
assert.equal(current.locale, 'en-US');
assert.equal(current.translations.open, 'Open');
assert.equal(gets.get('locale.en-us'), 1);
assert.equal(gets.get('locale.de-de') || 0, 0);
current = await manager.locale(appId, 'de-DE');
assert.equal(current.translations.open, 'Öffnen');
assert.equal(gets.get('locale.de-de'), 1);
current = await manager.locale(appId, 'en-US');
assert.equal(current.translations.open, 'Open');
assert.equal(gets.get('locale.en-us'), 2, 'old locale must not be cached');
await manager.locale(appId, 'en-US');
assert.equal(gets.get('locale.en-us'), 2, 'active locale must be cached');

// An install/permission event uses the AppRuntime's event handler to invalidate.
manager.invalidateAll();
await manager.text(appId, 'ui.main');
assert.equal(gets.get('ui.main'), 2);

// Do not allow an in-flight response to populate another identity's cache.
let release;
holdResource = new Promise(resolve => release = resolve);
const pending = manager.text(appId, 'asset.main');
await Promise.resolve(); await Promise.resolve();
userId = 'user-b';
for (const cb of effects) cb();
release();
holdResource = null;
await assert.rejects(pending, /invalidated|authenticated/);
await manager.text(appId, 'ui.main');
assert.ok(manifestCount >= 3);

// Catalog version drift invalidates old manifest even without an explicit event.
version = '2';
manager.reconcileCatalog([{ id: appId, bundleVersion: '2', sourceKind: 'nar' }]);
await manager.text(appId, 'ui.main');
assert.equal((await manager.manifest(appId)).version, '2');

// A failed digest is never cached as a usable payload.
manager.invalidateApp(appId);
const good = documents['ui.main'];
documents['ui.main'] = 'changed after manifest';
let hashes = manifest(); // now serve stale metadata to simulate a corrupted frame
const oldManifest = core.appResourceManifest;
core.appResourceManifest = async () => { manifestCount++; return hashes; };
documents['ui.main'] = 'tampered';
await assert.rejects(manager.text(appId, 'ui.main'), /integrity|size mismatch/);
core.appResourceManifest = oldManifest;
documents['ui.main'] = good;

active = false;
for (const cb of effects) cb();
await assert.rejects(manager.manifest(appId), /authenticated/);
console.log('PASS: resource deduplication, one active locale, fallback, identity, version, digest, auth');
