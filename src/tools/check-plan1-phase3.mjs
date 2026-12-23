// System Surface integration contract: programmatic boundaries, not a visual UI gate.
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {checkSource} from './check-no-frames.mjs';
const read = f => readFileSync(f,'utf8');
const tpl='frontend/src/app/shell/system-surface/nelvi-system-surface-host.component.html';
const host=read('frontend/src/app/shell/system-surface/nelvi-system-surface-host.component.ts');
const html=read(tpl);
const runtime=read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
const appWindow=read('frontend/src/app/apps/runtime/nelvi-app-window.component.ts');
const core=read('backend/internal/server/system_surfaces.go');
const bridge=read('frontend/src/app/apps/nexa/nelvi-nexa-bridge.ts');
const nginx=read('../docker/frontend/nginx.conf');
const headers=read('../docker/frontend/security-headers.conf');
assert.equal(checkSource(html,tpl).length,0);
assert.equal((html.match(/<iframe\b/g)||[]).length,1);
assert.match(html,/sandbox="allow-scripts allow-forms allow-same-origin"/);
assert.doesNotMatch(html,/\ssrcdoc\s*=/i);
assert.match(host,/system\.surfaces\.open/);
assert.match(host,/system\.surfaces\.renew/);
assert.match(host,/system\.surfaces\.close/);
assert.match(host,/\.submit\(\)/); // POST one-use bootstrap; no token in URL
assert.match(host,/onSurfaceMessage/);
assert.match(host,/event\.origin!==this\.surfaceOrigin/);
assert.match(host,/event\.source!==this\.surfaceFrame/);
assert.match(host,/msg\['nonce'\]!==this\.nonce/);
assert.match(host,/this\.apps\.registerUnsavedChangesContext/);
assert.match(appWindow,/descriptor\.systemSurface/);
assert.match(appWindow,/<nelvi-system-surface-host/);
assert.match(runtime,/openSystemSurface\(/);
assert.match(runtime,/!window\.systemSurface/); // no stale grant recovery
assert.match(core,/item\.AppID == input\.AppID/); // distribution-provenance binding
assert.match(core,/request\.Context\.AppID != ""/); // shell only
assert.match(bridge,/'nelvi::OpenSystemSurface'/);
assert.match(headers,/frame-src \$nelvi_system_ui_frame_source/);
assert.match(nginx,/map "\$\{NELVI_SYSTEM_UI_HOST\}" \$nelvi_system_ui_frame_source/);
assert.match(nginx,/"surface\.disabled\.invalid" "'none'"/);
assert.match(nginx,/map "\$\{NELVI_SYSTEM_UI_HOST\}" \$nelvi_system_ui_form_sources/);
assert.match(headers,/form-action \$nelvi_system_ui_form_sources/);
assert.ok(checkSource('<iframe src="https://evil.example"></iframe>','apps/example/evil.html').length);
assert.ok(checkSource(html+'<iframe [src]="trustedSurfaceUrl" sandbox></iframe>',tpl).length);
assert.ok(checkSource(headers+' frame-src https://evil.example','../docker/frontend/security-headers.conf').length);
console.log('PASS Plan 1 phase 3: bounded Core-to-Window-to-iframe security and lifecycle');
