#!/usr/bin/env node
import {strict as assert} from 'node:assert';
import {readFileSync,existsSync} from 'node:fs';
import {resolve,join} from 'node:path';
const root=resolve(import.meta.dirname,'../..');
const read=path=>readFileSync(join(root,path),'utf8');
const packageData=JSON.parse(read('deploy/package.json'));
assert.equal(packageData.dependencies['terminal-kit'],'3.1.4');
assert.equal(existsSync(join(root,'deploy/lib/console-frame.mjs')),false,
  'The old standalone ANSI renderer must not be shipped as an alternative');
for(const name of ['deploy-console','build-app-menu']){
  const source=read(`deploy/lib/${name}.mjs`);
  assert(!source.includes('centeredDialog('));
  assert(!source.includes("from 'node:readline'"));
  assert(!source.includes('setRawMode('));
  assert(source.includes('createTuiSession')||source.includes('promptChoice'),`${name} must use the shared TUI`);
}
const session=read('deploy/lib/nelvi-terminal-kit.mjs');
assert(session.includes('new kit.ScreenBuffer('));
assert(session.includes('buffer.draw({delta:true})'));
assert(session.includes('term.grabInput(false)')&&session.includes('term.fullscreen(false)'));
assert(!session.includes('spawn('),'Presentation must not execute host operations');
console.log('OK pinned Terminal-Kit dependency and desktop build presentation only');
