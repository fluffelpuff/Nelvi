#!/usr/bin/env node
// Canonical short date and unpadded sequence, shared reservation and old
// immutable release-ledger preservation (without supporting legacy new builds).
import assert from 'node:assert/strict';
import {mkdtempSync, mkdirSync, rmSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {execFileSync} from 'node:child_process';
import {emitGitBuildResult} from './nelvi-release-registry.mjs';
import {formatVersion,parseVersion,reserveFileBuild,readFileRecord,reserveGitBuild} from './build-version-registry.mjs';
import {npmPackageVersion,compare,assertReleaseHistory} from './check-release-version-contract.mjs';

const day=new Date('2026-11-12T17:45:00Z');
for (const seq of [1,2,3,4,12,192,999,1000,12345]) {
  const expected=`26.11.0.261112${seq}`;
  assert.equal(formatVersion(day,seq),expected);
  assert.deepEqual(parseVersion(expected),{day:'20261112',sequence:seq,revision:0,productSeries:'26.11'});
  assert.equal(npmPackageVersion(expected),`26.11.0+261112${seq}`);
}
assert.equal(formatVersion(day,192,3),'26.11.3.261112192');
assert.ok(compare('26.11.0.261112192','26.11.0.26111212')>0);
assert.ok(compare('26.11.0.2611121000','26.11.0.261112999')>0);
assert.ok(compare('26.11.0.20261112003','26.11.0.2611124')<0);
assert.ok(compare('26.11.0.2611124','26.11.0.20261112003')>0);
assert.ok(compare('26.11.0.26111210000','26.11.0.2611129999')>0);
assert.equal(formatVersion(new Date('2026-11-13T00:00:00Z'),1),'26.11.0.2611131');
for (const invalid of ['26.11.0.20261112003','26.11.0.2611120','26.11.0.26111201',
  '26.11.0.261112003','26.11.0.2602301','26.11.0.2613311','26.13.0.2611124',
  '26.11.0.261112999999999999999999999999']) {
  assert.throws(()=>parseVersion(invalid),undefined,`invalid should fail: ${invalid}`);
}
const maintenanceDay=new Date('2027-01-15T12:00:00Z');
assert.equal(formatVersion(maintenanceDay,3,2,'26.12'),'26.12.2.2701153');
assert.deepEqual(parseVersion('26.12.2.2701153'),{day:'20270115',sequence:3,revision:2,productSeries:'26.12'});
assert.equal(npmPackageVersion('26.12.2.2701153'),'26.12.2+2701153');
assert.equal(npmPackageVersion('27.01.0.2701154'),'27.1.0+2701154');
assert.ok(compare('26.12.2.2701153','27.01.0.2701141')>0);
assert.throws(()=>formatVersion(maintenanceDay,3,2,'26.13'));
assert.throws(()=>formatVersion(day,0));
assert.throws(()=>formatVersion(day,Number.MAX_SAFE_INTEGER+1));
assertReleaseHistory({schema:1,product:'nelvi',publicVersion:'1.0.0',releaseName:'short-build-version-dev',
  previousVersions:[{version:'26.11.0.20261112003'}],currentVersion:'26.11.0.2611124'},'26.11.0.2611124');
assert.throws(()=>assertReleaseHistory({schema:1,product:'nelvi',publicVersion:'1.0.0',releaseName:'dev',
  previousVersions:[],currentVersion:'26.11.0.20261112003'},'26.11.0.20261112003'));

const registry=mkdtempSync(join(tmpdir(),'nelvi-version-registry-'));
try {
  const dir=join(registry,'nelvi','main','20261112');mkdirSync(dir,{recursive:true});
  // Previous 3-digit registry keys are immutable and must not be recycled.
  for (const old of [1,2,3]) writeFileSync(join(dir,`${String(old).padStart(3,'0')}.json`),'{}\n');
  const args={registryDir:registry,source:'manual',line:'main',product:'nelvi',clock:day,
    commit:'a'.repeat(40)};
  const next=await reserveFileBuild(args);
  assert.equal(next.version,'26.11.0.2611124');
  assert.equal(next.dailySequence,'4');
  assert.equal((await readFileRecord(registry,next.version)).version,next.version);
  const after=await reserveFileBuild({...args,revision:1});
  assert.equal(after.version,'26.11.1.2611125');
  assert.equal(after.dailySequence,'5');
  const maintenance=await reserveFileBuild({...args,productSeries:'26.10',revision:2});
  assert.equal(maintenance.version,'26.10.2.2611126');
  assert.equal((await readFileRecord(registry,maintenance.version)).version,maintenance.version);
  await assert.rejects(readFileRecord(registry,'26.11.2.2611126'),/identity mismatch/);
} finally {rmSync(registry,{force:true,recursive:true});}
const gitRoot=mkdtempSync(join(tmpdir(),'nelvi-git-build-'));
try {
  const remote=join(gitRoot,'remote.git'), checkout=join(gitRoot,'checkout');
  const git=(args,cwd=gitRoot)=>execFileSync('git',args,{cwd,encoding:'utf8',stdio:['ignore','pipe','pipe']}).trim();
  git(['init','--bare',remote]); git(['init',checkout]);
  git(['-c','user.name=Nelvi Test','-c','user.email=test@nelvi.invalid','commit','--allow-empty','-m','test source'],checkout);
  const args={gitRemote:remote,cwd:checkout,clock:maintenanceDay,productSeries:'26.12',revision:2};
  const first=reserveGitBuild(args);
  assert.equal(first.version,'26.12.2.2701151');
  emitGitBuildResult({gitRemote:remote,cwd:checkout,record:{...first,result:'failed'}});
  assert.ok(git(['ls-remote','--tags',remote],checkout).includes(`refs/tags/nelvi-build-result/nelvi/main/${first.version}`));
  const second=reserveGitBuild({...args,productSeries:'27.01',revision:0});
  assert.equal(second.version,'27.01.0.2701152');
} finally {rmSync(gitRoot,{recursive:true,force:true});}
console.log('Nelvi version & registry contract OK (cross-month series, SemVer, history, file and Git reservations)');
