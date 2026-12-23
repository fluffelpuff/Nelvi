import assert from 'node:assert/strict';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

const read=path=>readFileSync(new URL('../'+path,import.meta.url),'utf8');

test('managed PTY input streams separately from delegated terminal input',()=>{
  const view=read('frontend/src/app/apps/nexa/nelvi-terminal-view.component.ts');
  assert.match(view,/this\.inputData\.emit\(\{data:entered,complete:/);
  assert.match(view,/if\(this\.managed\)this\.sendRaw\(data\)/);
  assert.match(view,/this\.sessionHost\.close\(this\.sessionID\)/);
  const session=read('frontend/src/app/apps/nexa/nelvi-terminal-session.ts');
  assert.match(session,/terminal\.session\.open/);
  assert.match(session,/terminal\.session\.write/);
});

test('three recipes can be built into independent distribution images without switching the live image',()=>{
  const result=spawnSync(process.execPath,['tools/build-image-distribution.mjs','--all','--dry-run','--output','build/variants'],{
    cwd:new URL('..',import.meta.url),encoding:'utf8'
  });
  assert.equal(result.status,0,result.stderr);
  for(const name of ['nelvi','nelvi-minimal','nelvi-phase6-smoke'])
    assert.ok(result.stdout.includes(`build/variants/${name}/image`),name);
  assert.match(result.stdout,/3 separately planned distribution images/);
  assert.doesNotMatch(result.stdout,/^OK\s+image distribution/gm, 'dry-run must not claim it created artifacts');
  const invalid=spawnSync(process.execPath,['tools/build-image-distribution.mjs','--all','--distribution','nelvi'],{
    cwd:new URL('..',import.meta.url),encoding:'utf8'
  });
  assert.notEqual(invalid.status,0,'--all and a single distribution are mutually exclusive');
  assert.match(invalid.stderr,/cannot select a single distribution/);
});
