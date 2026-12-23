import { readFileSync } from 'node:fs';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};
for(const file of ['distributions/nelvi/distribution.json','distributions/nelvi-minimal/distribution.json']){
  const d=JSON.parse(read(file));
  if(d.defaults.minimumLoadingMs!==1500)fail(`${file} must default minimumLoadingMs to 1500`);
}
const manifest=read('backend/internal/distribution/manifest.go');
for(const token of ['MinimumLoadingMs *int','json:"minimumLoadingMs,omitempty"','minimumLoadingMs must be between 0 and 10000']) need(manifest,token,`distribution loading contract missing ${token}`);
const model=read('frontend/src/app/core/nelvi.models.ts');
need(model,'minimumLoadingMs?:number','frontend distribution payload must expose minimumLoadingMs');
const runtime=read('frontend/src/app/core/nelvi-runtime.service.ts');
for(const token of ['readonly minimumLoadingMs = signal(1500)','readonly workspacePresentationReady = signal(false)','readonly bootTransitionLoading = signal(false)','waitForMinimumLoading','compiled.minimumLoadingMs','if (minimum <= 0) return']) need(runtime,token,`runtime minimum loading contract missing ${token}`);
const root=read('frontend/src/app/app.component.html');
need(root,'!runtime.workspacePresentationReady()','workspace must remain behind the presentation gate');
const boot=read('frontend/src/app/shell/boot/nelvi-boot-screen.component.html');
need(boot,'runtime.bootTransitionLoading()','login/setup transitions must render the boot loading state');
console.log('Nelvi RC6.56 MINIMUM LOADING DWELL CHECK OK');
