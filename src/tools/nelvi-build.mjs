#!/usr/bin/env node
// Explicit build command: allocates an immutable number, then builds versioned
// Docker images. Nothing here calls `docker compose up` or changes Stable.
import {mkdir, readFile, writeFile, mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {resolve,dirname,join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {spawnSync} from 'node:child_process';
import {reserveFileBuild,reserveGitBuild,updateFileRecord,parseVersion,dayParts} from './build-version-registry.mjs';
import {readReleaseContract,releaseContract,selectLedgerSeries,ledgerForBuild} from './release-contract.mjs';
import {assertBuildSelection} from './release-selection.mjs';
import {emitGitBuildResult} from './nelvi-release-registry.mjs';

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const COMPONENTS = ['nelvi-core','nelvi-file-service','nelvi-frontend','nelvi-metrics-agent','nelvi-docker-read-proxy','nelvi-service-controller'];
const ALL = [...COMPONENTS,'nelvi-compose'];
const help = `Usage: node src/tools/nelvi-build.mjs reserve|build --registry-dir /persistent/nelvi-builds|--git-remote origin [--source manual|nightly|daily|weekly] [--line main] [--series YY.MM] [--build-mode DEV|MAIN] [--commit 40hex] --output /build/output [--include-compose] [--publish-prefix ghcr.io/owner]\n\nA shared filesystem or remote Git tag registry MUST persist between runners.\nThis command builds inside an isolated managed DinD carrier, never modifies the running Docker installation or any Stable pointer. Without --publish-prefix it exports images.tar; registry credentials, when required, use NELVI_REGISTRY_USERNAME and NELVI_REGISTRY_PASSWORD.\n`;
function parseArgs(args) {
  const command=args.shift();
  if (!['reserve','build'].includes(command)) throw new Error(help);
  const flags={command,source:'manual',line:'main',includeCompose:false,buildMode:'MAIN'};
  for(let i=0;i<args.length;i++) {
    const arg=args[i];
    if (arg==='--include-compose') {flags.includeCompose=true;continue;}
    const mapping={'--registry-dir':'registryDir','--git-remote':'gitRemote','--source':'source','--line':'line','--series':'series','--build-mode':'buildMode','--commit':'commit','--output':'output','--publish-prefix':'publishPrefix'};
    if(!mapping[arg] || !args[i+1]) throw new Error(`unexpected or incomplete argument: ${arg}\n${help}`);
    flags[mapping[arg]]=args[++i];
  }
  if (Boolean(flags.registryDir) === Boolean(flags.gitRemote)) throw new Error('choose exactly one persistent registry: --registry-dir OR --git-remote');
  if (!flags.output) throw new Error('--output directory required');
  if(flags.publishPrefix && !/^[a-z0-9.-]+(?:\/[a-z0-9._-]+)+$/.test(flags.publishPrefix)) throw new Error('invalid --publish-prefix');
  if(flags.command==='reserve' && flags.publishPrefix) throw new Error('publishing requires build command');
  return flags;
}
function run(command,args,options={}) {
  const result=spawnSync(command,args,{cwd:options.cwd||ROOT,stdio:options.stdio||'pipe',encoding:'utf8',env:options.env||process.env});
  if(result.error) throw result.error;
  if(result.status!==0) throw new Error(`${command} ${args[0]} failed (${result.status}): ${result.stderr||result.stdout||''}`);
  return result.stdout?.trim() || '';
}
function sourceHash(flags) {
  if(flags.commit) return flags.commit;
  try {return run('git',['rev-parse','HEAD']);}
  catch {throw new Error('source Git commit unknown in ZIP checkout; supply --commit <40-character SHA> after committing the source');}
}
function imageOverrides(version, includeCompose=false, publishPrefix="", buildMode="MAIN", implementation) {
  parseVersion(version);
  const items=includeCompose?ALL:COMPONENTS;
  let dev='services:\n';
  for(const name of items) {
    dev+=`  ${name}:\n    image: ${name}:${version}\n`;
    if(name!=='nelvi-compose') dev+=`    build:\n      args:\n        NELVI_VERSION: "${version}"\n`;
    if(['nelvi-core','nelvi-frontend','nelvi-file-service'].includes(name)) dev+=`        NELVI_BUILD_MODE: "${buildMode}"\n        NELVI_IMPLEMENTATION: "${implementation}"\n`;
  }
  let production='services:\n';
  for(const name of COMPONENTS) production+=`  ${name}:\n    image: ${publishPrefix?`${publishPrefix}/${name}`:name}:${version}\n`;
  return {dev,production};
}
async function writeRecord(file,record) {await writeFile(file,JSON.stringify(record,null,2)+'\n',{flag:'w'});}
async function main() {
  const flags=parseArgs(process.argv.slice(2));
  const commit=sourceHash(flags);
  // The selected source release (R0, R1, ...) is fixed by the repository VERSION.
  // Build allocation never silently changes release revision.
  const sourceVersion=(await readFile(join(ROOT,'VERSION'),'utf8')).trim();
  const contract=readReleaseContract(join(ROOT,'src/release-contract.json'));
  const ledger=JSON.parse(await readFile(join(ROOT,'.internal/releases/versions.json'),'utf8'));
  if(contract.version!==sourceVersion || ledger.currentVersion!==sourceVersion || ledger.releaseType!==contract.releaseType) throw Error('source release contract version mismatch');
  const selected=selectLedgerSeries(ledger,flags.series);
  const {revision,productSeries,releaseType}=selected, {buildMode}=flags;
  // Use the source date/sequence solely to resolve the target profile. The
  // actual version is allocated below, globally within the existing registry line.
  const targetVersion=`${productSeries}.${revision}.${sourceVersion.split('.')[3]}`;
  const {implementation}=releaseContract(targetVersion,releaseType);

  assertBuildSelection(releaseType,buildMode);
  const clock=new Date(), {day}=dayParts(clock);
  let sequenceFloor=0;
  for(const entry of [{version:sourceVersion},...ledger.previousVersions]) {
    try {const known=parseVersion(entry.version); if(known.day===day) sequenceFloor=Math.max(sequenceFloor,known.sequence);} catch { /* pre-current historical formats */ }
  }
  const out=resolve(flags.output);
  // Require a new output directory: never overwrite another build's evidence.
  await mkdir(dirname(out),{recursive:true});
  await mkdir(out,{recursive:false});
  const record=flags.registryDir
    ? await reserveFileBuild({registryDir:resolve(flags.registryDir),source:flags.source,line:flags.line,commit,revision,productSeries,releaseType,buildMode,implementation,clock,sequenceFloor})
    : reserveGitBuild({gitRemote:flags.gitRemote,source:flags.source,line:flags.line,commit,revision,productSeries,releaseType,buildMode,implementation,clock,sequenceFloor,cwd:ROOT});
  const {dev,production}=imageOverrides(record.version,flags.includeCompose,flags.publishPrefix,buildMode,implementation);
  const devFile=join(out,'compose.build.override.yml');
  await writeFile(devFile,dev,{flag:'wx'});
  await writeFile(join(out,'compose.production.override.yml'),production,{flag:'wx'});
  await writeRecord(join(out,'build.json'),record);
  console.log(`Reserved ${record.version} (${record.buildSource}) for ${record.commitHash}`);
  if(flags.command==='reserve') {console.log(`Docker overrides and pending metadata: ${out}`);return;}
  let result='failed';let artifacts=[];
  let snapshot;
  try {
    snapshot=await mkdtemp(join(tmpdir(),'nelvi-release-build-'));
    // Build the registered commit, not mutable checkout contents. No local
    // credentials, untracked resources or build caches enter the context.
    const tar=join(snapshot,'source.tar');
    const tree=join(snapshot,'tree');
    await mkdir(tree);
    run('git',['archive','--format=tar',`--output=${tar}`,commit]);
    run('tar',['-xf',tar,'-C',tree]);
    await rm(tar);
    if((await readFile(join(tree,'VERSION'),'utf8')).trim()!==sourceVersion ||
       JSON.stringify(readReleaseContract(join(tree,'src/release-contract.json')))!==JSON.stringify(contract))
      throw Error('registered commit does not match the selected source release');
    if(!(await readFile(join(tree,'src/release-implementations.json'))).equals(await readFile(join(ROOT,'src/release-implementations.json'))))
      throw Error('registered commit implementation catalog differs from checkout');
    const committedLedger=JSON.parse(await readFile(join(tree,'.internal/releases/versions.json'),'utf8'));
    if(JSON.stringify(committedLedger)!==JSON.stringify(ledger)) throw Error('registered commit release ledger differs from checkout');
    const snapshotLedger=ledgerForBuild(ledger,record.version,selected);
    await writeFile(join(tree,'VERSION'),record.version+'\n');
    await writeRecord(join(tree,'.internal/releases/versions.json'),snapshotLedger);
    run(process.execPath,['tools/sync-version.mjs','--build-metadata-only'],{cwd:join(tree,'src'),stdio:'inherit'});
    // Keep allocation, commit provenance and registry attestations here. The
    // existing native host manager owns the isolated DinD compiler lifecycle.
    const args=[join(tree,'nelvi.sh'),'releases','build-registry-images','--release',record.version,'--source-root',tree,'--output',out,'--build-mode',buildMode,'--confirm','--json'];
    if(flags.includeCompose) args.push('--compose');
    if(flags.publishPrefix) args.push('--publish-prefix',flags.publishPrefix);
    run('sh',args,{cwd:tree,stdio:'inherit'});
    artifacts=JSON.parse(await readFile(join(out,'registry-artifacts.json'),'utf8'));
    const names=flags.includeCompose?ALL:COMPONENTS;
    if(artifacts.filter(a=>['nelvi-core','nelvi-frontend','nelvi-file-service'].includes(a.image?.split(':')[0])).some(a=>a.implementation!==implementation)) throw Error('registry implementation attestation mismatch');
    if(!Array.isArray(artifacts)||artifacts.length!==names.length||names.some(name=>!artifacts.some(a=>a.image===`${name}:${record.version}`))) throw Error('registry image result incomplete');
    result='success';
  } finally {
    try {
    const finished={...record,result,finishedAt:new Date().toISOString(),artifacts};
    await writeRecord(join(out,'build.json'),finished);
    if(flags.registryDir) await updateFileRecord(resolve(flags.registryDir),record,{result,artifacts});
    if(flags.gitRemote) emitGitBuildResult({gitRemote:flags.gitRemote,cwd:ROOT,record:finished});
    } finally { if(snapshot) await rm(snapshot,{recursive:true,force:true}); }
    console.log(`${record.version}: ${result}; installation and Stable are unchanged`);
  }
}
main().catch(error => {console.error(error.message);process.exitCode=1;});
