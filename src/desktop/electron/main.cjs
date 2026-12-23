const { app, BrowserWindow, ipcMain, protocol, net, safeStorage, shell, session } = require('electron');
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const { backendProxyPolicy, backendProxyRequestInit } = require('./backend-proxy.cjs');

protocol.registerSchemesAsPrivileged([{ scheme: 'nelvi', privileges: { standard: true, secure: true, supportFetchAPI: true, corsEnabled: true } }]);

const appRoot = __dirname;
const rendererRoot = path.join(appRoot, 'renderer');
const config = JSON.parse(fs.readFileSync(path.join(appRoot, 'build-config.json'), 'utf8'));
const serverUrl = new URL(config.serverUrl).origin;
const websocketUrl = String(config.websocketUrl || '');
if (!['remote', 'bundled'].includes(config.rendererMode)) throw new Error('Invalid build-locked Workspace mode.');
const remoteWorkspace = config.rendererMode === 'remote';

// Native macOS only: reserve a separate, compact draggable title strip above
// the canonical Workspace toolbar. Never change the shared Angular shell or
// its browser/PWA layout. Both Serverside and Clientside use this same host CSS.
// The element itself is inserted by the trusted Electron preload, not by an app.
const MACOS_NATIVE_TITLE_STRIP_HEIGHT = 38;
const MACOS_INTEGRATED_CHROME = `
  html { --nelvi-native-title-strip-height: ${MACOS_NATIVE_TITLE_STRIP_HEIGHT}px; }
  body {
    box-sizing: border-box !important;
    padding-top: var(--nelvi-native-title-strip-height) !important;
  }
  app-root { display: block; height: 100% !important; }
  .nelvi-shell { height: 100% !important; }
  .nelvi-workspace-policy-failed { height: 100% !important; }
  nelvi-boot-screen { top: var(--nelvi-native-title-strip-height) !important; }
  #nelvi-native-title-strip {
    position: fixed;
    inset: 0 0 auto 0;
    width: 100%;
    height: var(--nelvi-native-title-strip-height);
    z-index: 2147483647;
    box-sizing: border-box;
    background: color-mix(in srgb, var(--nelvi-surface, #f7f9fc) 46%, transparent);
    -webkit-backdrop-filter: blur(26px) saturate(1.16);
    backdrop-filter: blur(26px) saturate(1.16);
    border-bottom: 1px solid var(--nelvi-border, #d5dbe4);
    -webkit-app-region: drag;
    user-select: none;
  }
  /* Keep the native macOS traffic-light hit area out of our drag region. */
  #nelvi-native-title-strip::before {
    content: '';
    position: absolute;
    inset: 0 auto 0 0;
    width: 88px;
    -webkit-app-region: no-drag;
  }
  @media (forced-colors: active) {
    #nelvi-native-title-strip {
      background: var(--nelvi-surface, Canvas);
      -webkit-backdrop-filter: none;
      backdrop-filter: none;
    }
  }
`;


const MIME_TYPES = new Map([
  ['.html', 'text/html; charset=utf-8'],
  ['.css', 'text/css; charset=utf-8'],
  ['.js', 'text/javascript; charset=utf-8'],
  ['.mjs', 'text/javascript; charset=utf-8'],
  ['.json', 'application/json; charset=utf-8'],
  ['.svg', 'image/svg+xml'],
  ['.png', 'image/png'],
  ['.jpg', 'image/jpeg'],
  ['.jpeg', 'image/jpeg'],
  ['.webp', 'image/webp'],
  ['.ico', 'image/x-icon'],
  ['.woff', 'font/woff'],
  ['.woff2', 'font/woff2'],
  // The Nexa VM (nexa/nexavm.wasm); loading it while it downloads requires this type.
  ['.wasm', 'application/wasm']
]);

function rendererCacheControl(file) {
  if (path.basename(file) === 'index.html') return 'no-store, max-age=0';
  if (/\.[0-9a-f]{8,}\./i.test(path.basename(file))) return 'public, max-age=31536000, immutable';
  return 'no-cache, max-age=0';
}

