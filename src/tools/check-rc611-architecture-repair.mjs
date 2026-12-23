import { existsSync, readFileSync, readdirSync } from 'node:fs';
const fail=m=>{throw new Error(m)}; const read=p=>readFileSync(p,'utf8'); const must=(v,m)=>{if(!v)fail(m); console.log('OK ',m)};
const version=read('../VERSION').trim();

const top=read('frontend/src/app/shell/topbar/nelvi-topbar.component.html');
const order=['class="start-launcher"','class="topbar-search-foundation"','class="topbar-notifications','class="topbar-task-list"','class="topbar-system-area"'].map(x=>top.indexOf(x));
must(order.every(x=>x>=0)&&order.every((x,i)=>i===0||x>order[i-1]),'taskbar order is Start -> Search -> Notifications -> Windows -> Theme/Tasks');

const filesCtl=read('apps/files/ui/files.nxsh');
must(filesCtl.includes('files.delete-selection'),'Files context menu has a real selection delete action');

const cluster=read('backend/internal/cluster/registry.go')+read('backend/cmd/nelvi/cluster.go');
for(const token of ['NodeFileService = "file-service"','case cluster.NodeFileService','return []string{"file-data-plane"}']) must(cluster.includes(token),`file-service cluster contract contains ${token}`);
const server=read('backend/internal/server/server.go');
const start=server.indexOf('func (s *Server) runFileServiceMaintenance'); const end=server.indexOf('\nfunc (s *Server) handleWebSocket',start); const loop=server.slice(start,end);
for(const forbidden of ['s.workers.Run','s.services.Run','s.consumeEvents','s.runNARScheduler','s.consumeNARWorkerEvents']) must(!loop.includes(forbidden),`file-service maintenance does not run ${forbidden}`);
const main=read('backend/cmd/nelvi/main.go');
must(main.includes('server.NewFileService(cfg'),'file-service uses its dedicated minimal constructor');
const fileDocker=read('../docker/file-service/Dockerfile');
// Only the final stage ships; the build stage embeds the core apps into the shared binary.
const fileRuntime=fileDocker.slice(fileDocker.lastIndexOf('\nFROM '));
for(const forbidden of ['COPY src/apps','COPY src/distributions','COPY src/examples','nelvi-distribution','nelvi-nar','php-cli','/app/distribution','NELVI_NAR_STORE_DIR','NELVI_BUNDLE_DIR']) must(!fileRuntime.includes(forbidden),`file-service image excludes control-plane payload ${forbidden}`);
must(fileDocker.includes('COPY src/backend ./'),'file-service image builds only backend source');

const production=read('../docker/compose.production.yml');
for(const token of ['nelvi-core:','nelvi-file-service:','nelvi-frontend:']) must(production.includes(token),`production compose contains ${token.slice(0,-1)}`);
for(const forbidden of ['nelvi-a:','nelvi-b:','gateway:']) must(!production.includes(forbidden),`production compose no longer contains pre-RC6 service ${forbidden.slice(0,-1)}`);
for(const legacy of ['../docker/Dockerfile','../docker/Dockerfile.release','../docker/compose.postgres.yml']) must(!existsSync(legacy),`${legacy} is not an active monolithic path`);
must(existsSync('../docker/legacy/README.md'),'pre-RC6 Docker paths are explicitly archived');

const envExample=read('../.env.example');
for(const token of [`nelvi-core:${version}`,`nelvi-file-service:${version}`,`nelvi-frontend:${version}`]) must(envExample.includes(token),`.env.example image tag matches VERSION: ${token}`);
for(const token of [`nelvi-core:${version}`,`nelvi-file-service:${version}`,`nelvi-frontend:${version}`]) must(production.includes(token),`production image tag matches VERSION: ${token}`);

const pkg=JSON.parse(read('package.json'));
must(pkg.version===version.replace(/^(\d+\.\d+\.\d+)\.(\d+)$/,'$1+$2'),'package version is the SemVer form of VERSION');
for(const required of ['check:rc60','check:rc61','check:rc611']) must(!!pkg.scripts?.[required],`package script ${required} is wired`);
for(const dir of readdirSync('apps')){const p=`apps/${dir}/app.json`;if(existsSync(p))must(JSON.parse(read(p)).version===version,`${dir} app version matches VERSION`)}
for(const name of ['nelvi','nelvi-minimal'])must(JSON.parse(read(`distributions/${name}/distribution.json`)).version===version,`${name} distribution version matches VERSION`);
const buildinfo=read('backend/internal/buildinfo/version.go');must(buildinfo.includes(`Version = "${version}"`),'Go buildinfo version matches VERSION');
const uiVersion=read('frontend/src/app/nelvi-version.ts');must(uiVersion.includes(`NELVI_UI_VERSION = '${version}'`),'frontend version matches VERSION');
console.log('\nNelvi RC6.1.1 ARCHITECTURE REPAIR CHECK OK');
