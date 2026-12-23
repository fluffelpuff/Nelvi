#!/usr/bin/env node
// Source-contract check: maintenance deployments must not force-reload a dirty
// browser or activate an unverified service-worker version.
import {strict as assert} from 'node:assert';
import {readFileSync} from 'node:fs';
const orchestrator=readFileSync('frontend/src/app/core/nelvi-update-orchestrator.service.ts','utf8');
const desktop=readFileSync('frontend/src/app/app.component.ts','utf8');
const runtime=readFileSync('frontend/src/app/core/nelvi-runtime.service.ts','utf8');
const monitor=orchestrator.slice(orchestrator.indexOf('async checkDeployedFrontendVersion'),
  orchestrator.indexOf('/** User-triggered installation'));
assert(monitor.includes("await this.readPublishedVersion()"));
assert(orchestrator.includes("cache: 'no-store'"));
assert(orchestrator.includes("'ngsw-bypass': 'true'"));
assert(monitor.includes("this.waitForPrepared(target"));
assert(monitor.includes("prepared.version === target"));
assert(monitor.includes("await this.networkReleaseURL(target)"));
assert(monitor.includes('await this.destructive.guard('));
assert(monitor.includes("flushRecovery:'always'"));
assert(monitor.includes('this.declinedDeployedVersion = target'));
assert(monitor.includes('this.destructive.allowNextUnload()'));
assert(desktop.includes('startDeployedVersionMonitor()'));
assert(desktop.includes('stopDeployedVersionMonitor()'));
const reconnect=runtime.slice(runtime.indexOf('private async applyReconnectedWelcome'),
  runtime.indexOf('hasReconnectableSession'));
assert(reconnect.includes('await this.updates.checkDeployedFrontendVersion()'));
assert(!reconnect.includes('ensureCompatibleBeforeDesktop('));
console.log('OK guarded frontend revision monitor, PWA hash validation and reconnect safety');
