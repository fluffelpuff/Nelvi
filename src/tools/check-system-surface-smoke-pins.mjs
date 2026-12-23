import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {readFileSync, existsSync} from 'node:fs';
import {join, resolve} from 'node:path';
const root=resolve(import.meta.dirname,'..');
const dir=join(root,'distributions/nelvi-phase6-smoke');
if (!existsSync(join(dir,'distribution.json'))) throw Error('Phase 6 opt-in staging distribution missing');
const manifest=JSON.parse(readFileSync(join(dir,'distribution.json')));
assert.equal(manifest.id,'nelvi.phase6-smoke');
assert.equal(manifest.systemUiSurfaces?.length,1);
const surface=manifest.systemUiSurfaces[0];
const sha=filename=>createHash('sha256').update(readFileSync(filename)).digest('hex');
const service=join(root,'examples/nservice/system-surface/service-artifacts/org.nelvi.system-surface-smoke.nservice');
const app=join(root,'distributions/nelvi/artifacts/nelvi.admin-center.napp');
assert.equal(surface.serviceId,'org.nelvi.system-surface-smoke');
assert.equal(surface.appId,'nelvi.admin-center');
assert.equal(surface.route,'/ui/');
assert.equal(surface.permission,'nelvi.system.read');
assert.equal(surface.serviceSha256,sha(service));
assert.equal(surface.appSha256,sha(app));
assert.equal(sha(join(dir,surface.serviceArtifactPath)),sha(service));
assert.equal(sha(join(dir,surface.appArtifactPath)),sha(app));
for (const artifactPath of [surface.serviceArtifactPath,surface.appArtifactPath]) {
  const entry=manifest.artifacts.find(item=>item.path===artifactPath);
  assert.ok(entry?.policy?.required && entry.policy.managed && !entry.policy.removable && !entry.policy.disableable && !entry.policy.replaceable);
}
const official=JSON.parse(readFileSync(join(root,'distributions/nelvi/distribution.json')));
assert.ok(!official.systemUiSurfaces?.some(item=>item.serviceId===surface.serviceId),'Smoke privilege leaked into the official Nelvi distribution');
console.log('PASS Phase 6: immutable staging surface pins agree with exact NAR bytes; normal distribution remains unprivileged');
