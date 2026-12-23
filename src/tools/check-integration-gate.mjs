import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

const read = name => readFileSync(name, 'utf8');
const workflow = read('../.github/workflows/nelvi-integration-gate.yml');
const smoke = read('tools/check-compose-health.py');
const ndk = read('tools/check-ndk-end-to-end.py');
const packageJSON = JSON.parse(read('package.json'));
function verifyGate(text) {
  for (const required of [
    'npm ci --no-audit --no-fund',
    'npm run build:distribution-artifacts',
    'npm run build:distribution',
    'npm run check:frontend:production',
    'npm run check:contracts',
    'sudo env "PATH=$PATH" bash host/tools/test-native-host-egress.sh',
    'bash deploy/ci/production-stack.sh',
    'go test -C src/backend ./...',
    'go vet -C src/backend ./...',
    'go test -C ndk ./...',
    'TestNDKArtifactCoreLifecycle',
    'TestRuntimeIndexFailsClosedOnDamagedEnabledPackage',
    'TestSourceBuiltNAPPInstallLaunchResourcesAndRemove',
    './nelvi.sh install --instance integration',
    'check-compose-health.py --project nelvi-integration',
    'check-compose-public-browser.mjs --url http://localhost:4300/',
    'check-production-integration.mjs',
    'check-ndk-end-to-end.py --binary ./ndk-smoke',
    ' rm -f "$NELVI_CI_OUTER_ID"',
    'if: always()',
  ]) {
    assert.ok(text.includes(required), `mandatory integration gate missing: ${required}`);
  }
  assert.doesNotMatch(text, /continue-on-error:\s*true|\|\|\s*true|\|\|\s*:/,
    'integration gate cannot swallow mandatory failures');
}
// Positive and negative cases protect the gate from becoming an inert checklist.
verifyGate(workflow);
assert.throws(() => verifyGate(workflow.replace("bash host/tools/test-native-host-egress.sh", "bash host/tools/missing-firewall-test.sh")),
  /mandatory integration gate missing/);
assert.throws(() => verifyGate(workflow.replace("bash deploy/ci/production-stack.sh", "bash deploy/ci/missing-persistence.sh")),
  /mandatory integration gate missing/);
assert.throws(() => verifyGate(workflow.replace('./nelvi.sh install --instance integration', './nelvi.sh missing --instance integration')),
  /mandatory integration gate missing/);
assert.throws(() => verifyGate(workflow.replace('check-production-integration.mjs', 'missing-workspace-probe.mjs')),
  /mandatory integration gate missing/);
assert.throws(() => verifyGate(workflow.replace('check-compose-health.py --project', 'missing-smoke.py --project')),
  /mandatory integration gate missing/);
assert.throws(() => verifyGate(workflow.replace('check-compose-public-browser.mjs --url', 'missing-browser-check.mjs --url')),
  /mandatory integration gate missing/);
assert.throws(() => verifyGate(workflow.replace('TestNDKArtifactCoreLifecycle', 'TestMissingLifecycle')),
  /mandatory integration gate missing/);
assert.throws(() => verifyGate(workflow.replace('run: cd src && npm run check:frontend:production',
  'continue-on-error: true\n        run: cd src && npm run check:frontend:production')),
  /cannot swallow/);
for (const required of ['nelvi-core', 'nelvi-file-service', '/health/ready',
  '/_nelvi/internal/status', 'status != 404', 'payload.get("status") != "ready"', 'websocket_handshake(port)', '"status": "failed"', '"status"] == "passed"']) {
  assert.ok(smoke.includes(required), `HTTP smoke check missing: ${required}`);
}
for (const required of ['"create"', '"validate"', '"build"', '"inspect"',
  '"compatibility"', '.napp', 'stat().st_size']) {
  assert.ok(ndk.includes(required), `NDK end-to-end gate missing: ${required}`);
}
assert.ok(packageJSON.scripts['check:contracts'].includes('check-integration-gate.mjs'),
  'integration gate must remain part of the project contract suite');
console.log('OK Nelvi integration gate contract: production Angular, Docker startup, live HTTP, NDK and negative tests mandatory');
