import {readFileSync} from 'node:fs';
import assert from 'node:assert/strict';
const read = relative => readFileSync(relative, 'utf8');
const visitor = read('backend/internal/server/compose_visitor.go');
const model = read('backend/internal/server/core_model.go');
const reliability = read('backend/internal/store/reliability.go');
const record = read('backend/internal/store/store.go');
assert.match(visitor, /visitorScope:\s*&visitorEntityScope\{UserID:\s*user\.ID,\s*AppID:\s*v\.AppID\}/);
assert.match(model, /record\.VisitorOwnerID != rc\.visitorScope\.UserID/);
assert.match(model, /record\.VisitorAppID != rc\.visitorScope\.AppID/);
assert.match(model, /record\.VisitorOwnerID != owner\.UserID/);
assert.match(model, /record\.VisitorAppID != owner\.AppID/);
for(const operation of ['create','update','delete']) {
  const section = model.split(`case "entities.${operation}":`)[1]?.split('\n\tcase ')[0] ?? '';
  assert.match(section,/meta\.VisitorOwnerID = rc\.visitorScope\.UserID/);
  assert.match(section,/meta\.VisitorAppID = rc\.visitorScope\.AppID/);
}
assert.match(reliability, /VisitorOwnerID: meta\.VisitorOwnerID/);
assert.match(reliability, /record\.VisitorOwnerID != meta\.VisitorOwnerID/);
assert.match(reliability, /record\.VisitorAppID != meta\.VisitorAppID/);
assert.match(record, /VisitorOwnerID\s+string\s+`json:"visitorOwnerId,omitempty"`/);
assert.match(record, /VisitorAppID\s+string\s+`json:"visitorAppId,omitempty"`/);
console.log('OK RC12.72: Core-owned per-user/app visitor record isolation, transactional write denial and legacy fail-closed');
