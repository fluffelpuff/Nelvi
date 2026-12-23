import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
const read = file => readFileSync(file, 'utf8');
const css = read('frontend/src/app/apps/nexa/styles/nelvi-nexa-window-frame.scss');
const terminal = read('apps/terminal/ui/terminal.nxsh');

test('fullscreen content uses normal Shell chrome instead of overlaying the terminal', () => {
  assert.match(terminal, /<page layout="fill" chrome="standard" /);
  assert.match(css, /\.nx-page\.is-fill[^{}]*\{/);
  assert.doesNotMatch(terminal, /chrome="seamless"/);
});
