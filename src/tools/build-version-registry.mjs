// Shared build-number allocator. Never use a CI runner's clock or workspace
// alone as a uniqueness authority: use a shared, durable registry or remote Git tags.
import { mkdir, readdir, readFile, writeFile, rename, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { spawnSync } from 'node:child_process';
import {assertBuildSelection} from './release-selection.mjs';

const NAME = /^[a-z][a-z0-9-]{0,47}$/;
export function validateScope(name) {
  if (!NAME.test(name || '')) throw new Error('product/line must be a lowercase identifier');
  return name;
}
export function dayParts(clock = new Date()) {
  if (!(clock instanceof Date) || !Number.isFinite(clock.getTime())) throw new Error('invalid build clock');
  const day = clock.toISOString().slice(0, 10).replaceAll('-', '');
  return { day, month: day.slice(0, 6), year: day.slice(0, 4) };
}
export function formatVersion(clock, sequence, revision = 0, productSeries) {
  if (!Number.isSafeInteger(revision) || revision < 0 || revision > 999) throw new Error('release revision must be between 0 and 999');
  if (!Number.isSafeInteger(sequence) || sequence < 1) throw new Error('daily build number must be a positive safe integer');
  const {day, year} = dayParts(clock);
  const series = productSeries ?? `${year.slice(2)}.${day.slice(4, 6)}`;
  if (!/^\d{2}\.(0[1-9]|1[0-2])$/.test(series)) throw new Error('invalid product release series');
  return `${series}.${revision}.${day.slice(2)}${sequence}`;
}
export function parseVersion(version) {
  const match = /^(\d{2})\.(0[1-9]|1[0-2])\.(0|[1-9]\d{0,2})\.(\d{6})([1-9]\d*)$/.exec(version || '');
  if (!match || !Number.isSafeInteger(Number(match[5]))) throw new Error(`invalid build version ${version}`);
  const fullDay = `20${match[4]}`;
  const date = new Date(`${fullDay.slice(0,4)}-${fullDay.slice(4,6)}-${fullDay.slice(6,8)}T00:00:00Z`);
  if (!Number.isFinite(date.getTime()) || dayParts(date).day !== fullDay) throw new Error(`invalid UTC date in ${version}`);
  return {day: fullDay, sequence: Number(match[5]), revision: Number(match[3]), productSeries: `${match[1]}.${match[2]}`};
}
// SemVer identifies the product series, not the month of the build.
export function npmVersionForBuild(version) {
  const {productSeries,revision,day,sequence}=parseVersion(version);
  return `${productSeries.split('.').map(Number).join('.')}.${revision}+${day.slice(2)}${sequence}`;
}
export function makeRecord({product='nelvi', line='main', source='manual', commit='', clock=new Date(), sequence, revision=0, productSeries, releaseType='DEV', buildMode='MAIN', implementation}) {
  validateScope(product); validateScope(line);
  assertBuildSelection(releaseType,buildMode);
  if(implementation!==undefined&&!/^v[1-9][0-9]*$/.test(implementation)) throw Error('invalid implementation profile');
  if (!['nightly','daily','weekly','manual'].includes(source)) throw new Error(`invalid build source: ${source}`);
  if (typeof commit !== 'string' || !/^[a-f0-9]{40}$/.test(commit)) throw new Error('a full 40-character Git commit is required');
  return {schema: 'nelvi.build/v1', product, line, version: formatVersion(clock, sequence, revision, productSeries), releaseRevision: revision,
    buildDate: clock.toISOString(), dailySequence: String(sequence),
    buildSource: source, commitHash: commit, releaseType, buildMode, ...(implementation===undefined?{}:{implementation}), result: 'pending', stable: false};
}
const snooze = milliseconds => new Promise(resolve => setTimeout(resolve, milliseconds));
export async function reserveFileBuild({registryDir, product='nelvi', line='main', source='manual', commit, clock=new Date(), revision=0, productSeries, releaseType='DEV', buildMode='MAIN', implementation, sequenceFloor=0}) {
  if (!Number.isSafeInteger(sequenceFloor)||sequenceFloor<0) throw Error('invalid sequence floor');
  if (!registryDir) throw new Error('explicit persistent --registry-dir required (never use a disposable CI checkout)');
  const {day} = dayParts(clock);
  const base = join(registryDir, product, line, day);
  await mkdir(base, {recursive:true});
  // Atomic directory acquisition works across processes using the same persistent filesystem.
  const mutex = join(base, '.reservation-lock');
  let locked = false;
  for (let attempt=0; attempt<200; attempt++) {
    try { await mkdir(mutex); locked = true; break; }
    catch (e) { if (e.code !== 'EEXIST') throw e; await snooze(25); }
  }
  if (!locked) throw new Error(`build registry locked: ${mutex}; inspect before manual recovery`);
  try {
    const used = (await readdir(base)).filter(name => /^\d+\.json$/.test(name)).map(name => Number(name.slice(0,-5)));
    const sequence = Math.max(sequenceFloor,...used) + 1;
    const record = makeRecord({product,line,source,commit,clock,sequence,revision,productSeries,releaseType,buildMode,implementation});
    await writeFile(join(base, `${String(sequence).padStart(3, '0')}.json`), JSON.stringify(record,null,2)+'\n', {flag:'wx', mode:0o644});
    return record;
  } finally { await rm(mutex,{recursive:true}); }
}
function git(args, cwd) {
  const result = spawnSync('git', args, {cwd,encoding:'utf8'});
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`git ${args[0]} failed: ${(result.stderr||result.stdout||'').trim()}`);
  return result.stdout.trim();
}
export function reserveGitBuild({gitRemote='origin', cwd=process.cwd(), product='nelvi', line='main', source='manual', commit, clock=new Date(), revision=0, productSeries, releaseType='DEV', buildMode='MAIN', implementation, sequenceFloor=0}) {
  if (!Number.isSafeInteger(sequenceFloor)||sequenceFloor<0) throw Error('invalid sequence floor');
  validateScope(product); validateScope(line);
  if (!/^[a-zA-Z0-9_.\/-]+$/.test(gitRemote)) throw new Error('invalid Git remote');
  // Validate commit before writing any remote refs.
  const hash = git(['rev-parse', `${commit || 'HEAD'}^{commit}`], cwd);
  if (!/^[a-f0-9]{40}$/.test(hash)) throw new Error('Git must resolve to a complete commit');
  const {day} = dayParts(clock);
  const prefix = `refs/tags/nelvi-build/${product}/${line}/${day}/`;
  for (let retries = 0; retries < 1000; retries++) {
    const refs = git(['ls-remote','--refs','--tags',gitRemote,`${prefix}*`],cwd);
    const used = refs.split('\n').flatMap(line => {
      const name = line.split('\t')[1];
      const suffix = name?.startsWith(prefix) ? name.slice(prefix.length) : '';
      return /^\d+$/.test(suffix) ? [Number(suffix)] : [];
    });
    const sequence = Math.max(sequenceFloor,...used) + 1;
    const record = makeRecord({product,line,source,commit:hash,clock,sequence,revision,productSeries,releaseType,buildMode,implementation});
    const tag = `nelvi-build/${product}/${line}/${day}/${record.dailySequence}`;
    // An annotated tag has a unique object even when competing builds use the same commit.
    git(['-c','user.name=Nelvi Build','-c','user.email=build@nelvi.invalid','tag','-a',tag,hash,'-m',JSON.stringify(record)],cwd);
    const push = spawnSync('git',['push',gitRemote,`refs/tags/${tag}:refs/tags/${tag}`], {cwd,encoding:'utf8'});
    const localTagObject = git(['rev-parse',`refs/tags/${tag}`],cwd);
    const remoteTags = git(['ls-remote','--refs','--tags',gitRemote,`refs/tags/${tag}`],cwd);
    git(['tag','-d',tag],cwd);
    const remoteTagObject = remoteTags.split('\t')[0];
    if (push.status === 0 && remoteTagObject === localTagObject) return record;
    // Another concurrent build won the reservation. Never re-use the version.
    if (remoteTagObject && remoteTagObject !== localTagObject) continue;
    throw new Error(`remote build reservation failed: ${push.stderr || 'no remote confirmation'}`);
  }
  throw new Error('build reservation retry limit exceeded');
}
export async function readFileRecord(registryDir, version, product='nelvi', line='main') {
  validateScope(product); validateScope(line);
  const {day,sequence} = parseVersion(version);
  const record = JSON.parse(await readFile(join(registryDir,product,line,day,`${String(sequence).padStart(3,'0')}.json`),'utf8'));
  if (record.version !== version || record.product !== product || record.line !== line) throw new Error('build reservation identity mismatch');
  return record;
}
export async function updateFileRecord(registryDir, record, updates) {
  // Reservation may only become success or failed, never Stable through a build.
  if (!['success','failed'].includes(updates.result)) throw new Error('invalid final build result');
  const current = await readFileRecord(registryDir, record.version,record.product,record.line);
  if (current.result !== 'pending' || current.commitHash !== record.commitHash || current.releaseType !== record.releaseType || current.buildMode !== record.buildMode || current.implementation !== record.implementation) throw new Error('build record already finalized or replaced');
  const next = {...current, result: updates.result, finishedAt: new Date().toISOString(), artifacts: updates.artifacts || []};
  const {day,sequence} = parseVersion(record.version);
  const target = join(registryDir,record.product,record.line,day,`${String(sequence).padStart(3,'0')}.json`);
  const tmp = `${target}.${process.pid}.tmp`;
  await writeFile(tmp, JSON.stringify(next,null,2)+'\n', {flag:'wx'});
  await rename(tmp,target);
  return next;
}
