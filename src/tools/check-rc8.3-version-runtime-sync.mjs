import { readFileSync } from 'node:fs';
const fail=m=>{throw new Error(`RC8.3 contract failed: ${m}`)};
const read=rel=>readFileSync(new URL(rel,import.meta.url),'utf8');
const need=(s,t,m)=>{if(!s.includes(t))fail(m)};
const pkg=JSON.parse(read('../package.json'));
const version=read('../../VERSION').trim();
// npm carries the SemVer form YY.MM.R+YYMMDDN of the product version.
const semver=version.replace(/^(\d+\.\d+\.\d+)\.(\d+)$/,'$1+$2');
if(pkg.version!==semver)fail(`version mismatch VERSION=${version} package=${pkg.version}`);
const ui=read('../frontend/src/app/nelvi-version.ts');
need(ui,`NELVI_UI_VERSION = '${version}'`,'compiled UI version stale');
need(read('../apps/settings/ui/settings.nxsh'),'version = info.installedVersion;','Settings must show the installed version');
const launcher=read('../../nelvi');
need(launcher,'build nelvi-metrics-agent nelvi-core nelvi-file-service','backend build does not include metrics-agent');
const compose=read('../../compose.yml');
const composeVersionToken='NELVI_VERSION: "${NELVI_VERSION:-'+version+'}"';
for(const token of [composeVersionToken,'docker/metrics-agent/Dockerfile','docker/frontend/Dockerfile']) need(compose,token,`compose version build arg missing ${token}`);
for(const file of ['../../docker/metrics-agent/Dockerfile','../../docker/core/Dockerfile','../../docker/file-service/Dockerfile','../../docker/frontend/Dockerfile']){const d=read(file);need(d,'org.opencontainers.image.version="$NELVI_VERSION"',`${file} OCI version label missing`);need(d,'org.nelvi.version="$NELVI_VERSION"',`${file} Nelvi version label missing`);}
console.log('RC8.3 runtime/version synchronization contract OK');
