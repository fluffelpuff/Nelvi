#!/usr/bin/env node
// Manual release metadata management. Never builds, retags or deploys Docker images.
import {writeFile} from 'node:fs/promises';
import {resolve} from 'node:path';
import {changeStable,showRelease,channelDocument} from './nelvi-release-registry.mjs';
const usage=`Usage: node src/tools/nelvi-release.mjs status|history|channel|promote|rollback
  --registry-dir /shared/build-registry | --git-remote origin
  [--product nelvi] [--line main]
  promote|rollback: --version YY.MM.R.YYMMDDN --expected-current VERSION|none --actor USER
  channel: [--output /path/stable-channel.json]
A release changes only a central Stable channel reference, NOT installed Docker images.
`;
async function main() {
  const [cmd,...args]=process.argv.slice(2);
  if(!['status','history','channel','promote','rollback'].includes(cmd))throw Error(usage);
  const opts={};
  const keys={'--registry-dir':'registryDir','--git-remote':'gitRemote','--product':'product','--line':'line','--version':'version','--expected-current':'expected','--actor':'actor','--output':'output'};
  for(let i=0;i<args.length;i++) {
    if(!keys[args[i]]||!args[i+1])throw Error(`invalid option ${args[i]}\n${usage}`);
    opts[keys[args[i]]]=args[++i];
  }
  if(Boolean(opts.registryDir)===Boolean(opts.gitRemote))throw Error('provide exactly one shared release registry');
  if(opts.registryDir)opts.registryDir=resolve(opts.registryDir);
  let result;
  if(cmd==='promote'||cmd==='rollback') {
    if(!opts.version||!opts.expected||!opts.actor)throw Error('version, expected-current and actor are required');
    result=await changeStable({...opts,action:cmd});
    console.log(`${cmd}: ${result.currentStable.version} is now Stable. Docker deployments unchanged.`);
  } else result=await showRelease(opts);
  if(cmd==='history')console.log(JSON.stringify(result.events.map(({number,action,version,before,actor,at,hash})=>({number,action,version,before,actor,at,hash})),null,2));
  else if(cmd==='channel') {
    const channel=JSON.stringify(channelDocument(result),null,2)+'\n';
    if(opts.output) {await writeFile(resolve(opts.output),channel,{flag:'w'});console.log(`Stable channel manifest written: ${opts.output}`);}
    else process.stdout.write(channel);
  }
  else console.log(JSON.stringify({currentStable:result.currentStable,historyCount:result.events.length},null,2));
}
main().catch(e=>{console.error(e.message);process.exitCode=1;});
