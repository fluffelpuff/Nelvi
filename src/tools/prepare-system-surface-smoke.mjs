// Explicit opt-in staging distribution for P1-14. The official Nelvi
// distribution is never modified by this tool. It only composes already
// validated, content-addressed packages selected by an operator.
import {createHash} from 'node:crypto';
import {cpSync, existsSync, mkdirSync, readFileSync, writeFileSync, copyFileSync} from 'node:fs';
import {resolve, join, basename} from 'node:path';

const root=resolve(import.meta.dirname,'..');
const flag=process.argv.indexOf('--output');
if (flag<0 || !process.argv[flag+1] || process.argv[flag+1].startsWith('--')) throw Error('Usage: node tools/prepare-system-surface-smoke.mjs --output distributions/nelvi-phase6-smoke');
const relative=process.argv[flag+1];
if (!/^distributions\/[a-z][a-z0-9-]*$/.test(relative) || ['nelvi','nelvi-minimal'].includes(basename(relative))) throw Error('Output must be a NEW staging directory directly under distributions/. Official distributions are immutable.');
const output=resolve(root,relative);
if (existsSync(output)) throw Error('Staging distribution already exists; remove it explicitly if you want to rebuild.');
const base=join(root,'distributions/nelvi');
const artifact=join(root,'examples/nservice/system-surface/service-artifacts/org.nelvi.system-surface-smoke.nservice');
const caller=join(base,'artifacts/nelvi.admin-center.napp');
if (!existsSync(artifact) || !existsSync(caller)) throw Error('Build the NService fixture and managed Admin Center .napp first.');
const sha=path=>createHash('sha256').update(readFileSync(path)).digest('hex');
cpSync(base,output,{recursive:true,errorOnExist:true,force:false});
const servicePath='artifacts/org.nelvi.system-surface-smoke.nservice';
copyFileSync(artifact,join(output,servicePath));
const manifestPath=join(output,'distribution.json');
const manifest=JSON.parse(readFileSync(manifestPath,'utf8'));
if (manifest.systemUiSurfaces?.length) throw Error('Refusing to merge onto an already privileged Surface distribution');
manifest.id='nelvi.phase6-smoke';
manifest.name='Nelvi Phase 6 System-Surface Smoke (staging only)';
const policy={required:true,removable:false,disableable:false,replaceable:false,managed:true};
manifest.artifacts.push({path:servicePath,policy});
manifest.systemUiSurfaces=[{
  surfaceId:'smoke',serviceId:'org.nelvi.system-surface-smoke',
  serviceArtifactPath:servicePath,serviceSha256:sha(artifact),
  appId:'nelvi.admin-center',appArtifactPath:'artifacts/nelvi.admin-center.napp',appSha256:sha(caller),
  route:'/ui/',permission:'nelvi.system.read',methods:['GET','HEAD']
}];
writeFileSync(manifestPath,JSON.stringify(manifest,null,2)+'\n',{flag:'w'});
console.log(`Prepared opt-in staging distribution ${relative}`);
console.log(`Pinned service ${sha(artifact)}`);
console.log(`Pinned caller  ${sha(caller)}`);
console.log('Set NELVI_DISTRIBUTION=nelvi-phase6-smoke only on your isolated test installation.');