async function localRendererResponse(request, file) {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return new Response('Method not allowed', { status: 405, headers: { Allow: 'GET, HEAD' } });
  }
  const headers = new Headers({
    'Content-Type': MIME_TYPES.get(path.extname(file).toLowerCase()) || 'application/octet-stream',
    'Cache-Control': rendererCacheControl(file),
    'X-Nelvi-Build-Version': String(config.version || ''),
    'X-Content-Type-Options': 'nosniff',
    'X-Frame-Options': 'DENY',
    'Referrer-Policy': 'no-referrer'
  });
  if (path.basename(file) === 'index.html') {
    headers.set('Content-Security-Policy', nativeRendererCsp(''));
  }
  if (request.method === 'HEAD') return new Response(null, { status: 200, headers });
  return new Response(await fs.promises.readFile(file), { status: 200, headers });
}

async function invalidateRendererCacheForBuild() {
  const version = String(config.version || '').trim();
  if (!version) return;
  const marker = userFile('renderer-build-version');
  let previous = '';
  try { previous = fs.readFileSync(marker, 'utf8').trim(); } catch {}
  if (previous === version) return;
  await session.defaultSession.clearCache();
  fs.mkdirSync(path.dirname(marker), { recursive: true });
  fs.writeFileSync(marker, `${version}\n`, { mode: 0o600 });
}

function userFile(name) { return path.join(app.getPath('userData'), name); }
function readInstallationId() {
  const file = userFile('installation-id');
  try {
    const existing = fs.readFileSync(file, 'utf8').trim();
    if (existing) return existing;
  } catch {}
  const id = crypto.randomUUID();
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, `${id}\n`, { mode: 0o600 });
  return id;
}
function readSession() {
  const file = userFile('session.bin');
  try {
    const encrypted = fs.readFileSync(file);
    if (!encrypted.length || !safeStorage.isEncryptionAvailable()) return null;
    return safeStorage.decryptString(encrypted);
  } catch { return null; }
}
function writeSession(token) {
  const file = userFile('session.bin');
  const value = String(token || '').trim();
  if (!value) { try { fs.rmSync(file, { force: true }); } catch {} return; }
  if (!safeStorage.isEncryptionAvailable()) throw new Error('Secure OS credential storage is unavailable.');
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, safeStorage.encryptString(value), { mode: 0o600 });
}

// Client-side mode persists only versioned, authenticated NAR *client resources*.
// The Core remains authoritative for identity, installed apps and permissions.
// Resource hashes are rechecked in the canonical Angular resource manager before use.
const APP_CACHE_LIMIT = 64 * 1024 * 1024;
const APP_ENTRY_LIMIT = 2 * 1024 * 1024;
function cacheDirectory() { return userFile('app-resources'); }
function appCacheKey(key) {
  if (!key || typeof key !== 'object' || Array.isArray(key)) throw new Error('Invalid resource key');
  for (const part of ['scope', 'appId', 'bundleVersion', 'resourceId']) {
    if (typeof key[part] !== 'string' || !key[part] || key[part].length > 512) {
      throw new Error('Invalid resource key component');
    }
  }
  return crypto.createHash('sha256').update(JSON.stringify([
    serverUrl, key.scope, key.appId, key.bundleVersion, key.resourceId
  ])).digest('hex');
}
function appCachePath(key) { return path.join(cacheDirectory(), `${appCacheKey(key)}.bin`); }
function readAppResourceCache(key) {
  // A decrypted cache is never a substitute for a live native session.
  if (remoteWorkspace || !safeStorage.isEncryptionAvailable() || !readSession()) return null;
  try {
    const sealed = fs.readFileSync(appCachePath(key));
    if (sealed.length > APP_ENTRY_LIMIT) return null;
    const item = JSON.parse(safeStorage.decryptString(sealed));
    return item && item.key === appCacheKey(key) && typeof item.value === 'object' ? item.value : null;
  } catch { return null; }
}
function writeAppResourceCache(key, value) {
  // Async renderer writes arriving AFTER logout must not recreate entries
  // that the session-clear IPC has already deleted.
  if (remoteWorkspace || !safeStorage.isEncryptionAvailable() || !readSession()) return false;
  if (!value || typeof value !== 'object' || Array.isArray(value) ||
      typeof value.content !== 'string' || value.content.length > APP_ENTRY_LIMIT) return false;
  const id = appCacheKey(key);
  const sealed = safeStorage.encryptString(JSON.stringify({ key: id, value }));
  if (sealed.length > APP_ENTRY_LIMIT) return false;
  const dir = cacheDirectory();
  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
  const bytes = fs.readdirSync(dir).reduce((size, name) => {
    try { return size + fs.statSync(path.join(dir, name)).size; } catch { return size; }
  }, 0);
  if (bytes + sealed.length > APP_CACHE_LIMIT) return false; // Fail closed, never delete arbitrary user data.
  const file = path.join(dir, `${id}.bin`);
  const tmp = path.join(dir, `${id}.${crypto.randomUUID()}.tmp`);
  try {
    fs.writeFileSync(tmp, sealed, { mode: 0o600, flag: 'wx' });
    fs.renameSync(tmp, file);
    return true;
  } finally { try { fs.rmSync(tmp, {force: true}); } catch {} }
}
function clearAppResourceCache() {
  try { fs.rmSync(cacheDirectory(), {recursive: true, force: true}); } catch {}
}

