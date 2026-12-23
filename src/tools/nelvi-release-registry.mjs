// RC12.121: central Stable selection. A Stable pointer is metadata, NEVER a Docker deployment.
// Supports the same durable shared-filesystem and Git-remote registries as RC12.120.
import {readFile, writeFile, mkdir, rename, rm} from 'node:fs/promises';
import {join} from 'node:path';
import {spawnSync} from 'node:child_process';
import {createHash} from 'node:crypto';
import {validateScope,parseVersion,readFileRecord} from './build-version-registry.mjs';

const imageNames=['nelvi-core','nelvi-file-service','nelvi-frontend','nelvi-metrics-agent','nelvi-docker-read-proxy','nelvi-service-controller'];
const sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms));
const sha=v=>createHash('sha256').update(v).digest('hex');
function validateRemote(remote) {
  if(typeof remote!=='string'||!/^(?!-)[a-zA-Z0-9_.\/-]+$/.test(remote)) throw Error('invalid Git remote');
  return remote;
}
function git(args,{cwd=process.cwd(),input,env}={}) {
  const r=spawnSync('git',args,{cwd,encoding:'utf8',input,env:{...process.env,...env}});
  if (r.error || r.status!==0) throw new Error(`git ${args[0]}: ${(r.stderr||r.error?.message||r.stdout||'').trim()}`);
  return r.stdout.trim();
}
const branch=(product,line)=>`refs/heads/nelvi-releases/${validateScope(product)}/${validateScope(line)}`;
const resultTag=(product,line,version)=>`refs/tags/nelvi-build-result/${validateScope(product)}/${validateScope(line)}/${version}`;
const reservationTag=(product,line,version)=>{const {day,sequence}=parseVersion(version);return `refs/tags/nelvi-build/${validateScope(product)}/${validateScope(line)}/${day}/${sequence}`;};
const fresh=(product,line)=>({schema:'nelvi.releases/v1',product,line,currentStable:null,events:[]});
function assertState(state,product,line) {
  if (!state || state.schema!=='nelvi.releases/v1' || state.product!==product || state.line!==line || !Array.isArray(state.events)) throw Error('invalid Stable state');
  let previous='', active=null;
  for (const event of state.events) {
    if (!['promote','rollback'].includes(event.action) || !event.version || typeof event.actor!=='string') throw Error('invalid release event');
    parseVersion(event.version);
    if(event.before !== active?.version && event.before !== (active===null?null:active.version)) throw Error('broken release transition');
    if(event.previousHash!==previous) throw Error('release history chain broken');
    const {hash,...rest}=event;
    if(hash!==sha(JSON.stringify(rest))) throw Error('release audit hash mismatch');
    previous=hash;
    active=event.release;
    if(active?.version!==event.version) throw Error('release event version mismatch');
  }
  if(JSON.stringify(state.currentStable)!==JSON.stringify(active)) throw Error('Stable pointer does not match release history');
  return state;
}
function validateSuccess(record,product,line,version) {
  if(record?.schema!=='nelvi.build/v1'||record.product!==product||record.line!==line||record.version!==version||record.result!=='success') throw Error('only successfully completed registered builds may become Stable');
  if(record.releaseType!=='Stable'||record.buildMode!=='MAIN') throw Error('Stable selection requires an explicitly declared Stable source and MAIN build');
  if(!/^[a-f0-9]{40}$/.test(record.commitHash||'')) throw Error('invalid source commit');
  if(!Array.isArray(record.artifacts) || record.artifacts.length<imageNames.length) throw Error('build artifacts missing');
  const images=new Set();
  for (const artifact of record.artifacts) {
    const expected=artifact.image?.split(':')[0];
    if(![...imageNames,'nelvi-compose'].includes(expected) || artifact.image!==`${expected}:${version}` || images.has(expected)) throw Error('unexpected or duplicate build artifact');
    images.add(expected);
    if(record.implementation && ['nelvi-core','nelvi-frontend','nelvi-file-service'].includes(expected) && artifact.implementation!==record.implementation) throw Error('registry implementation mismatch');
    if(!artifact.registryImage?.endsWith(`/${expected}:${version}`) || !/^[a-z0-9.-]+(?:\/[a-z0-9._-]+)+@sha256:[0-9a-f]{64}$/.test(artifact.digest||'')) throw Error('Stable requires published immutable registry digests for every image');
    if(artifact.digest.split('@')[0] !== artifact.registryImage.split(':')[0]) throw Error('Docker artifact registry and digest mismatch');
  }
  for(const name of imageNames) if(!images.has(name)) throw Error(`missing required image ${name}`);
  return record;
}
async function acquireLock(lock) {
  for(let i=0;i<200;i++) {
    try{await mkdir(lock);return;}catch(err){if(err.code!=='EEXIST')throw err; await sleep(25);}
  }
  throw Error('release registry locked; inspect manually before recovery');
}
async function fileState(dir,product,line) {
  try{return assertState(JSON.parse(await readFile(join(dir,product,line,'releases','state.json'),'utf8')),product,line);}
  catch(err){if(err.code==='ENOENT')return fresh(product,line);throw err;}
}
function remoteRef(remote,ref,cwd) {
  const lines=git(['ls-remote',remote,ref],{cwd}).split('\n').filter(Boolean);
  const exact=lines.find(line=>line.endsWith(`\t${ref}`));
  return exact?.split('\t')[0]||null;
}
function remoteTag(remote,ref,cwd,obj=remoteRef(remote,ref,cwd)) {
  if(!obj)throw Error(`required registered Git tag is missing: ${ref}`);
  git(['fetch','--no-tags',remote,ref],{cwd});
  const raw=git(['cat-file','-p',obj],{cwd});
  const cut=raw.indexOf('\n\n');
  if(!raw.startsWith('object ')||!raw.includes('\ntype commit\n')||cut<0)throw Error('expected an annotated Git tag on a commit');
  return {commit:raw.slice(7,47),record:JSON.parse(raw.slice(cut+2))};
}
function remoteReservation(remote,product,line,version,cwd) {
  const ref=reservationTag(product,line,version);
  const object=remoteRef(remote,ref,cwd);
  if (object) return remoteTag(remote,ref,cwd,object);
  // Older immutable registries used zero-padded daily tag names.
  const {sequence}=parseVersion(version);
  const legacy=ref.slice(0,ref.lastIndexOf('/')+1)+String(sequence).padStart(3,'0');
  if (legacy!==ref) return remoteTag(remote,legacy,cwd);
  return remoteTag(remote,ref,cwd,null);
}
function remoteBuild(remote,product,line,version,cwd) {
  const reserved=remoteReservation(remote,product,line,version,cwd);
  const result=remoteTag(remote,resultTag(product,line,version),cwd);
  if(result.commit!==reserved.commit || reserved.record.version!==version || reserved.record.commitHash!==result.record.commitHash || result.record.commitHash!==result.commit || reserved.record.releaseType!==result.record.releaseType || reserved.record.buildMode!==result.record.buildMode || reserved.record.implementation!==result.record.implementation)throw Error('build reservation/result provenance mismatch');
  return validateSuccess(result.record,product,line,version);
}
function remoteState(remote,product,line,cwd) {
  const ref=branch(product,line), id=remoteRef(remote,ref,cwd);
  if(!id)return {state:fresh(product,line),parent:null};
  git(['fetch','--no-tags',remote,ref],{cwd});
  return {state:assertState(JSON.parse(git(['show',`${id}:state.json`],{cwd})),product,line),parent:id};
}
export async function showRelease({registryDir,gitRemote,product='nelvi',line='main',cwd=process.cwd()}) {
  validateScope(product);validateScope(line);
  if(gitRemote)validateRemote(gitRemote);
  if(Boolean(registryDir)===Boolean(gitRemote))throw Error('select exactly one release registry');
  return registryDir ? fileState(registryDir,product,line) : remoteState(gitRemote,product,line,cwd).state;
}
function move(state,action,version,actor,expected,build) {
  if(typeof expected!=='string'||!expected)throw Error('explicit --expected-current <version|none> required (prevents accidental concurrent promotion)');
  const current=state.currentStable?.version||'none';
  if(current!==expected)throw Error(`Stable changed: expected ${expected}, actual ${current}; refresh status`);
  if(current===version)throw Error('this build is already Stable');
  if(!/^[a-zA-Z0-9_.@-]{2,100}$/.test(actor||''))throw Error('non-empty auditable --actor required');
  if(action==='rollback' && !state.events.some(e=>e.version===version))throw Error('rollback target was never Stable');
  const release={version,commitHash:build.commitHash,artifacts:build.artifacts.map(a=>({image:a.image,registryImage:a.registryImage,digest:a.digest,...(a.implementation?{implementation:a.implementation}:{})})),buildSource:build.buildSource,buildDate:build.buildDate,releaseType:build.releaseType,buildMode:build.buildMode,...(build.implementation?{implementation:build.implementation}:{})};
  const last=state.events.at(-1);
  const event={number:state.events.length+1,action,version,before:state.currentStable?.version||null,actor,at:new Date().toISOString(),previousHash:last?.hash||'',release};
  event.hash=sha(JSON.stringify(event));
  return {...state,currentStable:release,events:[...state.events,event]};
}
export async function changeStable({registryDir,gitRemote,product='nelvi',line='main',cwd=process.cwd(),action,version,actor,expected}) {
  validateScope(product);validateScope(line);parseVersion(version);
  if(gitRemote)validateRemote(gitRemote);
  if(!['promote','rollback'].includes(action))throw Error('invalid release action');
  if(Boolean(registryDir)===Boolean(gitRemote))throw Error('select exactly one release registry');
  if(registryDir) {
    const dir=join(registryDir,product,line,'releases');await mkdir(dir,{recursive:true});
    const lock=join(dir,'.release-lock');await acquireLock(lock);
    try {
      const state=await fileState(registryDir,product,line);
      // Re-check expected before trying to use candidate build data.
      if((state.currentStable?.version||'none')!==expected)throw Error(`Stable changed: expected ${expected}, actual ${state.currentStable?.version||'none'}`);
      const build=validateSuccess(await readFileRecord(registryDir,version,product,line),product,line,version);
      const next=move(state,action,version,actor,expected,build);
      const dest=join(dir,'state.json'),tmp=join(dir,`.state.${process.pid}.${Date.now()}.tmp`);
      await writeFile(tmp,JSON.stringify(next,null,2)+'\n',{flag:'wx'});
      await rename(tmp,dest);return next;
    } finally {await rm(lock,{recursive:true});}
  }
  const {state,parent}=remoteState(gitRemote,product,line,cwd);
  if((state.currentStable?.version||'none')!==expected)throw Error(`Stable changed: expected ${expected}, actual ${state.currentStable?.version||'none'}`);
  const build=remoteBuild(gitRemote,product,line,version,cwd);
  const next=move(state,action,version,actor,expected,build);
  // An append-only, fast-forward Git branch stores the Stable channel AND audit history.
  // Concurrent release jobs cannot silently overwrite each other.
  const blob=git(['hash-object','-w','--stdin'],{cwd,input:JSON.stringify(next,null,2)+'\n'});
  const tree=git(['mktree'],{cwd,input:`100644 blob ${blob}\tstate.json\n`});
  const args=['commit-tree',tree];if(parent)args.push('-p',parent);
  const commit=git(args,{cwd,input:`nelvi ${product}/${line}: ${action} ${version}\n`,env:{GIT_AUTHOR_NAME:'Nelvi Release',GIT_AUTHOR_EMAIL:'release@nelvi.invalid',GIT_COMMITTER_NAME:'Nelvi Release',GIT_COMMITTER_EMAIL:'release@nelvi.invalid'}});
  try{git(['push',gitRemote,`${commit}:${branch(product,line)}`],{cwd});}
  catch {throw Error('Stable was modified concurrently or the release branch is protected; no release was changed by this request');}
  return next;
}
export function channelDocument(state) {
  const build=state.currentStable;
  return {schema:'nelvi.channel/v1',product:state.product,line:state.line,channel:'stable',version:build?.version||null,sourceCommit:build?.commitHash||null,images:build?.artifacts.map(a=>({image:a.registryImage,digest:a.digest}))||[],releaseEvent:state.events.at(-1)?.hash||null};
}
export function emitGitBuildResult({gitRemote='origin',cwd=process.cwd(),record}) {
  const {product,line,version,commitHash,result}=record;
  if(!['success','failed'].includes(result))throw Error('only finalized builds can be registered');
  validateScope(product);validateScope(line);parseVersion(version);
  if(gitRemote)validateRemote(gitRemote);
  const reserved=remoteReservation(gitRemote,product,line,version,cwd);
  if(reserved.commit!==commitHash||reserved.record.version!==version || reserved.record.releaseType!==record.releaseType || reserved.record.buildMode!==record.buildMode || reserved.record.implementation!==record.implementation)throw Error('Git build reservation does not match result');
  const name=`nelvi-build-result/${product}/${line}/${version}`;
  if(remoteRef(gitRemote,`refs/tags/${name}`,cwd))throw Error('build result is already immutable');
  git(['-c','user.name=Nelvi Build','-c','user.email=build@nelvi.invalid','tag','-a',name,commitHash,'-m',JSON.stringify(record)],{cwd});
  try {git(['push',gitRemote,`refs/tags/${name}:refs/tags/${name}`],{cwd});}
  finally {git(['tag','-d',name],{cwd});}
}
