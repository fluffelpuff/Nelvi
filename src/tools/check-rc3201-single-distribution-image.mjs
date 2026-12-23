import { existsSync, readFileSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

for (const root of ['distributions/nelvi', 'distributions/nelvi-minimal']) {
  if (!existsSync(`${root}/distribution.json`)) fail(`distribution recipe missing: ${root}`);
}
ok('repository may contain multiple build-time distribution recipes');

const pkg = JSON.parse(read('package.json'));
if (pkg.scripts?.['build:distributions']) fail('normal build must not materialize multiple runtime distributions at once');
for (const name of ['build:distribution', 'build:distribution:nelvi', 'build:distribution:nelvi-minimal']) {
  need(pkg.scripts?.[name] ?? '', 'build-image-distribution.mjs', `${name} must use the single-image distribution builder`);
}
const selector = read('tools/build-image-distribution.mjs');
for (const token of [
  "process.env.NELVI_DISTRIBUTION || 'nelvi'",
  "let output = 'dist-distribution/image'",
  "join('distributions', selected)",
  "./cmd/nelvi-distribution','build'",
]) need(selector, token, `selected-distribution builder missing ${token}`);
ok('local build materializes exactly one selected recipe to one image staging tree');

const docker = read('../docker/core/Dockerfile');
for (const token of [
  'ARG NELVI_DISTRIBUTION=nelvi',
  'COPY src/distributions /src/distributions',
  'test -f "/src/distributions/$NELVI_DISTRIBUTION/distribution.json"',
  '-source "/src/distributions/$NELVI_DISTRIBUTION" -output /out/distribution',
  'COPY --from=build --chown=65532:65532 /out/distribution/ /app/distribution/',
  'NELVI_DISTRIBUTION_DIR=/app/distribution',
]) need(docker, token, `Docker single-distribution image boundary missing ${token}`);
if (docker.includes('/app/distributions/')) fail('runtime image must not contain a directory of selectable distributions');
ok('Docker build selects one recipe and runtime receives one /app/distribution tree');

for (const file of ['../compose.yml', '../docker/legacy/compose.production.monolith.yml', '../docker/legacy/compose.multi-instance.pre-rc611.yml']) {
  const compose = read(file);
  if (/^\s*build:\s*$/m.test(compose)) {
    need(compose, 'NELVI_DISTRIBUTION: "${NELVI_DISTRIBUTION:-nelvi}"', `${file} source-build mode does not pass the build-time distribution selector`);
  } else {
    need(compose, 'NELVI_IMAGE', `${file} image-only mode does not reference a finished image`);
  }
}
ok('deployment keeps distribution selection outside the running Nelvi instance');


console.log('\nNELVI 1.0 RC3.2.0.1 SINGLE DISTRIBUTION IMAGE CHECK OK');