function registerIpc() {
  const trustedFrame = event => {
    const frame = event.senderFrame;
    if (!frame || frame !== event.sender.mainFrame) throw new Error('Untrusted desktop IPC frame.');
    const url = new URL(frame.url);
    if (url.protocol !== 'nelvi:' || url.hostname !== 'app') throw new Error('Untrusted desktop IPC origin.');
  };
  ipcMain.handle('nelvi:session:read', event => { trustedFrame(event); return readSession(); });
  ipcMain.handle('nelvi:session:write', (event, token) => { trustedFrame(event); return writeSession(token); });
  ipcMain.handle('nelvi:session:clear', event => {
    trustedFrame(event);
    writeSession('');
    clearAppResourceCache();
  });
  ipcMain.handle('nelvi:app-cache:read', (event, key) => {
    trustedFrame(event);
    return readAppResourceCache(key);
  });
  ipcMain.handle('nelvi:app-cache:write', (event, key, value) => {
    trustedFrame(event);
    return writeAppResourceCache(key, value);
  });
}

// All renderer resources stay at nelvi://app, even in the live PWA mode.
// The server remains the single source for the interface and app programs: only the *origin*
// is native. Never classify an http(s) page as a desktop client or relax the
// Core's native-client handshake on its behalf.
function nativeRendererCsp(csp) {
  const origin = new URL(websocketUrl).origin;
  const base = String(csp || '').trim() ||
    "default-src 'self'; base-uri 'self'; object-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; media-src 'self' data: blob: https:; worker-src 'self' blob:; frame-ancestors 'none'; connect-src 'self'";
  // The server CSP normally allows wss: and 'self' but not ws: from a custom
  // origin. Permit only the one exact WebSocket endpoint baked into this app.
  if (/(^|;)\s*connect-src\s+[^;]+/i.test(base)) {
    return base.replace(/((?:^|;)\s*connect-src\s+[^;]+)/i, `$1 ${origin}`);
  }
  return `${base}; connect-src 'self' ${origin}`;
}

async function proxyBackendRequest(request, url) {
  const policy = backendProxyPolicy(url.pathname, request.method);
  if (!policy.allowed) {
    return new Response('Method not allowed', { status: 405, headers: { Allow: policy.allow } });
  }
  const target = new URL(`${url.pathname}${url.search}`, `${serverUrl}/`);
  return net.fetch(target.toString(), backendProxyRequestInit(request));
}

