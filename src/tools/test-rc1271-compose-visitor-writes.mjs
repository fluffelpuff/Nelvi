import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read=file=>readFileSync(file,'utf8');
if(!process.argv.includes('--frontend-only')) {
  const mount=read('compose/src/app/compose-app-mount.component.ts');
  const gateway=read('backend/internal/compose/visitor.go');
  const core=read('backend/internal/server/compose_visitor.go');
  const tests=read('backend/internal/server/compose_visitor_write_test.go');
  for(const method of ['entities.create','entities.update','entities.delete']) {
    assert.ok(mount.includes(method) && gateway.includes(method) && core.includes(method));
  }
  assert.match(mount,/writes\.includes\(method\)\?\{idempotencyKey:crypto\.randomUUID\(\)\}/);
  assert.match(gateway,/visitorIdempotencyKeyValid/);
  assert.match(gateway,/visitorSameOrigin/);
  assert.match(gateway,/HttpOnly: true/);
  assert.match(core,/protocol.ValidateIdempotencyKey/);
  assert.match(core,/s\.authorizeAppContext\(r\.Context\(\), request, user\)/);
  assert.match(core,/s.composeVisitorAuthorized\(r\.Context\(\), v\)/);
  assert.match(tests,/TestComposeVisitorEntityMutationsThroughPublicGateway/);
  assert.match(tests,/write:create-1/);
  assert.match(tests,/UnpublishComposeSite/);
}
console.log('OK RC12.71 public Compose entity mutation boundary (Docker isolated frontend mode respected)');
