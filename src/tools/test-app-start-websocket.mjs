import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';

// App resources are delivered only through the authenticated WebSocket resource manager.
const read = name => fs.readFileSync(path.join('frontend/src/app', name), 'utf8');
const api = read('core/nelvi-core-api.service.ts');
const appRuntime = read('apps/runtime/nelvi-app-runtime.service.ts');
const ws = read('core/nelvi-websocket.service.ts');
const manager = read('core/nelvi-app-resource-manager.service.ts');
const assertContains = (source, fragment) => assert.ok(source.includes(fragment), `Missing ${fragment}`);


for (const fragment of [
  'async manifest(appId: string)', 'async resource(appId: string, resourceId: string)',
  'async locale(appId: string, requestedLocale: string)',
  'const ongoing = entry.pending.get(resourceId)', 'await verifiedContent(result, info)',
]) assertContains(manager, fragment);

assertContains(api, "this.ws.request('apps.resources.manifest'");
assertContains(api, "this.ws.request('apps.resources.get'");
assert.doesNotMatch(ws+api, /NelviSession|\/_nelvi\/apps\//);
assert.doesNotMatch(api, /loadAppLocale\s*\(/);
assert.doesNotMatch(appRuntime, /\/_nelvi\/nar\/apps\//);

console.log('PASS Build 021: programs and locales over the shared WebSocket cache; no HTTP path for app resources');
