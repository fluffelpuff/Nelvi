import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const json = p => JSON.parse(read(p));
const fail = message => { throw new Error(`RC7.12 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const pkg = json('package.json');
const lock = json('package-lock.json');
const angular = json('angular.json');
const ngsw = json('ngsw-config.json');
const appConfig = read('frontend/src/app/app.config.ts');
const app = read('frontend/src/app/app.component.ts');
const updates = read('frontend/src/app/core/nelvi-pwa-update.service.ts');
const index = read('frontend/src/index.html');
const manifest = json('frontend/public/manifest.webmanifest');
const server = read('backend/internal/server/server.go');

expect(pkg.dependencies?.['@angular/service-worker'], '@angular/service-worker dependency missing');
expect(lock.packages?.['node_modules/@angular/service-worker']?.version === lock.packages?.['node_modules/@angular/core']?.version && !!lock.packages?.['node_modules/@angular/core']?.version, 'service-worker and Angular core must use the same locked Angular version');
expect(angular.projects?.nelvi?.architect?.build?.configurations?.production?.serviceWorker === 'ngsw-config.json', 'production build does not generate Angular service worker');
expect(!angular.projects?.nelvi?.architect?.build?.configurations?.desktop?.serviceWorker, 'desktop build must not generate the web PWA service worker');
expect(ngsw.index === '/index.html', 'service worker app shell index missing');
expect(ngsw.appData?.nelvi?.version === read('../VERSION').trim(), 'service worker version metadata must match the canonical Nelvi build version');
expect(['normal','critical'].includes(ngsw.appData?.nelvi?.updatePolicy), 'PWA update policy metadata invalid');
expect(Array.isArray(ngsw.assetGroups) && ngsw.assetGroups.some(group => group.name === 'nelvi-shell' && group.installMode === 'prefetch'), 'PWA shell is not prefetched');
expect(!JSON.stringify(ngsw).includes('/_nelvi/'), 'dynamic Nelvi Core/App APIs must not be placed in static service-worker asset groups');

expect(appConfig.includes("provideServiceWorker('ngsw-worker.js'"), 'Angular service worker provider missing');
expect(appConfig.includes("registrationStrategy: 'registerImmediately'"), 'PWA registration is not immediate enough for startup update checks');
expect(!appConfig.includes('updateViaCache:'), 'service worker updateViaCache override is not part of the current PWA startup contract');
expect(appConfig.includes('!window.__NELVI_DESKTOP_BRIDGE__'), 'desktop shell is not excluded from web PWA registration');
expect(app.includes('this.updates.start();'), 'PWA update coordinator is not started during shell bootstrap');

expect(updates.includes('MAX_CHECK_INTERVAL_MS = 30 * 60 * 1000'), 'maximum update-check interval is not 30 minutes');
expect(updates.includes("void this.checkNow('startup')"), 'startup update check missing');
expect(updates.includes("void this.checkNow('scheduled')"), 'scheduled update check missing');
expect(updates.includes('this.swUpdate.versionUpdates.subscribe'), 'service-worker version events are not consumed');
expect(updates.includes("case 'VERSION_DETECTED':"), 'background download detection state missing');
expect(updates.includes("case 'VERSION_READY':"), 'prepared-update state missing');
expect(updates.includes("case 'VERSION_INSTALLATION_FAILED':"), 'update installation failure state missing');
expect(updates.includes('this.swUpdate.unrecoverable.subscribe'), 'unrecoverable PWA state is not surfaced');
expect(updates.includes('activatePreparedUpdate(expectedHash?: string)'), 'service-worker update coordinator is missing its prepared activation entry point');
expect(!updates.includes('location.reload') && !updates.includes('location.reload('), 'PWA update coordinator must not reload automatically');
expect(!updates.includes('setInterval('), 'PWA update scheduler must not use an interval loop');
expect(updates.includes('window.setTimeout'), 'PWA max-interval deadline timer missing');

expect(index.includes('manifest.webmanifest'), 'PWA manifest is not linked from index.html');
expect(manifest.display === 'standalone' && Array.isArray(manifest.icons) && manifest.icons.length >= 2, 'installable PWA manifest is incomplete');
expect(fs.existsSync('frontend/public/icons/nelvi-192.png') && fs.existsSync('frontend/public/icons/nelvi-512.png'), 'PWA icons missing');
expect(server.includes('cleanPath == "ngsw.json"') && server.includes('cleanPath == "ngsw-worker.js"'), 'service-worker version-control files are not forced to no-store');

console.log('RC7.12 PWA update foundation contract OK');