async function proxyLiveRendererRequest(request, url) {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return new Response('Method not allowed', {status: 405, headers: {Allow: 'GET, HEAD'}});
  }
  const target = new URL(`${url.pathname}${url.search}`, `${serverUrl}/`);
  const upstream = await net.fetch(target.toString(), backendProxyRequestInit(request));
  if (!upstream.ok && upstream.status >= 500) return upstream;
  // Keep the public gateway's CSP. Add only the specific WebSocket origin that
  // the trusted native preload selected for this immutable build.
  const headers = new Headers(upstream.headers);
  if ((headers.get('Content-Type') || '').toLowerCase().includes('text/html')) {
    headers.set('Content-Security-Policy', nativeRendererCsp(headers.get('Content-Security-Policy')));
  }
  return new Response(request.method === 'HEAD' || upstream.status === 204 || upstream.status === 304 ? null : upstream.body,
    {status: upstream.status, statusText: upstream.statusText, headers});
}

function registerProtocol() {
  protocol.handle('nelvi', async request => {
    const url = new URL(request.url);
    if (url.host !== 'app') return new Response('Not found', { status: 404 });

    // Backend-owned assets remain scoped, with their existing method policy.
    if (url.pathname.startsWith('/_nelvi/')) return proxyBackendRequest(request, url);
    // macOS remote-PWA mode streams the canonical frontend from the configured
    // Nelvi server through our native origin instead of an http(s) origin.
    if (remoteWorkspace) return proxyLiveRendererRequest(request, url);

    const relative = decodeURIComponent(url.pathname.replace(/^\/+/, '') || 'index.html');
    const fileCandidate = path.resolve(rendererRoot, relative);
    if (fileCandidate !== rendererRoot && !fileCandidate.startsWith(`${rendererRoot}${path.sep}`)) return new Response('Not found', { status: 404 });
    let file = fileCandidate;
    if (!fs.existsSync(file) || fs.statSync(file).isDirectory()) file = path.join(rendererRoot, 'index.html');
    return localRendererResponse(request, file);
  });
}

// Chromium may send an opaque Origin for custom-scheme WebSocket requests.
// Bind the native identity in Electron's privileged network process, never in
// page JavaScript. Only the official app window may modify the one built-in
// WebSocket endpoint; the Core still validates Origin and the protocol hello.
function nativeWebSocketRequest(details, contentsId) {
  return details.resourceType === 'webSocket' &&
    details.webContentsId === contentsId &&
    details.url === websocketUrl;
}

function installNativeWebSocketTransport(win) {
  const requests = win.webContents.session.webRequest;
  // Electron supports webSocket resource types in its webRequest API.
  // A broad URL filter is used because Chromium may canonicalize ws/wss URLs
  // differently when matching URL patterns. All mutations are exact-scoped.
  const filter = { urls: ['<all_urls>'] };
  requests.onBeforeSendHeaders(filter, (details, callback) => {
    if (!nativeWebSocketRequest(details, win.webContents.id)) {
      callback({ requestHeaders: details.requestHeaders });
      return;
    }
    const headers = { ...details.requestHeaders };
    for (const key of Object.keys(headers)) {
      if (key.toLowerCase() === 'origin') delete headers[key];
    }
    headers.Origin = 'nelvi://app';
    callback({ requestHeaders: headers });
    console.info('[Nelvi macOS] native WebSocket handshake sent to configured server');
  });
  requests.onCompleted(filter, details => {
    if (nativeWebSocketRequest(details, win.webContents.id)) {
      console.info(`[Nelvi macOS] WebSocket HTTP status: ${details.statusCode}`);
    }
  });
  requests.onErrorOccurred(filter, details => {
    if (nativeWebSocketRequest(details, win.webContents.id)) {
      console.error(`[Nelvi macOS] WebSocket network failure: ${details.error}`);
    }
  });
}

function isLoopbackServer() {
  const hostname = new URL(serverUrl).hostname.toLowerCase();
  return hostname === 'localhost' || hostname.endsWith('.localhost') ||
    hostname === '127.0.0.1' || hostname === '[::1]';
}

function trustedLoopbackPermission(contents, permission, requestingUrl, expectedContents) {
  if (!isLoopbackServer() || permission !== 'loopback-network') return false;
  if (!contents || contents.id !== expectedContents.id) return false;
  // Never grant permission to ordinary http(s) content, even when displayed
  // by Electron. Verify both the active top-level page and the requester.
  try {
    const active = new URL(expectedContents.getURL());
    const requester = new URL(requestingUrl);
    return active.protocol === 'nelvi:' && active.hostname === 'app' &&
      requester.protocol === 'nelvi:' && requester.hostname === 'app';
  } catch {
    return false;
  }
}

