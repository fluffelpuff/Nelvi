import {readFileSync} from 'node:fs';
import {spawnSync} from 'node:child_process';
import {readReleaseContract} from './release-contract.mjs';
const contract=readReleaseContract(new URL('../release-contract.json',import.meta.url));
const angular=JSON.parse(readFileSync(new URL('../angular.json',import.meta.url),'utf8'));
const profile=`release_${contract.implementation}`;
const target=process.argv[2]??'production';
const replacements=angular.projects.nelvi.architect.build.configurations[profile]?.fileReplacements;
if(!['production','desktop'].includes(target)||!replacements?.some(r=>r.replace==='frontend/src/app/release-implementation.ts'&&r.with===`frontend/src/app/release-implementation-${contract.implementation}.ts`))
  throw Error(`missing Workspace implementation ${profile} or invalid target`);
const metadata=spawnSync(process.execPath,['tools/generate-release-build-config.mjs'],{cwd:new URL('../',import.meta.url),stdio:'inherit'});
if(metadata.error) throw metadata.error;
if(metadata.status!==0) process.exit(metadata.status??1);
const result=spawnSync(process.execPath,['node_modules/@angular/cli/bin/ng.js','build','nelvi','--configuration',`${target},${profile}`],{cwd:new URL('../',import.meta.url),stdio:'inherit'});
if(result.error) throw result.error;
if(result.status!==0) process.exit(result.status??1);
