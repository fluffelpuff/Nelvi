import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
const read = file => readFileSync(file, 'utf8');
const server = read('backend/internal/server/server.go');
const handlers = read('backend/internal/server/app_runtime.go');
const resource = read('backend/internal/server/app_resources.go');
const api = read('frontend/src/app/core/nelvi-core-api.service.ts');
const manager = read('frontend/src/app/core/nelvi-app-resource-manager.service.ts');
const transport = read('frontend/src/app/core/nelvi-websocket.service.ts');
const language = read('frontend/src/app/core/nelvi-language-transition.service.ts');
// Programs, locales and assets of apps have exactly one path: the WebSocket.
for (const source of [server, handlers]) {
  assert.doesNotMatch(source, /narAppAssetPrefix|narAppHandler|bundleAppHandler|appAssetPrefix/);
  assert.doesNotMatch(source, /\/_nelvi\/nar\/apps\//);
}
assert.match(resource, /narBrowserResourceAllowed\(doc, resource\)/);
assert.match(resource, /appResourceAuthorizedForUser\(rc\.Context, user, appID\)[\s\S]{0,200}?if !allowed/);
assert.match(api, /this\.ws\.request\('apps\.resources\.get'/);
assert.match(api, /this\.ws\.request\('apps\.resources\.manifest'/);
assert.match(manager, /const ongoing = entry\.pending\.get\(resourceId\)/);
assert.match(manager, /commitPreparedLocales\(prepared/);
assert.match(language, /this\.resources\.prepareLocale\(app\.id,target\)/);
assert.match(language, /this\.dialogs\.beginLanguageUpdate\(apps\.length\)/);
assert.doesNotMatch(transport, /appResourceHeaders|NelviSession/);
console.log('PASS Build 023: no HTTP path for app resources; authorization and WebSocket cache in place');
