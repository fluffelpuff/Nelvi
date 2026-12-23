import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.8 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');
const models = read('frontend/src/app/core/nelvi-workspace.models.ts');
const boot = read('frontend/src/app/shell/boot/nelvi-boot-screen.component.html');
const appRuntime = read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
const workspace = read('frontend/src/app/shell/workspace/nelvi-workspace.component.ts');
const server = read('backend/internal/server/workspace_sessions.go');
const methods = read('backend/internal/server/method_registry.go');

expect(models.includes('export interface NelviWorkspaceRestoreOption'), 'restore option frontend contract missing');
expect(methods.includes('workspace.session.restore-options'), 'restore-options method is not registered');
expect(server.includes('case "workspace.session.restore-options"'), 'restore-options server dispatch missing');
expect(server.includes('session.HasActiveLeaseAt(now)'), 'active leases are not identified server-side');
expect(server.includes('Recoverable: !active'), 'recoverability is not derived from lease ownership');
expect(runtime.includes('workspaceRestoreSelectionRequired'), 'runtime restore-selection state missing');
expect(runtime.includes("'workspace.session.restore-options'"), 'runtime does not query restore options');
expect(runtime.includes("'workspace.session.attach', {sessionId: id}"), 'resume does not attach the selected durable workspace');
expect(runtime.includes("'workspace.session.create'"), 'new-session path missing');
expect(!runtime.includes('forceTakeover') && !runtime.includes('takeover: true'), 'force takeover must not exist');
expect(boot.includes("runtime.locale.t('boot.restoreTitle')"), 'localized session restore UI missing');
expect(boot.includes('session.locked?takeoverWorkspace(session.id):continueWorkspace(session.id)'), 'locked session must take the explicit takeover path');
expect(boot.includes("runtime.locale.t('boot.closeAndStart')"), 'localized new-session alternative missing');

expect(appRuntime.includes('async restoreRecoveredWorkspace()'), 'AppRuntime workspace reconstruction missing');
expect(appRuntime.includes('this.recoveredWindowRegistry()'), 'AppRuntime does not consume durable app-window registry');
expect(appRuntime.includes('deferInitialWindows:true'), 'restore can accidentally open fresh initial windows');
expect(appRuntime.includes('suppressRecoveryChange:true'), 'hydration is being written back as a new change');
expect(appRuntime.includes('windowId:id'), 'stable window ids are not restored');
expect(appRuntime.includes('instanceId,createdAt'), 'stable AppInstance identity is not restored');
expect(appRuntime.includes("lifecycle:this.windows().some(window=>window.instanceId===instanceId)?'active':'background'"), 'restored AppInstance lifecycle is not finalized');
expect(workspace.includes('await this.appRuntime.refresh(); await this.appRuntime.restoreRecoveredWorkspace();'), 'workspace does not restore apps after catalog load');
expect(!workspace.includes('terminalWindows'), 'retired terminal-specific workspace recovery path is still active');
expect(read('backend/internal/coreapps/registry/registry.go').includes('nelvi.terminal'), 'Terminal must use the regular embedded NAPP recovery path');
expect(workspace.includes('this.appRuntime.reset();'), 'workspace teardown leaks managed app state across sessions');
// The runtime has a separate maintenance countdown timer; recoverable app state itself must not poll.
expect(!appRuntime.includes('setInterval('), 'app window restoration must remain event/deadline driven');

console.log('RC7.8 session restore contract OK');
