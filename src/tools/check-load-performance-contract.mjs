import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = path => readFileSync(path, 'utf8');
const workflow = read('../.github/workflows/nelvi-integration-gate.yml');
const loader = read('tools/measure-compose-load.py');
const store = read('backend/internal/store/organizations.go');
const scaling = read('backend/internal/store/organization_scaling_test.go');
const pkg = JSON.parse(read('package.json'));
function gate(source) {
  for (const text of [
    "-bench '^BenchmarkOrganizationList$'",
    'measure-compose-load.py --project nelvi-integration --port 18080',
    '--http-requests 160 --ws-connections 24 --concurrency 8',
    'path: compose-load-report.json',
    'name: compose-load-report',
    'if: always()',
  ]) assert.ok(source.includes(text), `missing mandatory performance gate: ${text}`);
  assert.doesNotMatch(source, /continue-on-error:\s*true|\|\|\s*true/, 'load tests must not be allowed to silently fail');
}
gate(workflow);
assert.throws(() => gate(workflow.replace('measure-compose-load.py --project', 'missing-load.py --project')), /mandatory performance gate/);
assert.throws(() => gate(workflow.replace('path: compose-load-report.json', 'path: missing.json')), /mandatory performance gate/);
assert.throws(() => gate(workflow.replace('measure-compose-load.py --project', 'measure-compose-load.py --project').replace('run: python3 src/tools/measure-compose-load.py', 'continue-on-error: true\n        run: python3 src/tools/measure-compose-load.py')), /silently fail/);
for (const phrase of ["'127.0.0.1'", 'ThreadPoolExecutor', 'p95_ms', 'Sec-WebSocket-Accept', 'docker_snapshot', 'return 0 if passed else 1', '5000', '64']) {
  assert.ok(loader.includes(phrase), `missing load-tool behavior: ${phrase}`);
}
for (const phrase of ['newOrganizationHierarchy', 'hierarchy.descendants', 'hierarchy.depth']) assert.ok(store.includes(phrase));
assert.ok(scaling.includes('TestOrganizationIndexMatchesLegacyRulesAtScale'));
assert.ok(scaling.includes('BenchmarkOrganizationList'));
assert.ok(pkg.scripts['check:contracts'].includes('check-load-performance-contract.mjs'), 'the performance gate must belong to the full contract suite');
console.log('OK Nelvi bounded load + organization scaling contract (workflow gate and load tool)');
