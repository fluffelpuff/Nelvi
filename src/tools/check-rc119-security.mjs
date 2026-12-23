import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read=path=>readFileSync(new URL(path,import.meta.url),'utf8');
const frontend=read('../../docker/frontend/nginx.conf');
const defaultCsp=read('../../docker/frontend/security-headers.conf');
const nexaLocation=read('../../docker/frontend/nexa-location.conf');
const image=read('../../docker/frontend/Dockerfile');
const backendGateway=read('../../docker/gateway/nginx.conf');
const backendCompose=read('../../compose.backend.yml');
const mainIndex=read('../frontend/src/index.html');
const angularBuild=JSON.parse(read('../angular.json'));
const source=read('../backend/internal/server/app_runtime.go');
const resources=read('../backend/internal/server/app_resources.go');
const client=read('../frontend/src/app/core/nelvi-core-api.service.ts');
const session=read('../frontend/src/app/core/nelvi-websocket.service.ts');
const proxy=read('../backend/cmd/nelvi-docker-read-proxy/proxy.go');
const local=read('../../compose.yml');
const prod=read('../../docker/compose.production.yml');
const fatal=(name)=>{throw new Error(`RC11.9 hardening: ${name}`)};
function verifyNginx(cfg,policy,dockerfile){
  for(const token of ['Content-Security-Policy','X-Content-Type-Options','Referrer-Policy','X-Frame-Options'])if(!policy.includes(token))fatal(`missing HTTP header ${token}`);
  if(!policy.includes("script-src 'self'")||policy.includes('unsafe-eval')||policy.includes("script-src 'self' 'unsafe-inline'"))fatal('main document CSP too permissive');
  if (!policy.includes('form-action $nelvi_system_ui_form_sources') || policy.includes("form-action 'self' $nelvi_system_ui_frame_source")) fatal('form and frame policies must be independently bound');
  if (!cfg.includes('map "${NELVI_SYSTEM_UI_HOST}" $nelvi_system_ui_form_sources') || !cfg.includes('"surface.disabled.invalid" "\'self\'"')) fatal('disabled Surface must retain a valid self-only form action');
  if(!cfg.includes('include /etc/nginx/nelvi/security-headers.conf;')||!cfg.includes('include /etc/nginx/nelvi/nexa-location.conf;'))fatal('Nginx does not apply both policies');
  if(!nexaLocation.includes("script-src 'self' 'wasm-unsafe-eval'")||!nexaLocation.includes('location = /index.html')||/'unsafe-eval'/.test(nexaLocation))fatal('only the document may load and run WebAssembly, and nothing may evaluate text');
  if(!dockerfile.includes('COPY docker/frontend/nexa-location.conf /etc/nginx/nelvi/nexa-location.conf'))fatal('Nexa location policy is not copied into the image');
  if(!dockerfile.includes('COPY docker/frontend/security-headers.conf /etc/nginx/nelvi/')||/unsafe-eval|worker-headers/.test(dockerfile))fatal('Nginx policy files not copied into image, or a retired worker policy is still copied');
}
function verifyAssets(core,frontend,websocket,resources){
  if(/authorizeAppResourceRequest|appAssetPrefix|narAppHandler/.test(core))fatal('app resources must have no HTTP route');
  for(const part of ['authority.VisibleBundles[bundleID]','authz.DecideSnapshot(authority, app.LaunchPermission).Allowed'])if(!core.includes(part))fatal(`missing resource authorization ${part}`);
  if(!resources.includes('s.appResourceAuthorizedForUser(rc.Context, user, appID)'))fatal('resource delivery must authorize every request');
  if(!frontend.includes("this.ws.request('apps.resources.get'")||!frontend.includes("this.ws.request('apps.resources.manifest'"))fatal('app resources must be delivered through WebSocket');
  if(websocket.includes('token=')||websocket.includes('NelviSession'))fatal('the session token must not leave the WebSocket');
}
function serviceBlock(config,name){
  const marker=`  ${name}:`;
  const start=config.indexOf(marker);
  if(start<0)return '';
  const rest=config.slice(start+marker.length);
  const next=rest.search(/\n  [a-z0-9-]+:\n/);
  return marker+(next<0?rest:rest.slice(0,next));
}
function verifyProxy(dev,production,proxySource){
  for(const [label,config] of [['development',dev],['production',production]]){
    const agent=serviceBlock(config,'nelvi-metrics-agent');
    const proxy=serviceBlock(config,'nelvi-docker-read-proxy');
    const controller=serviceBlock(config,'nelvi-service-controller');
    if(!agent||!proxy||agent.includes('/var/run/docker.sock')||!proxy.includes('/var/run/docker.sock:/var/run/docker.sock:ro'))fatal(`${label} read-only Docker telemetry proxy boundary missing`);
    if(!agent.includes('NELVI_DOCKER_PROXY_URL')||!agent.includes('networks: [default, nelvi-telemetry]')||!proxy.includes('networks: [nelvi-telemetry]'))fatal(`${label} metric network isolation missing`);
    if(!config.includes('internal: true')||!proxy.includes('cap_drop: [ALL]'))fatal(`${label} telemetry network or proxy hardening missing`);
    // The service controller controls only the Docker Engine selected for this
    // Nelvi deployment. Production pins the engine identity to prevent host fallback.
    if(!controller||!controller.includes('${NELVI_SERVICE_DOCKER_SOCKET:-/run/docker.sock}:/var/run/docker.sock')||!controller.includes('NELVI_SERVICE_CONTROLLER_DOCKER_HOST')||!controller.includes('NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID')||!controller.includes('NELVI_SERVICE_CONTROLLER_TOKEN')||!controller.includes('networks: [nelvi-service-control]')||controller.includes('ports:')||!controller.includes('read_only: true')||!controller.includes('no-new-privileges:true'))fatal(`${label} trusted service controller must be pinned to the selected runtime, authenticated, hardened, and unpublished`);
    if(!config.includes('nelvi-service-control:\n    internal: true'))fatal(`${label} service-control network must be internal`);
    if(!serviceBlock(config,'nelvi-core').includes('networks: [default, nelvi-service-control]'))fatal(`${label} Core must be the only peer on service-control network`);
  }
  for(const token of ['http.MethodGet','validFilters','isAllowed','validStatsQuery','strings.HasSuffix','/containers/json'])if(!proxySource.includes(token))fatal(`Docker proxy missing ${token}`);
}
// Critical CSS may be enabled only when the ONE shared, fail-closed build
// transformer removes Angular's known inline onload handler before shipping.
// Its external same-origin helper preserves script-src 'self' unchanged.
const packageScripts=JSON.parse(read('../package.json')).scripts;
const desktopBuild=read('../../docker/desktop/build-desktop.sh');
const macosBuild=read('../../docker/desktop/build-macos.sh');
const sanitizer=read('./nelvi-secure-critical-css.mjs');
const externalHelper=read('./nelvi-deferred-styles.js');
const composeDockerfile=read('../../docker/compose/Dockerfile');
function verifyCspSafeStylesheetBuild(config){
  for (const [app,profiles] of [['nelvi',['production','desktop']],['nelvi-compose',['production']]]) {
    for (const profile of profiles) {
      const optim=config.projects?.[app]?.architect?.build?.configurations?.[profile]?.optimization;
      if(optim?.scripts!==true || optim?.styles?.minify!==true || optim?.styles?.inlineCritical!==true || optim?.styles?.removeSpecialComments!==true || optim?.fonts?.inline!==true)
        fatal(`${app}:${profile} must use the CSP-safe Critical CSS build and preserve existing optimization`);
    }
  }
  for (const [name,script,expected] of [
    ['Workspace',packageScripts['build:frontend'],'nelvi-secure-critical-css.mjs dist --pwa'],
    ['Compose',packageScripts['build:compose'],'nelvi-secure-critical-css.mjs dist-compose'],
    ['Desktop',desktopBuild,'nelvi-secure-critical-css.mjs dist'],
    ['macOS',macosBuild,'nelvi-secure-critical-css.mjs dist']])
    if(!script.includes(expected))fatal(`${name} build bypasses the shared Critical CSS CSP sanitizer`);
  if (!composeDockerfile.includes('COPY src/tools/nelvi-secure-critical-css.mjs src/tools/nelvi-deferred-styles.js ./tools/'))
    fatal('Compose image omits the shared Critical CSS CSP sanitizer');
  if (!sanitizer.includes('Unknown deferred stylesheet pattern') ||
      !sanitizer.includes('Unexpected inline script') ||
      !sanitizer.includes('ngsw-config') || !externalHelper.includes("link.media = 'all'"))
    fatal('CSP sanitizer must fail closed, regenerate PWA hashes and retain external same-origin helper');
  if (defaultCsp.includes('unsafe-hashes') || !defaultCsp.includes("script-src 'self';"))
    fatal('Critical CSS must not weaken the shared CSP');
}
verifyCspSafeStylesheetBuild(angularBuild);
verifyNginx(frontend,defaultCsp,image);
if(!backendGateway.includes('include /etc/nginx/nelvi/security-headers.conf;')||!backendCompose.includes('security-headers.conf:/etc/nginx/nelvi/security-headers.conf:ro'))fatal('backend-only ingress misses security headers');
for (const field of ["set $nelvi_system_ui_frame_source \"'none'\";", "set $nelvi_system_ui_form_sources \"'self'\";"]) if (!backendGateway.includes(field)) fatal('backend-only ingress lacks the shared CSP variable default: '+field);
verifyAssets(source,client,session,resources);
verifyProxy(local,prod,proxy);
assert.ok(!mainIndex.includes('<style>'),'preboot stylesheet must be external');
assert.ok(!/\bonload\s*=/.test(mainIndex),'frontend index must not use inline event handlers');
const mutated=JSON.parse(JSON.stringify(angularBuild));
mutated.projects.nelvi.architect.build.configurations.production.optimization.styles.inlineCritical=false;
assert.throws(()=>verifyCspSafeStylesheetBuild(mutated),/CSP-safe Critical CSS build/);
assert.throws(()=>verifyNginx(frontend,defaultCsp+" 'unsafe-eval'",image),/too permissive/);
assert.throws(()=>verifyProxy(local.replace('nelvi-docker-read-proxy:','renamed-proxy:'),prod,proxy),/Docker telemetry proxy boundary missing/);
assert.throws(()=>verifyAssets(source,client,session,''),/authorize every request/);
console.log('OK RC11.9 app resources over WebSocket, CSP and Docker proxy isolation with negative mutations');
