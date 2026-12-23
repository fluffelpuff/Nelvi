import { existsSync, readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');
const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

// RC3.2.4 introduced the immutable release-root assembler. RC6 keeps that
// historical release capability, but the active deployment is now split into
// independently published frontend/core/file-service images.
const assembler=read('tools/assemble-release-image.mjs');
for(const token of ['dist-server/nelvi','dist-server/nelvi-nar','dist-distribution/image','dist-release/image','nelvi.release-image/v1','release.json','forbiddenSuffixes','isSymbolicLink']) {
  need(assembler,token,`release assembler missing ${token}`);
}
ok('historical immutable release assembler remains available for compatibility/release tooling');

if (!existsSync('../docker/legacy/Dockerfile.release.monolith')) fail('pre-RC6 immutable monolith Dockerfile is not archived');
if (existsSync('../docker/Dockerfile.release') || existsSync('../docker/Dockerfile')) fail('pre-RC6 monolith Dockerfiles must not be active in RC6');
ok('pre-RC6 monolithic release image is archived rather than active');

for (const file of ['../docker/frontend/Dockerfile','../docker/core/Dockerfile','../docker/file-service/Dockerfile']) {
  if (!existsSync(file)) fail(`RC6 service Dockerfile missing: ${file}`);
}
const coreDocker=read('../docker/core/Dockerfile');
for(const token of ['ARG NELVI_DISTRIBUTION=nelvi','-output /out/distribution','/app/distribution/','NELVI_DISTRIBUTION_DIR=/app/distribution']) {
  need(coreDocker,token,`RC6 core release boundary missing ${token}`);
}
if (coreDocker.includes('/app/distributions/')) fail('RC6 core image must carry one selected /app/distribution, not a runtime distribution directory');
ok('RC6 core image preserves the one-distribution runtime boundary');

const production=read('../docker/compose.production.yml');
if (/^\s*build:\s*$/m.test(production)) fail('production Compose still compiles Nelvi during deployment');
for (const token of ['NELVI_CORE_IMAGE','NELVI_FILE_SERVICE_IMAGE','NELVI_FRONTEND_IMAGE','nelvi-core:','nelvi-file-service:','nelvi-frontend:']) {
  need(production,token,`production Compose missing finished-image boundary ${token}`);
}
ok('RC6 production Compose consumes three finished service images and does not compile Nelvi');

const pkg=JSON.parse(read('package.json'));
need(pkg.scripts['build:release-image'],'assemble:release-image','release build does not retain immutable-root assembly tooling');
need(pkg.scripts['assemble:release-image'],'assemble-release-image.mjs','release assembler script not wired');
ok('maintainer release tooling remains explicit while deployment topology is split');


console.log('\nNelvi 1.0 RC3.2.4 / RC6 RELEASE IMAGE CONTRACT CHECK OK');
