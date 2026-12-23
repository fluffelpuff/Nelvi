import { readFileSync } from 'node:fs';
import assert from 'node:assert/strict';
const read = file => readFileSync(file, 'utf8');
for(const app of ['files','settings','performance']) {
  const src=read(`apps/${app}/ui/${app}.nxsh`);
  const match=src.match(/<pane role="content"[^\n]*>/g)||[];
  assert.ok(match.length,`${app}: missing content pane`);
  for (const pane of match) {
    assert.doesNotMatch(pane,/radius-?(?:top|bottom)-?left=/i,`${app}: obsolete left inner corner reintroduced`);
    assert.match(pane,/variant="desktop"/,`${app}: content pane must use the shared desktop pane`);
  }
}
const frame=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-window-frame.scss');
assert.match(frame,/\.nx-page\.is-window-frame > \.nx-split-view > \.nx-pane\.role-content[^{}]*\{[^}]*border-radius:0!important/, 'frame contract must override old managed-app inline radii');
const card=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-sidebar-material.scss');
assert.match(card,/--nelvi-sidebar-card-material/, 'inset glass material must remain intact');
console.log('OK RC10.32 seamless content pane: no left corner cutouts, legacy override, glass card retained');
