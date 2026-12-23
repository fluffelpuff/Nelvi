// Pure assertions used by the real Chrome/CDP integration probe and offline regression tests.
// Browser assertions NEVER substitute for the actual running-stack probe.
import assert from 'node:assert/strict';

export const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 768, height: 900 },
  { width: 390, height: 844 },
];

export function assertLocalTarget(raw) {
  const target = new URL(raw);
  assert.equal(target.protocol, 'http:', 'browser integration requires an isolated HTTP test stack');
  assert.ok(['localhost', '127.0.0.1'].includes(target.hostname), 'browser integration is loopback only');
  assert.equal(target.pathname, '/', 'browser integration tests the real root entrypoint');
  assert.equal(target.search, '', 'browser integration URL cannot contain query parameters');
  assert.equal(target.hash, '', 'browser integration URL cannot contain a fragment');
  assert.equal(target.username, '', 'credentials in URL are prohibited');
  assert.equal(target.password, '', 'credentials in URL are prohibited');
  return target.origin + '/';
}

export function verifyBootState(state, expectedVersion) {
  assert.equal(state.version, expectedVersion, 'compiled Angular version differs from the shipped release');
  assert.equal(state.documentVersion, expectedVersion, 'HTML meta version differs from compiled Angular');
  assert.ok(state.angularReady, 'Angular has not rendered its real login/setup screen');
  assert.ok(state.hasForm, 'fresh deployment must expose login or first-time setup form');
  assert.ok(state.hasPasswordField, 'authentication screen has no password field');
  assert.ok(state.hasSubmit, 'authentication screen has no submit button');
  assert.equal(state.hasRuntimeFailure, false, 'frontend is showing an application failure');
  assert.ok(state.scrollWidth <= state.viewportWidth + 2,
    `horizontal body overflow at ${state.viewportWidth}px (${state.scrollWidth}px)`);
  assert.ok(state.formBounds && state.formBounds.width > 100,
    'login/setup panel is not measurable');
  assert.ok(state.formBounds.left >= -2 && state.formBounds.right <= state.viewportWidth + 2,
    'login/setup panel is clipped outside viewport');
}

export function assertBrowserDiagnostics(exceptions, failedAssets) {
  assert.deepEqual(exceptions, [], `uncaught browser exceptions: ${exceptions.join('; ')}`);
  assert.deepEqual(failedAssets, [], `failed production JS/CSS assets: ${failedAssets.join('; ')}`);
}
