import fs from 'node:fs';

const read = file => fs.readFileSync(file, 'utf8');
const expect = (value, message) => { if (!value) throw new Error(`RC8.12 contract failed: ${message}`); };

const version = read('../VERSION').trim();
const locale = read('frontend/src/app/core/nelvi-locale.service.ts');
const app = read('frontend/src/app/app.component.html');
const bootTs = read('frontend/src/app/shell/boot/nelvi-boot-screen.component.ts');
const bootHtml = read('frontend/src/app/shell/boot/nelvi-boot-screen.component.html');
const topbar = read('frontend/src/app/shell/topbar/nelvi-topbar.component.html');
const start = read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.html');
const workspace = read('frontend/src/app/shell/workspace/nelvi-workspace.component.html');
const terminal = read('frontend/src/app/apps/nexa/nelvi-terminal-view.component.ts');
const terminalLocales = read('apps/terminal/locales/de-DE.json')+read('apps/terminal/locales/en-US.json');
const ribbon = read('frontend/src/app/ui/ribbon/nelvi-ribbon.component.html');
const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');
const destructive = read('frontend/src/app/core/nelvi-destructive-action.service.ts');
const orchestrator = read('frontend/src/app/core/nelvi-update-orchestrator.service.ts');
const pwa = read('frontend/src/app/core/nelvi-pwa-update.service.ts');

const current=/^1\.0\.0-rc\.(\d+)\.(\d+)$/.exec(version);
expect(Boolean(current) || /^\d{2}\.\d{2}\.\d+\.\d{6}[1-9]\d*$/.test(version), 'VERSION must be supported');
for (const key of [
  'shell.wait','boot.usernameRequired','errors.sessionExpired','terminal.connected','ribbon.windowActions',
  'update.readyTitle','update.install','destructive.logoutTitle','destructive.saveContinue'
]) {
  expect(locale.includes(`'${key}'`), `locale dictionary must contain ${key}`);
}
expect(locale.includes("'update.readyTitle':'Nelvi update ready'"), 'English shell update copy must be populated');
expect(locale.includes("'destructive.logoutTitle':'Sign out?'"), 'English destructive-action copy must be populated');
expect(locale.includes("'boot.usernameRequired':'Please enter a username.'"), 'English boot validation copy must be populated');

expect(app.includes("runtime.locale.t('shell.wait')"), 'transition overlay must use the locale service');
expect(bootTs.includes("runtime.locale.t('boot.usernameRequired')"), 'boot validation must be localized');
expect(bootHtml.includes("runtime.locale.t('boot.login')"), 'login screen must use locale keys');
expect(topbar.includes("locale.t('topbar.search')"), 'topbar search must be localized');
expect(start.includes("runtime.locale.t('terminal.title')"), 'start-menu terminal entry must be localized');
expect(workspace.includes("locale.t('shell.desktopAria')"), 'workspace accessibility label must be localized');
expect(terminalLocales.includes('terminal.error') && terminalLocales.includes('terminal.banner'), 'Terminal NAPP localized prompts/errors missing');
expect(ribbon.includes("locale.t('ribbon.windowActions')") && ribbon.includes("locale.t('ribbon.moreActions')"), 'ribbon shell chrome must be localized');
expect(runtime.includes("this.locale.t('destructive.logoutTitle')") && runtime.includes("this.locale.t('errors.sessionExpired'"), 'runtime session prompts/errors must be localized');
expect(destructive.includes("this.locale.t('destructive.saveContinue')") && destructive.includes("this.locale.t('common.cancel')"), 'destructive-action dialogs must be localized');
expect(orchestrator.includes("this.locale.t('update.installCriticalTitle')") && orchestrator.includes("this.locale.t('update.activationFailed')"), 'safe-update orchestration must be localized');
expect(pwa.includes("this.locale.t('update.unrecoverableFallback')") && pwa.includes("this.locale.t('update.checkFailed')"), 'PWA update fallbacks must be localized');

const visibleShell = [app, bootTs, bootHtml, topbar, start, workspace, terminal, ribbon, runtime, destructive, orchestrator, pwa].join('\n');
for (const phrase of [
  'Bitte einen Moment warten.', 'Bitte einen Benutzernamen angeben.', 'Nicht verbunden', 'Fensteraktionen',
  'Weitere Ribbon-Aktionen', 'Kritisches Nelvi-Update verfügbar', 'Update installieren', 'Speichern und fortfahren',
  'Organisation wechseln?', 'Sitzung beenden?', 'Unbekannter Fehler'
]) {
  expect(!visibleShell.includes(phrase), `visible Shell/Login source must not hardcode German phrase: ${phrase}`);
}

console.log('RC8.12 Shell/Login multilingual contract OK');
