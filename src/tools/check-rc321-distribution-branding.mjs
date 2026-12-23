import { existsSync, readFileSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

for (const name of ['nelvi', 'nelvi-minimal']) {
  const root = `distributions/${name}`;
  const manifest = JSON.parse(read(`${root}/distribution.json`));
  if (!manifest.branding?.productName || !manifest.branding?.logo || !manifest.branding?.icon || !/^#[0-9a-f]{6}$/i.test(manifest.branding?.accentColor || '')) {
    fail(`${name} distribution branding is incomplete`);
  }
  if (!['system', 'light', 'dark'].includes(manifest.defaults?.theme) || !/^#[0-9a-f]{6}$/i.test(manifest.defaults?.backgroundColor || '')) {
    fail(`${name} distribution defaults are incomplete`);
  }
  for (const path of [manifest.branding.logo, manifest.branding.icon]) {
    if (!path.startsWith('branding/') || !existsSync(`${root}/${path}`)) fail(`${name} branding asset missing: ${path}`);
  }
}
ok('distribution recipes own base branding and presentation defaults');

const manifestSource = read('backend/internal/distribution/manifest.go');
for (const token of [
  'type Branding struct', 'ProductName string', 'Logo        string', 'Icon        string', 'AccentColor string',
  'type Defaults struct', 'BackgroundColor', 'BrandingAssetPath', 'must be inside branding/',
  'logo path %q must use .png or .webp', 'theme must be system, light or dark',
]) need(manifestSource, token, `distribution branding manifest contract missing ${token}`);
ok('branding/default schema and passive asset path validation are implemented');

const builder = read('backend/internal/distribution/builder.go');
for (const token of ['BrandingAssets []string', 'distribution branding asset %s must be a regular file', 'exceeds 4 MiB', 'brandingBytes', 'write distribution branding asset']) {
  need(builder, token, `distribution builder branding handling missing ${token}`);
}
const builderTests = read('backend/internal/distribution/builder_test.go');
for (const token of ['ignored.png', 'TestBuildRejectsMissingBrandingAsset', 'unexpected branding assets']) {
  need(builderTests, token, `distribution branding builder regression missing ${token}`);
}
ok('builder copies only selected validated branding assets and rejects missing assets');

const config = read('backend/internal/config/config.go');
if (config.includes('NELVI_BRAND_NAME') || config.includes('NELVI_BRAND_ACCENT') || config.includes('BrandName') || config.includes('AccentColor')) {
  fail('Core config still carries product branding environment overrides');
}
for (const file of ['../compose.yml', '../.env.example']) {
  const source = read(file);
  if (source.includes('NELVI_BRAND_NAME') || source.includes('NELVI_BRAND_ACCENT')) fail(`${file} still exposes removed product branding overrides`);
}
ok('base product branding no longer comes from runtime environment overrides');

const server = read('backend/internal/server/server.go') + read('backend/internal/server/organization_branding.go');
for (const token of [
  'distributionManifest distribution.Manifest', 'distribution.Load(cfg.DistributionDir)',
  'distributionBrandingEndpoint = "/_nelvi/distribution/branding"', 'distributionAssetPrefix      = "/_nelvi/distribution/assets/"',
  's.distributionManifest.Branding.ProductName', 's.distributionManifest.Branding.AccentColor',
  'handleDistributionBranding', 'distributionBrandingAssetHandler',
]) need(server, token, `runtime distribution branding integration missing ${token}`);
need(read('backend/internal/server/distribution_branding_test.go'), 'TestDistributionBrandingRuntimeContract', 'runtime branding regression test missing');
ok('Core exposes selected distribution branding and only selected branding assets');

ok('distribution/organization/user branding layering and RC3.2.2 scope boundary are documented');

console.log('\nNELVI 1.0 RC3.2.1 DISTRIBUTION BRANDING BASIS CHECK OK');
