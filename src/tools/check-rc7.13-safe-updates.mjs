import fs from 'node:fs';

const read = file => fs.readFileSync(file, 'utf8');
const must = (condition, message) => { if (!condition) throw new Error(message); };

const pwa = read('frontend/src/app/core/nelvi-pwa-update.service.ts');
const orchestrator = read('frontend/src/app/core/nelvi-update-orchestrator.service.ts');
const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');
const appHtml = read('frontend/src/app/app.component.html');
const pkg = JSON.parse(read('package.json'));
const ngsw = JSON.parse(read('ngsw-config.json'));

must(pwa.includes('activatePreparedUpdate(expectedHash?: string)'), 'RC7.13: PWA service must expose guarded activation primitive');
must(pwa.includes('this.swUpdate.activateUpdate()'), 'RC7.13: Angular prepared update must be activated explicitly');
must(!pwa.includes('window.location.reload'), 'RC7.13: raw PWA service must never reload by itself');
must(pwa.includes("nelvi?.updatePolicy === 'critical' ? 'critical' : 'normal'"), 'RC7.13: normal/critical metadata policy missing');

must(orchestrator.includes("kind: critical ? 'critical-update' : 'reload'"), 'RC7.13: critical updates must pass central destructive-action guard');
must(orchestrator.includes("flushRecovery: 'always'"), 'RC7.13: update path must require full recovery barrier');
must(orchestrator.includes('await this.pwa.activatePreparedUpdate(update.hash)'), 'RC7.13: activation must occur only in safe update orchestrator');
must(orchestrator.indexOf('await this.destructive.guard') < orchestrator.indexOf('await this.pwa.activatePreparedUpdate(update.hash)'), 'RC7.13: checkpoint/dirty guard must run before SW activation');
must(orchestrator.includes('this.destructive.allowNextUnload()'), 'RC7.13: controlled update reload must bypass only the already-completed unload guard');
must(orchestrator.includes('window.location.reload()'), 'RC7.13: successful activation must be followed immediately by reload');
must(orchestrator.includes('if (!activated) throw new Error'), 'RC7.13: failed activation must not reload');
must(orchestrator.includes('return this.destructive.reloadPage()'), 'RC7.13: regular reload must keep existing safe checkpoint path');

must(runtime.includes('return this.updates.reloadPage()'), 'RC7.13: controlled runtime reload must consume prepared normal updates');
must(!appHtml.includes('<nelvi-update-notice>'), 'Manual update notice must not be mounted');
must(orchestrator.includes('async ensureLatestBeforeDesktop()'), 'Preboot version gate missing');
must(orchestrator.includes("fetch('/nelvi-frontend-version.json?check='"), 'Live frontend version must be checked before desktop');
must(pkg.scripts?.['pwa:policy:normal'] && pkg.scripts?.['pwa:policy:critical'], 'RC7.13: release tooling must support explicit normal/critical PWA policy');
must(['normal','critical'].includes(ngsw.appData?.nelvi?.updatePolicy), 'RC7.13: ngsw policy metadata invalid');

console.log('RC7.13 safe PWA update contracts: OK');