function installLoopbackPermission(win) {
  if (!isLoopbackServer()) return;
  const ses = win.webContents.session;
  ses.setPermissionCheckHandler((contents, permission, origin, details) =>
    details?.isMainFrame === true &&
    trustedLoopbackPermission(contents, permission,
      details?.requestingUrl || origin, win.webContents));
  ses.setPermissionRequestHandler((contents, permission, callback, details) => {
    const allowed = trustedLoopbackPermission(contents, permission,
      details?.requestingUrl || contents?.getURL(), win.webContents);
    callback(allowed);
  });
}

function createWindow() {
  const installationId = readInstallationId();
  const win = new BrowserWindow({
    width: 1440,
    height: 900,
    minWidth: 960,
    minHeight: 640,
    show: false,
    backgroundColor: '#111827',
    // Linux/FreeBSD need a native window icon; macOS uses the .icns app bundle,
    // Windows the branded PE icon. Browser/PWA Workspace CSS is untouched.
    ...(['linux','freebsd'].includes(process.platform) ? {
      icon: path.join(appRoot, 'nelvi.png')
    } : {}),
    ...(process.platform === 'darwin' ? {
      titleBarStyle: 'hiddenInset',
      trafficLightPosition: { x: 16, y: 12 },
      fullscreenWindowTitle: false
    } : {}),
    webPreferences: {
      preload: path.join(appRoot, 'preload.cjs'),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      webSecurity: true,
      additionalArguments: [
        `--nelvi-app-cache=${remoteWorkspace ? 'disabled' : 'enabled'}`,
        `--nelvi-server-url=${serverUrl}`,
        `--nelvi-websocket-url=${websocketUrl}`,
        `--nelvi-installation-id=${installationId}`
      ]
    }
  });
  installNativeWebSocketTransport(win);
  installLoopbackPermission(win);
  // Report only browser-level network/CSP failures, not application payloads.
  win.webContents.on('console-message', details => {
    if (details.level !== 'error' && details.level !== 'warning') return;
    const message = String(details.message || '');
    if (/WebSocket|content security policy|mixed content|local network access/i.test(message)) {
      console.error('[Nelvi macOS] Renderer network diagnostic:', message.slice(0, 500));
    }
  });
  win.webContents.setWindowOpenHandler(({ url }) => {
    try {
      const target = new URL(url);
      if (target.protocol === 'nelvi:' && target.hostname === 'app') {
        // Only the local, privileged renderer origin may navigate internally.
        void win.loadURL(target.toString());
      } else if (target.protocol === 'https:' || target.protocol === 'http:') {
        void shell.openExternal(target.toString());
      }
    } catch {}
    return { action: 'deny' };
  });
  win.webContents.on('will-navigate', (event, url) => {
    try {
      const target = new URL(url);
      if (target.protocol === 'nelvi:' && target.hostname === 'app') return;
      if (target.protocol === 'https:' || target.protocol === 'http:') {
        void shell.openExternal(target.toString());
      }
    } catch {}
    event.preventDefault();
  });
  if (process.platform === 'darwin') {
    win.webContents.on('dom-ready', () => {
      void win.webContents.insertCSS(MACOS_INTEGRATED_CHROME).catch(() => {});
    });
  }
  win.once('ready-to-show', () => win.show());
  void win.loadURL(remoteWorkspace
    ? 'nelvi://app/'
    : `nelvi://app/index.html?v=${encodeURIComponent(String(config.version || 'dev'))}`);
}

app.whenReady().then(async () => {
  await invalidateRendererCacheForBuild();
  registerIpc();
  registerProtocol();
  createWindow();
  app.on('activate', () => { if (BrowserWindow.getAllWindows().length === 0) createWindow(); });
});
app.on('window-all-closed', () => { if (process.platform !== 'darwin') app.quit(); });
