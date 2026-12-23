#!/usr/bin/env node
// A build reservation must never imply Stable; promotion requires a completed,
// registered, verified build and an explicit expected-current and actor.
import assert from 'node:assert/strict';
import {mkdtempSync,rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {showRelease,changeStable,channelDocument} from './nelvi-release-registry.mjs';
const dir=mkdtempSync(join(tmpdir(),'nelvi-release-management-'));
try {
  const state=await showRelease({registryDir:dir});
  assert.equal(state.currentStable,null);
  assert.equal(state.events.length,0);
  const channel=channelDocument(state);
  assert.equal(channel.version,null);
  assert.deepEqual(channel.images,[]);
  await assert.rejects(changeStable({registryDir:dir,action:'promote',version:'26.11.0.2611124',actor:'developer',expected:'none'}));
  assert.equal((await showRelease({registryDir:dir})).currentStable,null);
  await assert.rejects(changeStable({registryDir:dir,action:'promote',version:'26.11.0.2611124',actor:'developer'}));
  assert.equal((await showRelease({registryDir:dir})).events.length,0);
} finally {rmSync(dir,{recursive:true,force:true});}
console.log('Nelvi Stable channel immutability and release-approval contract OK');
