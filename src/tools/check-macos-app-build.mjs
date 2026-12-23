import assert from 'node:assert/strict';
import {readFileSync, mkdtempSync, cpSync, writeFileSync, existsSync, rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {spawnSync} from 'node:child_process';
import {runInNewContext} from 'node:vm';
import nodePath from 'node:path';

const root = resolve(import.meta.dirname, '../..');
const sourceVersion = readFileSync(join(root, 'VERSION'), 'utf8').trim();
const npmVersion = sourceVersion.replace(/^(\d+\.\d+\.\d+)\.(\d+)$/, '$1+$2');
const load = p => readFileSync(join(root, p), 'utf8');
const main = load('src/desktop/electron/main.cjs');
const preload = load('src/desktop/electron/preload.cjs');
const platform = load('src/frontend/src/app/core/nelvi-client-platform.service.ts');
const host = load('build-app.sh');
const dockerfile = load('docker/desktop/Dockerfile.macos');
const builder = load('docker/desktop/build-macos.sh');
const packager = load('docker/desktop/package-macos.cjs');
assert.ok(packager.includes("const { packager } = require('@electron/packager')"),
  "Electron Packager v20 exports named packager(); invoking require() directly triggers TypeError");
const icon = readFileSync(join(root, 'src/desktop/electron/nelvi.icns'));
assert.equal(icon.toString('ascii', 0, 4), 'icns', 'Mac icon not an ICNS file');
assert.equal(icon.readUInt32BE(4), icon.length, 'ICNS length mismatch');
for (const token of ['remoteWorkspace', 'win.loadURL(remoteWorkspace', "titleBarStyle: 'hiddenInset'", "trafficLightPosition: { x: 16, y: 12 }", 'MACOS_INTEGRATED_CHROME', 'contextIsolation: true', 'sandbox: true', 'trustedFrame(event)']) assert.ok(main.includes(token), `main missing ${token}`);
assert.ok(platform.includes('if (window.location.origin === configured.origin) return target.toString();'));
assert.ok(main.includes('if (remoteWorkspace) return proxyLiveRendererRequest(request, url);'), 'serverside must stream PWA from secure custom scheme');
assert.ok(main.includes('return localRendererResponse(request, file);'), 'clientside must serve local Workspace');
assert.ok(main.includes('function readAppResourceCache(key)'), 'clientside needs protected native cache');
assert.ok(main.includes('safeStorage.encryptString'), 'native app cache must be OS encrypted');
assert.ok(load('src/frontend/src/app/core/nelvi-app-resource-manager.service.ts').includes('await verifiedContent(candidate, info)'), 'cached NAR content must be verified against current authorized manifest');
assert.ok(load('src/frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts').includes('synchronizeClientResources(apps)'), 'client-side synchronization must follow authorized catalog');
assert.ok(main.includes("? 'nelvi://app/'"), 'remote macOS mode must navigate to native app origin');
assert.ok(main.includes("if (url.protocol !== 'nelvi:' || url.hostname !== 'app')"), 'native remote IPC must require the native origin');
assert.ok(!main.includes('url.origin !== workspaceOrigin'), 'insecure server-origin native IPC returned');
// Dedicated native title strip is a separate hit region above the canonical
// toolbar. Browser/PWA CSS and Workspace shell files are intentionally untouched.
for (const fragment of [
  'MACOS_NATIVE_TITLE_STRIP_HEIGHT = 38',
  '#nelvi-native-title-strip {',
  'border-bottom: 1px solid var(--nelvi-border, #d5dbe4)',
  '-webkit-app-region: drag;',
  '#nelvi-native-title-strip::before',
  '-webkit-app-region: no-drag;',
  'padding-top: var(--nelvi-native-title-strip-height)',
  '.nelvi-shell { height: 100% !important; }',
  'nelvi-boot-screen { top: var(--nelvi-native-title-strip-height) !important; }'
]) assert.ok(main.includes(fragment), `native title strip missing: ${fragment}`);
assert.ok(!main.includes('.desktop-topbar { -webkit-app-region: drag; }'),
  'Workspace toolbar must remain interactive; only the separate title strip drags');
assert.ok(!main.includes('.boot-screen { -webkit-app-region: drag; }'),
  'Boot screen must use the same dedicated native drag area');
function preloadFor(os) {
  const created = [];
  const handlers = {};
  const elements = new Map();
  const document = {
    readyState: 'loading',
    body: {prepend: element => { created.push(element); elements.set(element.id, element); }},
    getElementById: id => elements.get(id),
    createElement: tag => ({ tag, setAttribute(name, value) { this[name] = value; }}),
    addEventListener: (name, handler) => {handlers[name] = handler;}
  };
  let bridge;
  runInNewContext(preload, {
    require: name => {
      assert.equal(name, 'electron');
      return {
        contextBridge: { exposeInMainWorld: (_name, value) => { bridge = value; } },
        ipcRenderer: { invoke: () => null }
      };
    },
    process: {platform: os, argv: ['--nelvi-server-url=https://nelvi.example.org','--nelvi-websocket-url=wss://nelvi.example.org/ws']},
    document,
    Object
  });
  if (handlers.DOMContentLoaded) {
    handlers.DOMContentLoaded();
    handlers.DOMContentLoaded();
  }
  return {created, bridge};
}
const macTitle = preloadFor('darwin');
assert.equal(macTitle.created.length, 1, 'native drag strip must be added exactly once');
assert.equal(macTitle.created[0].id, 'nelvi-native-title-strip');
assert.equal(macTitle.created[0]['aria-hidden'], 'true');
assert.equal(macTitle.bridge.platform, 'darwin');
assert.equal(preloadFor('win32').created.length, 0, 'Windows must keep native window chrome');
assert.equal(preloadFor('linux').created.length, 0, 'Linux must keep native window chrome');
const cspFunction = main.slice(main.indexOf('function nativeRendererCsp('), main.indexOf('async function proxyBackendRequest('));
const cspForHttp = runInNewContext(`${cspFunction}; nativeRendererCsp("default-src 'self'; connect-src 'self' https: wss:; frame-ancestors 'none'")`, { URL, websocketUrl: 'ws://localhost:8080/ws' });
assert.match(cspForHttp, /connect-src 'self' https: wss: ws:\/\/localhost:8080/);
assert.match(cspForHttp, /frame-ancestors 'none'/);
assert.ok(!cspForHttp.includes('unsafe-eval'), 'native origin CSP must not allow inline JS');
assert.ok(load('src/backend/internal/server/server.go').includes('append([]string{"nelvi://app"}, s.cfg.WSAllowedOrigins...)'), 'server websocket gateway must explicitly accept only the secure native app origin');
assert.ok(platform.includes('return `nelvi://app${target.pathname}${target.search}`;'), 'bundled desktop behavior changed');
for (const token of ['--url', '--mode', '--arch', 'docker build', 'docker run', '--user', ':ro', 'NELVI_MAC_ARCH', 'NELVI_MAC_MODE', '--platform']) assert.ok(host.includes(token), `build script missing ${token}`);
for (const token of ['node:24-bookworm-slim', 'build-macos.sh', 'package-macos.cjs']) assert.ok(dockerfile.includes(token));
for (const token of ['NELVI_RENDERER_MODE=remote', 'NELVI_RENDERER_MODE=bundled', 'node tools/build-workspace.mjs desktop', 'prepare-package.mjs', '20.3.0', 'NELVI_PACK_ARCH', 'export HOME=/tmp/nelvi-mac-build/home', 'export XDG_CACHE_HOME=/cache', 'export ELECTRON_CACHE=/cache/electron', 'export electron_config_cache=/cache/electron', 'mktemp /cache/electron/.nelvi-cache-write-']) assert.ok(builder.includes(token));
for (const token of ["platform: 'darwin'", "electronVersion: '44.5.0'", "appBundleId: 'com.nelvi.workspace'", 'osxSign: false', "'-y'", "'Nelvi Workspace.app'"]) assert.ok(packager.includes(token), `packager missing ${token}`);
// Exercise the packager's real entrypoint with the v20 named-exports shape,
// while stubbing only the external Electron download and filesystem writes.
// This fails if the production script accidentally calls the module object.
// Exercise Electron's request-header routing and loopback permission gates.
// These are behavior tests, not token-presence assertions: a browser-origin
// WebSocket cannot claim desktop identity without the trusted main process.
const transportFunctions = main.slice(main.indexOf('function nativeWebSocketRequest('), main.indexOf('function createWindow()'));
const networkHooks = {};
const wc = {id: 73, getURL: () => 'nelvi://app/'};
const nativeWin = {webContents: {...wc, session: {
  webRequest: {
    onBeforeSendHeaders: (filter, listener) => { networkHooks.before = listener; },
    onCompleted: (filter, listener) => { networkHooks.completed = listener; },
    onErrorOccurred: (filter, listener) => { networkHooks.error = listener; }
  },
  setPermissionCheckHandler: listener => {networkHooks.permissionCheck = listener;},
  setPermissionRequestHandler: listener => {networkHooks.permissionRequest = listener;}
}}};
const nativeNetwork = runInNewContext(`${transportFunctions}; ({installNativeWebSocketTransport,installLoopbackPermission})`,
  {URL, console: {info(){},error(){}}, remoteWorkspace:true,
    websocketUrl:'ws://localhost:8080/ws',serverUrl:'http://localhost:8080'});
nativeNetwork.installNativeWebSocketTransport(nativeWin);
const nativeBundled = runInNewContext(`${transportFunctions}; ({installNativeWebSocketTransport,installLoopbackPermission})`,
  {URL, console:{info(){},error(){}},remoteWorkspace:false,
    websocketUrl:'ws://localhost:8080/ws',serverUrl:'http://localhost:8080'});
const localHooks={};
const clientsideWin={webContents:{...wc,session:{
  webRequest:{onBeforeSendHeaders:(_f,cb)=>localHooks.before=cb,onCompleted(){},onErrorOccurred(){}},
  setPermissionCheckHandler:cb=>localHooks.permissionCheck=cb,
  setPermissionRequestHandler(){}
}}};
nativeBundled.installNativeWebSocketTransport(clientsideWin);
nativeBundled.installLoopbackPermission(clientsideWin);
assert.equal(typeof localHooks.before,'function','clientside native WS must also bind exact trusted Origin');
assert.equal(localHooks.permissionCheck(wc,'loopback-network','nelvi://app/',{isMainFrame:true,requestingUrl:'nelvi://app/'}),true);
nativeNetwork.installLoopbackPermission(nativeWin);
assert.equal(typeof networkHooks.before,'function');
const target = {resourceType:'webSocket',webContentsId:73,url:'ws://localhost:8080/ws',requestHeaders:{origin:'null','X-Test':'keep'}};
let changed;
networkHooks.before(target, response => {changed = response.requestHeaders});
assert.equal(changed.Origin,'nelvi://app');
assert.equal(changed['X-Test'],'keep');
assert.equal(changed.origin,undefined);
networkHooks.before({...target,webContentsId:74}, response => {changed = response.requestHeaders});
assert.equal(changed.origin,'null','another Electron window must not borrow Nelvi desktop identity');
networkHooks.before({...target,url:'ws://localhost:8080/other'}, response => {changed = response.requestHeaders});
assert.equal(changed.origin,'null','WebSocket origin rewriting must match only the pinned endpoint');
networkHooks.before({...target,resourceType:'xhr'}, response => {changed = response.requestHeaders});
assert.equal(changed.origin,'null','ordinary browser requests must not be rewritten');
assert.equal(networkHooks.permissionCheck(wc,'loopback-network','nelvi://app/', {isMainFrame:true,requestingUrl:'nelvi://app/'}),true);
assert.equal(networkHooks.permissionCheck(wc,'local-network','nelvi://app/', {isMainFrame:true,requestingUrl:'nelvi://app/'}),false);
assert.equal(networkHooks.permissionCheck(wc,'loopback-network','nelvi://app/', {isMainFrame:false,requestingUrl:'nelvi://app/'}),false);
assert.equal(networkHooks.permissionCheck({id:74,getURL:()=> 'nelvi://app/'},'loopback-network','nelvi://app/', {isMainFrame:true,requestingUrl:'nelvi://app/'}),false);
let grant;
networkHooks.permissionRequest(wc,'loopback-network', value => {grant=value}, {requestingUrl:'nelvi://app/'});
assert.equal(grant,true);
networkHooks.permissionRequest(wc,'camera', value => {grant=value}, {requestingUrl:'nelvi://app/'});
assert.equal(grant,false);
const nonLoopbackHooks={};
const other = runInNewContext(`${transportFunctions}; ({installLoopbackPermission})`,
  {URL, remoteWorkspace:true,websocketUrl:'wss://nelvi.example.org/ws',serverUrl:'https://nelvi.example.org'});
other.installLoopbackPermission({webContents:{...wc,session:{setPermissionCheckHandler:()=>{nonLoopbackHooks.called=true},setPermissionRequestHandler:()=>{nonLoopbackHooks.called=true}}}});
assert.equal(nonLoopbackHooks.called,undefined,'remote HTTPS builds must not grant local-network permissions');
const packagerCalls = [];
let packagingMode = 'remote';
const zipCalls = [];
const copiedIcons = [];
const testRuntime = {
  require(spec) {
    if (spec === 'node:path') return nodePath;
    if (spec === 'node:fs') return {
      existsSync: file => file.endsWith('/Contents/MacOS/Nelvi Workspace') || (packagingMode === 'bundled' && file.endsWith('/renderer/index.html')),
      copyFileSync: (...args) => copiedIcons.push(args), statSync: () => ({size: 12345}),
      readFileSync: file => file.endsWith('build-config.json')
        ? JSON.stringify({rendererMode:packagingMode})
        : '<key>CFBundleIconFile</key>\n<string>nelvi.icns</string>'
    };
    if (spec === 'node:child_process') return {execFileSync: (...args) => zipCalls.push(args)};
    if (spec === '@electron/packager') return {
      packager: async options => { packagerCalls.push(options); return ['/virtual/bundles/Nelvi Workspace-darwin-arm64']; }
    };
    throw new Error(`Unexpected dependency: ${spec}`);
  },
  process: {env: {NELVI_VERSION: sourceVersion, NELVI_PACK_ARCH: 'arm64'}, exitCode: 0},
  console: {log() {}, error: error => {throw error;}},
};
runInNewContext(packager, {...testRuntime});
await new Promise(resolve => setImmediate(resolve));
assert.equal(packagerCalls.length, 1, 'macOS packaging entrypoint did not call the named function');
assert.equal(packagerCalls[0].arch, 'arm64');
assert.ok(packagerCalls[0].ignore.some(pattern=>pattern.test('/renderer/index.html')), 'serverside must exclude bundled renderer');
assert.equal(packagerCalls[0].platform, 'darwin');
assert.equal(packagerCalls[0].download.cacheRoot, '/cache/electron', 'Electron downloads must never use the unprivileged container home /.cache');
assert.equal(packagerCalls[0].extendInfo.CFBundleIconFile, 'nelvi.icns');
assert.equal(copiedIcons.length, 1, 'canonical icon resource must be explicitly embedded in the app bundle');
assert.match(copiedIcons[0][1], /Contents\/Resources\/nelvi\.icns$/);
assert.equal(zipCalls.length, 1, 'macOS packaging entrypoint did not zip the completed app');
assert.ok(zipCalls[0][1].some(value => value.endsWith(`Nelvi-Workspace-${sourceVersion}-serverside-macOS-arm64.app.zip`)));
packagingMode = 'bundled';
runInNewContext(packager, {...testRuntime});
await new Promise(resolve => setImmediate(resolve));
assert.equal(packagerCalls.length,2,'both modes must be packageable');
assert.ok(!packagerCalls[1].ignore.some(pattern=>pattern.test('/renderer/index.html')), 'clientside must retain bundled renderer');
assert.ok(zipCalls[1][1].some(value => value.endsWith(`Nelvi-Workspace-${sourceVersion}-clientside-macOS-arm64.app.zip`)));
const help = spawnSync('sh', [join(root,'build-app.sh'),'--help'], {encoding:'utf8'});
assert.equal(help.status, 0);
assert.ok(help.stdout.includes('--url'));
assert.ok(help.stdout.includes('--mode serverside|clientside'));
assert.equal(spawnSync('sh', [join(root,'build-app.sh'),'--url','https://example.org','--mode','other'], {encoding:'utf8'}).status,2);
const invalid = spawnSync('sh', [join(root,'build-app.sh'),'--url','https://example.org','--arch','windows'], {encoding:'utf8'});
assert.equal(invalid.status, 2);
const temp = mkdtempSync(join(tmpdir(), 'nelvi-macos-prepare-test-'));
try {
  for (const file of ['package.json','prepare-package.mjs']) cpSync(join(root,'src/desktop/electron',file),join(temp,file));
  const result = spawnSync('node',['prepare-package.mjs'], {cwd:temp, encoding:'utf8', env:{...process.env,NELVI_SERVER_URL:'https://nelvi.example.org/',NELVI_VERSION:sourceVersion,NELVI_RENDERER_MODE:'remote'}});
  assert.equal(result.status,0,result.stderr);
  const config = JSON.parse(readFileSync(join(temp,'build-config.json'),'utf8'));
  assert.equal(config.serverUrl,'https://nelvi.example.org');
  assert.equal(config.websocketUrl,'wss://nelvi.example.org/ws');
  assert.equal(config.rendererMode,'remote');
  const pkg = JSON.parse(readFileSync(join(temp,'package.json'),'utf8'));
  assert.equal(pkg.version,npmVersion);
  assert.ok(!existsSync(join(temp,'renderer')),'unexpected renderer copy');
  // A bundled build must carry the local Workspace, and its CSP must allow the
  // single pinned Core origin and the Nexa VM.
  const renderer = join(temp, 'renderer');
  const fs = await import('node:fs');
  fs.mkdirSync(renderer);
  writeFileSync(join(renderer,'index.html'), '<html><head><base href="./"></head><body></body></html>');
  const local = spawnSync('node',['prepare-package.mjs'], {cwd:temp, encoding:'utf8',env:{...process.env,NELVI_SERVER_URL:'https://nelvi.example.org/',NELVI_VERSION:sourceVersion,NELVI_RENDERER_MODE:'bundled'}});
  assert.equal(local.status,0,local.stderr);
  assert.match(readFileSync(join(renderer,'index.html'),'utf8'), /script-src 'self' 'wasm-unsafe-eval'/);
  assert.match(readFileSync(join(renderer,'index.html'),'utf8'), /wss:\/\/nelvi.example.org/);
  const rejected = spawnSync('node',['prepare-package.mjs'], {cwd:temp, encoding:'utf8',env:{...process.env,NELVI_SERVER_URL:'https://evil.example.org/path?token=x',NELVI_VERSION:sourceVersion,NELVI_RENDERER_MODE:'remote'}});
  assert.notEqual(rejected.status,0,'unsafe URL accepted');
} finally { rmSync(temp,{recursive:true,force:true}); }
console.log('OK macOS build-locked serverside/clientside source, authorized cache, native WS transport, secure IPC/CSP and packaging contract (real Docker/macOS runtime not executed)');
