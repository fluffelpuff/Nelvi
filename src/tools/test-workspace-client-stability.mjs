import { readFileSync } from 'node:fs';
import assert from 'node:assert/strict';

// Frontend source-scope regression: works inside the isolated Docker frontend
// copy (no Go backend, no TypeScript global installation, no npm packages).
const read = path => readFileSync(path, 'utf8');
const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');
const boot = read('frontend/src/app/shell/boot/nelvi-boot-screen.component.ts');
const html = read('frontend/src/app/shell/boot/nelvi-boot-screen.component.html');
const locale = read('frontend/src/app/core/nelvi-locale.service.ts');

function verify(workspaceRuntime, bootComponent, template) {
  // Temporary recovery/RPC failure after an authenticated handshake MUST NOT
  // revoke a valid login or drop the in-memory unsaved changes coordinator.
  const connected = workspaceRuntime.match(/private async applyReconnectedWelcome\([^]*?\n  }\n\n  hasReconnectableSession\(/)?.[0] ?? '';
  const onError = connected.match(/catch \(error\) \{([^]*?)\n    \} finally/)?.[1] ?? '';
  assert.ok(onError.includes('workspacePresentationReady.set(false)'), 'failed reconnect must hide the stale desktop');
  assert.ok(onError.includes('error.set(this.message(error))'), 'reconnect error must surface to user');
  assert.ok(!onError.includes('clearLocalSession'), 'transient reconnect failure must not clear credentials');
  assert.ok(!onError.includes('recovery.reset'), 'transient reconnect failure must not erase pending recovery');
  assert.ok(workspaceRuntime.includes('retryWorkspaceConnection()'), 'authenticated recovery must be retryable');
  assert.ok(workspaceRuntime.includes('if (welcome?.session.authenticated && this.sessionToken)'), 'retry must reuse an authenticated welcome');
  assert.ok(bootComponent.includes('retryWorkspaceConnection()'), 'reconnect button must not restart the whole login flow');
  assert.ok(template.includes('runtime.hasReconnectableSession()'), 'authenticated reconnect failure must be visible on boot screen');

  // A restore selection must be revalidated after asynchronous list RPCs,
  // logout, org switch, another client's claim or lease expiration.
  assert.ok(workspaceRuntime.includes('refreshWorkspaceRestoreOptions(): Promise<void>'), 'restore list refresh API missing');
  assert.ok(workspaceRuntime.includes('this.organization()?.id !== organizationId'), 'out-of-org refresh must be discarded');
  assert.ok(workspaceRuntime.includes('this.websocket.workspaceLease()'), 'refresh must not clobber a newly attached workspace');
  assert.ok(workspaceRuntime.includes("'WORKSPACE_LEASE_HELD', 'WORKSPACE_LEASE_LOST', 'WORKSPACE_NOT_FOUND', 'WORKSPACE_ENDED'"), 'restore conflict refresh missing');
  assert.ok(bootComponent.includes('},30_000)'), 'lease state must be refreshed every 30 seconds while restore picker visible');
  assert.ok(bootComponent.includes('ngOnDestroy():void') && bootComponent.includes('clearInterval(this.restoreRefreshTimer)'), 'restore timer must be torn down');
  assert.ok(template.includes('boot.refreshSessions') && template.includes('refreshWorkspaceSessions()'), 'manual restore refresh missing');
  // RC12.115: a locked active session is intentionally selectable for explicit
  // takeover. It must never go through the ordinary recoverable-session path.
  assert.ok(template.includes('[disabled]="submitting"') && template.includes('session.locked?takeoverWorkspace(session.id):continueWorkspace(session.id)'), 'active locked sessions must offer takeover, not normal restore');
  assert.ok(bootComponent.includes('async takeoverWorkspace('), 'locked session needs a dedicated takeover handler');
  assert.ok(workspaceRuntime.includes('option.recoverable && !option.locked'), 'ordinary restore must reject locked sessions');
  assert.ok(workspaceRuntime.includes("'workspace.session.takeover'"), 'takeover must use dedicated Core method');
}
verify(runtime, boot, html);
assert.equal((locale.match(/'boot\.refreshSessions':/g) || []).length, 2, 'de/en restore UI localization missing');
assert.ok(locale.includes("'errors.sessionRefresh':'Die Sitzungen konnten nicht aktualisiert werden.'") && locale.includes("'errors.sessionRefresh':'Could not refresh sessions.'"), 'de/en refresh error translation missing');
// Negative fixture: the contract must actually reject old destructive reconnect
// and unguarded stale-organization responses, not merely find one keyword.
assert.throws(() => verify(runtime.replace('this.workspacePresentationReady.set(false);\n      this.error.set(this.message(error));\n    } finally', 'this.workspacePresentationReady.set(false);\n      await this.clearLocalSession();\n      this.error.set(this.message(error));\n    } finally'), boot, html), /must not clear credentials/);
assert.throws(() => verify(runtime.replace('this.organization()?.id !== organizationId', 'false'), boot, html), /out-of-org refresh/);
// Regression: a locked session must never accidentally use ordinary attach.
assert.throws(() => verify(runtime, boot, html.replace('session.locked?takeoverWorkspace(session.id):continueWorkspace(session.id)', 'continueWorkspace(session.id)')), /must offer takeover/);
assert.throws(() => verify(runtime.replace('option.recoverable && !option.locked', 'option.recoverable'), boot, html), /ordinary restore must reject locked/);
console.log('OK Nelvi workspace client stability: reconnect preserves auth, restore list updates, race guards, locales and mutation tests');
