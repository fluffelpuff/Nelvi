import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
const read = file => readFileSync(file, 'utf8');
const workflow = read('../.github/workflows/nelvi-integration-gate.yml');
const browser = read('tools/check-compose-public-browser.mjs');
const health = read('tools/check-compose-health.py');
const packageJson = JSON.parse(read('package.json'));

function verifyIntegrationGate(source) {
  for (const required of [
    "node-version: '24'", 'check-compose-health.py --project nelvi-integration',
    'node src/tools/check-production-integration.mjs', 'node src/tools/check-compose-public-browser.mjs --url http://localhost:4300/',
    './nelvi.sh install --instance integration',
    'rm -f "$NELVI_CI_OUTER_ID"',
  ]) assert.ok(source.includes(required), `RC11.12 integration gate missing: ${required}`);
  assert.doesNotMatch(source, /continue-on-error:\s*true|\|\|\s*true/, 'integration tests must fail closed');
}
verifyIntegrationGate(workflow);
assert.throws(() => verifyIntegrationGate(workflow.replace('check-compose-public-browser.mjs --url', 'check-mock-browser.mjs --url')), /gate missing/);
assert.throws(() => verifyIntegrationGate(workflow.replace('run: node src\/tools\/check-compose-public-browser.mjs', 'continue-on-error: true\n        run: node src/tools/check-compose-public-browser.mjs')), /fail closed/);
for (const value of ['assertComposeBrowserTarget', 'assertComposePage', 'assertComposeDiagnostics',
  'Network.responseReceived', 'Runtime.exceptionThrown', 'Network.setBypassServiceWorker',
  'Page.navigate', 'DevToolsActivePort']) assert.ok(browser.includes(value), `browser check missing ${value}`);
for (const value of ['check_security_headers(root_headers)', 'untrusted_headers.get("Access-Control-Allow-Origin")',
  'check_security_headers(blocked_headers)', 'websocket_handshake(port)']) assert.ok(health.includes(value));
assert.ok(packageJson.scripts['check:contracts'].includes('check:rc1112'), 'RC11.12 is not required by contracts');
assert.ok(workflow.includes('check-production-integration.mjs'));
console.log('PASS RC11.12 actual Angular live-browser and gateway security regression gates (including negative mutations)');
