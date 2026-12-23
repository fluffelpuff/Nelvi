import { readFileSync, existsSync } from 'node:fs';
const root=new URL('../',import.meta.url);
const read=(p)=>readFileSync(new URL(p,root),'utf8');
const fail=(m)=>{console.error('FAIL '+m);process.exit(1)};
for(const f of [
  'backend/internal/runtimeprovider/registry.go',
  'backend/internal/runtimeprovider/client.go',
  'backend/internal/runtimeprovider/controller_client.go',
  'backend/internal/server/runtime_provider.go',
  'backend/internal/server/runtime_provider_http.go'
]) if(!existsSync(new URL(f,root))) fail(`missing RC6.3 artifact ${f}`);
const registry=read('backend/internal/runtimeprovider/registry.go')+read('backend/internal/runtimeprovider/registry_postgres.go');
for(const token of ['type Provider struct','type Session struct','SelectProvider','MaxSessions','ProviderDraining','NewPostgres','nelvi_runtime_providers','nelvi_runtime_sessions']) if(!registry.includes(token)) fail(`runtime registry missing ${token}`);
const controller=read('backend/internal/runtimeprovider/controller_client.go');
for(const path of ['/_nelvi/internal/runtime/providers/register','/_nelvi/internal/runtime/providers/heartbeat','/_nelvi/internal/runtime/providers/unregister','/_nelvi/internal/runtime/sessions/report']) if(!controller.includes(path)) fail(`controller client missing ${path}`);
const providerClient=read('backend/internal/runtimeprovider/client.go');
for(const path of ['/_nelvi/runtime/v1/sessions','/actions','NelviService ']) if(!providerClient.includes(path)) fail(`provider client missing ${path}`);
const http=read('backend/internal/server/runtime_provider_http.go');
for(const token of ['serviceAuthorized','heartbeatRuntimeClusterNode','cluster.NodeAppRuntime','cluster.NodeSSHRuntime']) if(!http.includes(token)) fail(`runtime internal HTTP missing ${token}`);
const methods=read('backend/internal/server/method_registry.go');
for(const method of ['runtime.providers.list','runtime.providers.resolve','runtime.sessions.create','runtime.sessions.start','runtime.sessions.attach','runtime.sessions.resize','runtime.sessions.suspend','runtime.sessions.terminate']) if(!methods.includes(method)) fail(`core method registry missing ${method}`);
const perms=read('backend/internal/registry/core.go');
for(const permission of ['nelvi.runtime.use','nelvi.runtime.manage']) if(!perms.includes(permission)) fail(`runtime permission missing ${permission}`);
const main=read('backend/cmd/nelvi/main.go');
if(!main.includes('openConfiguredRuntimeProviderRegistry')) fail('core composition root does not open Runtime Provider registry');
const docker=read('../compose.yml');
if(/nelvi-app-runtime|wayland/i.test(docker)) fail('RC6.3 base compose must not ship the optional Linux/Wayland runtime yet');
console.log('OK  RC6.3 Runtime Provider registry, routing, sessions and service-auth contract');
