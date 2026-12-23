import { existsSync, readFileSync, statSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

const manifestPath = 'distributions/nelvi/distribution.json';
if (!existsSync(manifestPath) || !statSync(manifestPath).isFile()) fail('official distribution manifest is missing');
const manifest = JSON.parse(read(manifestPath));
if (manifest.schema !== 'nelvi.distribution/v1') fail('distribution manifest schema is not nelvi.distribution/v1');
// Legacy RC numbering is no longer the product's version scheme. Validate
// the canonical distribution against the current source release, not by
// reverse-engineering features from an obsolete package version regex.
const projectVersion = read('VERSION').trim();
const expectedDistributionName = 'Nelvi Workspace';
if (manifest.id !== 'nelvi' || manifest.name !== expectedDistributionName) fail('official distribution identity is invalid');
if (manifest.version !== projectVersion) fail('official distribution version does not match the source VERSION');
const expectedActiveApps = 5;
if (!Array.isArray(manifest.artifacts) || manifest.artifacts.length !== expectedActiveApps) fail(`official distribution must select ${expectedActiveApps} distribution apps`);
const selected = new Set(manifest.artifacts.map(item => item?.path));
const activeIds = ['nelvi.preview','nelvi.music','nelvi.video','nelvi.secrets','nelvi.compose'];
for (const id of activeIds) {
  const path = `artifacts/${id}.napp`;
  if (!selected.has(path)) fail(`distribution manifest does not select ${path}`);
  if (!existsSync(`distributions/nelvi/${path}`)) fail(`selected distribution artifact is missing: ${path}`);
}
for (const id of ['nelvi.admin-center','nelvi.files','nelvi.settings','nelvi.addons','nelvi.background','nelvi.network','nelvi.organizations','nelvi.apps','nelvi.performance','nelvi.users','nelvi.system','nelvi.test-center']) {
  const path = `artifacts/${id}.napp`;
  if (selected.has(path)) fail(`Core-owned or retired app must not be selected: ${path}`);
  if (["nelvi.addons","nelvi.background","nelvi.network","nelvi.organizations"].includes(id) && !existsSync(`distributions/nelvi/${path}`)) fail(`historical source artifact must remain buildable: ${path}`);
}
ok(`official distribution explicitly selects ${expectedActiveApps} distribution apps (Compose optional); embedded Core Admin Center owns apps, users, performance, organization and platform settings while the legacy organizations source remains buildable`);

const distribution = read('backend/internal/distribution/manifest.go');
for (const token of ['ManifestFilename = "distribution.json"', 'SchemaV1         = "nelvi.distribution/v1"', 'decoder.DisallowUnknownFields()', 'validateArtifactPath', 'nar.ExtensionBundle']) {
  need(distribution, token, `distribution manifest loader missing ${token}`);
}
ok('Core has a strict generic distribution manifest loader');

const reconciler = read('backend/internal/server/system_nar.go');
for (const token of ['distribution.Load(root)', 'distribution.ArtifactPath(root, selected.Path)', 'store.PruneDistribution(desiredIDs)', 'ReconcileDistributionArtifact']) {
  need(reconciler, token, `manifest-driven distribution reconciler missing ${token}`);
}
for (const forbidden of ['os.ReadDir(root)', 'systemapps.All()', '"nelvi/internal/systemapps"']) {
  if (reconciler.includes(forbidden)) fail(`Core still derives distribution membership outside the manifest: ${forbidden}`);
}
ok('runtime distribution membership comes from distribution.json instead of directory scanning or a fixed app list');

const config = read('backend/internal/config/config.go');
need(config, 'env("NELVI_DISTRIBUTION_DIR", "./distributions/nelvi")', 'distribution root default is stale');
const docker = read('../docker/core/Dockerfile');
for (const token of [
  'COPY src/distributions /src/distributions',
  'test -f "/src/distributions/$NELVI_DISTRIBUTION/distribution.json"',
  '/out/nelvi-distribution build -source "/src/distributions/$NELVI_DISTRIBUTION" -output /out/distribution',
  'NELVI_DISTRIBUTION_DIR=/app/distribution',
]) need(docker, token, `release image does not carry the selected complete manifest-driven distribution: ${token}`);
ok('runtime image contains the manifest and its artifact tree');

const tests = read('backend/internal/distribution/manifest_test.go') + read('backend/internal/server/system_nar_test.go');
for (const token of ['TestLoadManifest', 'TestManifestRejectsTraversalAndDuplicates', 'TestSystemDistributionInstallsOnlyManifestSelectedArtifacts', 'unlisted artifact was installed']) {
  need(tests, token, `distribution manifest regression coverage missing ${token}`);
}
ok('manifest validation and explicit-selection behavior are regression tested');

console.log('\nNELVI 1.0 RC3.1.0 DISTRIBUTION MANIFEST CHECK OK');
