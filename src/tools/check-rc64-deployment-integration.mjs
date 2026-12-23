import { readFileSync, existsSync } from 'node:fs';
const root=new URL('../',import.meta.url);
const read=(p)=>readFileSync(new URL(p,root),'utf8');
const fail=(m)=>{console.error('FAIL '+m);process.exit(1)};
const need=(src,token,msg)=>{if(!src.includes(token))fail(msg)};
for(const f of [
  '../.internal/documentation/archive/docs/NELVI-RC64-DEPLOYMENT-INTEGRATION.md',
  '../compose.runtime-smoke.yml',
  '../docker/runtime-smoke/Dockerfile',
  '../docker/compose.runtime-provider.example.yml',
  'backend/cmd/nelvi-runtime-smoke/main.go',
  'backend/internal/server/runtime_provider_reconcile.go'
]) if(!existsSync(new URL(f,root))) fail(`missing RC6.4 artifact ${f}`);

const cfg=read('backend/internal/config/config.go');
need(cfg,'RuntimeReconcileInterval','runtime reconcile config field missing');
need(cfg,'NELVI_RUNTIME_RECONCILE_INTERVAL','runtime reconcile env missing');
const controller=read('backend/internal/runtimeprovider/controller_client.go');
for(const token of ['RunRegistration','ProviderDraining','Unregister','Heartbeat']) need(controller,token,`provider lifecycle helper missing ${token}`);
const reconcile=read('backend/internal/server/runtime_provider_reconcile.go');
for(const token of ['reconcileRuntimeProviders','failRuntimeSessionsForProvider','SessionFailed','runtime provider unavailable']) need(reconcile,token,`runtime reconciler missing ${token}`);
const server=read('backend/internal/server/server.go');
for(const token of ['runtimeReconcileTicker','reconcileRuntimeProviders(context.Background())']) need(server,token,`Core maintenance missing ${token}`);
const http=read('backend/internal/server/runtime_provider_http.go');
need(http,'failRuntimeSessionsForProvider','provider unregister does not reconcile owned sessions');

const base=read('../compose.yml');
if(/nelvi-runtime-smoke|nelvi-app-runtime|wayland/i.test(base)) fail('base Compose must remain free of optional Runtime Provider/Wayland services');
for(const token of ['NELVI_RUNTIME_PROVIDER_TIMEOUT','NELVI_RUNTIME_REQUEST_TIMEOUT','NELVI_RUNTIME_RECONCILE_INTERVAL']) need(base,token,`base Core deployment missing ${token}`);
const smoke=read('../compose.runtime-smoke.yml');
for(const token of ['profiles: ["runtime-smoke"]','nelvi-runtime-smoke','NELVI_RUNTIME_CORE_URL','NELVI_SERVICE_TOKEN','test.session','test.resize']) need(smoke,token,`runtime smoke deployment missing ${token}`);
if(/NELVI_POSTGRES|NELVI_REDIS|NELVI_S3|object-store/i.test(smoke)) fail('optional smoke provider must not receive database/Redis/S3 credentials');
const prod=read('../docker/compose.runtime-provider.example.yml');
for(const token of ['NELVI_RUNTIME_PROVIDER_IMAGE','NELVI_RUNTIME_CORE_URL','NELVI_SERVICE_TOKEN','profiles: ["runtime-provider"]']) need(prod,token,`production provider overlay missing ${token}`);
if(/NELVI_POSTGRES|NELVI_REDIS|NELVI_S3/i.test(prod)) fail('production Runtime Provider template must not receive Nelvi data-plane credentials');
const smokeMain=read('backend/cmd/nelvi-runtime-smoke/main.go');
for(const token of ['RunRegistration','/_nelvi/runtime/v1/sessions','test.session','nativeLinux']) need(smokeMain,token,`smoke provider missing ${token}`);
if(smokeMain.includes('display.wayland') || smokeMain.includes('process.native')) fail('RC6.4 smoke provider must not impersonate the Native Linux runtime');
const env=read('../.env.example');
for(const token of ['NELVI_RUNTIME_PROVIDER_TIMEOUT=45s','NELVI_RUNTIME_REQUEST_TIMEOUT=10s','NELVI_RUNTIME_RECONCILE_INTERVAL=10s','NELVI_RUNTIME_HEARTBEAT_INTERVAL=10s']) need(env,token,`env example missing ${token}`);
console.log('OK  RC6.4 optional Runtime Provider deployment, lifecycle and stale-session reconciliation');
