import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};

const platform=read('frontend/src/app/core/nelvi-client-platform.service.ts');
for(const token of ['fileDataPlaneUrl(path: string)','/_nelvi/files/','return this.serverHttpUrl(`${parsed.pathname}${parsed.search}`)']) need(platform,token,`platform file data-plane resolver missing ${token}`);
const api=read('frontend/src/app/core/nelvi-core-api.service.ts');
need(api,'this.platform.fileDataPlaneUrl(ticket.uploadUrl)', 'browser/desktop upload must use selected Nelvi gateway');
need(api,'this.platform.fileDataPlaneUrl(ticket.downloadUrl)', 'browser/desktop download must use selected Nelvi gateway');
need(api,"ticket.method!=='PUT'", 'upload ticket method must be validated');

const main=read('desktop/electron/main.cjs');
need(main,"require('./backend-proxy.cjs')",'Electron must use the constrained backend proxy policy');
need(main,'backendProxyRequestInit(request)','Electron must forward request body/headers through proxy init');
const electronPackage=JSON.parse(read('desktop/electron/package.json'));
if(!electronPackage.build?.files?.includes('backend-proxy.cjs')) fail('Electron package must include backend-proxy.cjs');

const require=createRequire(import.meta.url);
const {backendProxyPolicy,backendProxyRequestInit}=require('../desktop/electron/backend-proxy.cjs');
for(const [path,method,allowed] of [
  ['/_nelvi/files/upload','PUT',true],
  ['/_nelvi/files/upload','GET',false],
  ['/_nelvi/files/download','GET',true],
  ['/_nelvi/files/download','HEAD',true],
  ['/_nelvi/files/download','PUT',false],
  ['/_nelvi/distribution/branding','GET',true],
  ['/_nelvi/distribution/branding','POST',false]
]){
  if(backendProxyPolicy(path,method).allowed!==allowed) fail(`Electron proxy policy mismatch ${method} ${path}`);
}
const request=new Request('nelvi://app/_nelvi/files/upload',{method:'PUT',headers:{Authorization:'NelviFile test','Content-Type':'application/octet-stream'},body:new Uint8Array([1,2,3]),duplex:'half'});
const init=backendProxyRequestInit(request);
if(init.method!=='PUT'||!init.body||init.headers.get('authorization')!=='NelviFile test') fail('Electron upload proxy did not preserve PUT body/authorization');

const nginx=read('../docker/frontend/nginx.conf');
need(nginx,'location /_nelvi/files/ {','Web gateway file data-plane route missing');
need(nginx,'proxy_pass http://$nelvi_file_service;','Web gateway must route file data plane to file service');
need(nginx,'proxy_request_buffering off;','Web gateway must stream uploads');
const smoke=read('tools/check-websocket-smoke.mjs');
need(smoke,"./cmd/nelvi-smoke-server",'WebSocket smoke must use the split Core/File-Service test host');
need(smoke,'NELVI_FILE_SERVICE_ADDR','WebSocket smoke must start a distinct File-Service listener');
need(smoke,'port: fileServicePort, path: ticket.result.uploadUrl','WebSocket smoke upload must target the File Service, not the Core');
console.log('Nelvi RC6.50 FILE DATA-PLANE ROUTING CHECK OK');
