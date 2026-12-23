import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.10 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const destructive = read('frontend/src/app/core/nelvi-destructive-action.service.ts');
const recovery = read('frontend/src/app/core/nelvi-recovery-state.service.ts');
const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');
const updateOrchestrator = fs.existsSync('frontend/src/app/core/nelvi-update-orchestrator.service.ts') ? read('frontend/src/app/core/nelvi-update-orchestrator.service.ts') : '';
const appRuntime = read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
const appWindow = read('frontend/src/app/apps/runtime/nelvi-app-window.component.ts');
const startMenu = read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.ts');

expect(destructive.includes('export class NelviDestructiveActionService'), 'shared destructive-action coordinator missing');
expect(destructive.includes("'window-close'") && destructive.includes("'app-close'") && destructive.includes("'logout'") && destructive.includes("'reload'") && destructive.includes("'organization-switch'"), 'core destructive action kinds incomplete');
expect(destructive.includes("label: this.locale.t('destructive.saveContinue')"), 'save-and-continue choice missing');
expect(destructive.includes("label: this.locale.t('destructive.discardContinue')"), 'explicit continue-without-domain-save choice missing');
expect(destructive.includes('await this.unsaved.saveAll('), 'central coordinator does not use unsaved save orchestration');
expect(destructive.includes('await this.recovery.flush();'), 'recovery barrier missing from destructive coordinator');
expect(destructive.includes('this.recovery.retryFailed();'), 'failed recovery cannot be explicitly retried before destruction');
expect(destructive.includes("if (this.recovery.syncState() === 'failed')"), 'failed recovery is not fail-closed');
expect(destructive.includes("window.addEventListener('beforeunload'"), 'manual browser reload/close guard missing');
expect(destructive.includes('event.returnValue ='), 'beforeunload does not request native unload confirmation');
expect(!destructive.includes("entry.domain = 'clean'") && !destructive.includes('markClean('), 'destructive coordinator must never fake a domain save');
expect(!destructive.includes('setInterval('), 'destructive coordinator must remain event-driven');

expect(recovery.includes('retryFailed(providerIds?: readonly string[])'), 'recovery retry primitive missing');
expect(recovery.includes("state !== 'failed'"), 'retryFailed does not scope itself to failed providers');

expect(appRuntime.includes('async requestClose(id:string):Promise<boolean>'), 'guarded window close boundary missing');
expect(appRuntime.includes("kind:'window-close'"), 'window close does not use central destructive coordinator');
expect(appRuntime.includes('async requestTerminateInstance(instanceId:string):Promise<boolean>'), 'guarded AppInstance close boundary missing');
expect(appRuntime.includes("kind:'app-close'"), 'AppInstance close does not use central destructive coordinator');
expect(appWindow.includes('this.apps.requestClose(this.descriptor.id)'), 'window chrome bypasses guarded close boundary');

expect(read('frontend/src/app/apps/nexa/nelvi-nexa-app.component.ts').includes('await this.apps.requestClose(descriptor.id)'), 'an app that closes its window bypasses the guarded close boundary');

expect(runtime.includes("kind: 'logout'"), 'logout bypasses central destructive coordinator');
expect(runtime.includes("confirmWhenClean: true"), 'clean logout lost its existing explicit confirmation');
expect(runtime.includes("flushRecovery: 'always'"), 'workspace-wide actions do not require recovery flush');
expect(runtime.includes("kind: 'organization-switch'"), 'organization switch bypasses destructive coordinator');
expect(
  runtime.includes('async reload(): Promise<boolean> { return this.destructive.reloadPage(); }') || (
    runtime.includes('async reload(): Promise<boolean> { return this.updates.reloadPage(); }') && updateOrchestrator.includes('return this.destructive.reloadPage();')
  ),
  'controlled reload entry point missing or no longer reaches the shared destructive-action guard'
);
expect(!startMenu.includes("dialogs.confirmWithOptions(\n      'Abmelden?'"), 'logout still has duplicated caller-owned confirmation');


console.log('RC7.10 destructive-action coordinator contract OK');
