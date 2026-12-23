import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { execFileSync } from 'node:child_process';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const frontendOnly = process.argv.includes('--frontend-only');

for (const removed of ['php', 'scanner', 'composer.json']) {
  if (existsSync(removed)) fail(`${removed} must not exist in Nelvi base`);
}
ok('PHP backend and legacy scanner are absent');

const menu = read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.html');
const menuTs = read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.ts');
if (!menu.includes('Terminal')) fail('start menu missing Terminal shell tool');
if (!menuTs.includes('this.apps.apps()') || !menuTs.includes('availableCategories()') || !menuTs.includes('favorites()') || !menuTs.includes('recent()')) fail('start menu does not render the app catalog through the scalable launcher');
for (const forbidden of ['Tickets', 'Vorgänge', 'Geräteverzeichnis', 'Schulen', 'Nutzerportal', 'Relution', 'Zammad']) {
  if (menu.includes(forbidden)) fail(`legacy domain menu entry still present: ${forbidden}`);
}
if (!frontendOnly) {
  const coreRegistry = read('backend/internal/registry/core.go');
  for (const forbidden of ['Tickets', 'Vorgänge', 'Geräteverzeichnis', 'Schulen', 'Nutzerportal', 'Relution', 'Zammad']) {
    if (coreRegistry.includes(`Name: "${forbidden}"`)) fail(`legacy domain menu entry still present in Core registry: ${forbidden}`);
  }
}
ok('only Nelvi shell tools and catalog-driven apps remain in the scalable start menu');

const frontendFiles = [];
const walk = dir => {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    const stat = statSync(path);
    if (stat.isDirectory()) walk(path); else frontendFiles.push(path);
  }
};
walk('frontend/src');
const frontendSource = frontendFiles.filter(file => /\.(ts|html)$/.test(file)).map(read).join('\n');
if (/api\.php/.test(frontendSource)) fail('frontend contains legacy HTTP API communication');
if (!frontendSource.includes('new WebSocket(')) fail('frontend WebSocket control plane missing');
// Besides the File Service client, only these same-origin requests exist: the web
// session cookie, the service worker state and the published release manifests.
const scopedFetches = {
  'nelvi-client-platform.service.ts': ["fetch(this.serverHttpUrl('/_nelvi/auth/web-session')"],
  'nelvi-startup-diagnostics.ts': ["fetch('/ngsw/state'"],
  'nelvi-update-orchestrator.service.ts': ["fetch('/nelvi-frontend-version.json?check='", "fetch('/ngsw.json?check='"]
};
for (const file of frontendFiles.filter(file => file.endsWith('.ts'))) {
  if (file.endsWith('frontend/src/app/core/nelvi-core-api.service.ts')) continue;
  // The local NDK preview has no Core; it asks the ndk process for the program.
  if (file.endsWith('frontend/src/ndk-preview/main.ts')) continue;
  let source = read(file);
  for (const [name, calls] of Object.entries(scopedFetches)) {
    if (file.endsWith(`frontend/src/app/core/${name}`)) for (const call of calls) source = source.replaceAll(call, '');
  }
  if (/\bfetch\s*\(/.test(source)) fail(`HTTP data-plane fetch outside core File Service client: ${file}`);
}
// OAuth2 browser binding is required before opening the WebSocket. It is an
// explicitly scoped browser-origin HTTP endpoint, not an alternative data plane.
const runtimeSource = read('frontend/src/app/core/nelvi-runtime.service.ts');
const coreApiSource = read('frontend/src/app/core/nelvi-core-api.service.ts');
if (!runtimeSource.includes('await this.core.initializeOAuthBrowserBinding()') ||
    runtimeSource.indexOf('await this.core.initializeOAuthBrowserBinding()') > runtimeSource.indexOf('await this.websocket.connect()'))
  fail('OAuth browser binding must be established via Core API before connecting WebSocket');
if (!/async initializeOAuthBrowserBinding\(\): Promise<void> \{[\s\S]*?fetch\('\/_nelvi\/oauth\/browser', \{ credentials: 'same-origin', cache: 'no-store' \}\)/.test(coreApiSource))
  fail('Core API must retain the same-origin, no-store OAuth browser-binding request');
ok('OAuth browser binding uses centralized Core API before WebSocket connection');
ok('frontend uses WebSocket control plane and isolates HTTP transfer to the File Service data plane');

if (existsSync('frontend/public/blsa-desktop-logo.svg')) fail('legacy desktop background asset still exists');
if (read('frontend/src/app/shell/workspace/nelvi-workspace.component.html').includes('<img')) fail('desktop background must not be a DOM image');
if (existsSync('frontend/public/wallpapers')) fail('legacy raster wallpaper assets must not be shipped');
const wallpaperCatalog=read('frontend/src/app/core/nelvi-wallpapers.ts'); if (!wallpaperCatalog.includes('nelviWallpaperImage') || [...wallpaperCatalog.matchAll(/nameKey:'wallpaper\./g)].length < 15) fail('local procedural wallpaper catalog is incomplete');
const shellStyle=read('frontend/src/app/app.component.scss'); if (!shellStyle.includes('--nelvi-wallpaper-color') || !shellStyle.includes('--nelvi-wallpaper-accent') || !shellStyle.includes('background-image:var(--nelvi-wallpaper-image)')) fail('theme-aware procedural wallpaper colors are not wired into shell styling');
ok('Nelvi desktop wallpaper is procedural, local and shell-owned');

const allProjectText = frontendFiles.filter(file => /\.(ts|html|scss)$/.test(file)).map(read).join('\n');
if (/\bKIRA\b/.test(allProjectText)) fail('visible/source Nelvi frontend still contains KIRA branding');
ok('frontend is branded Nelvi');

if (!frontendOnly) {
  execFileSync('go', ['test', './...'], { cwd: 'backend', stdio: 'inherit' });
  ok('Go backend tests/build packages pass');
  const backend = read('backend/internal/server/server.go');
  if (!backend.includes('mux.HandleFunc("/ws"')) fail('Go WebSocket endpoint missing');
  if (/api\/|\/api\b/.test(backend)) fail('Go backend exposes REST/API paths');
  if (!backend.includes('protocol.Name')) fail('NELVI Protocol v1 is not wired into Go core');
  ok('Go backend exposes NELVI Protocol v1 control plane plus scoped File Service data plane');
  execFileSync('node', ['tools/check-websocket-smoke.mjs'], { stdio: 'inherit' });
}

console.log('\nNelvi BASE CHECK OK');
