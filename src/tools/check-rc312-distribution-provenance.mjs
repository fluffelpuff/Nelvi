import { readFileSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

const store = read('backend/internal/narstore/store.go');
for (const token of [
  'SourceTypeDistribution = "distribution"',
  'SourceTypeDeployment   = "deployment"',
  'SourceTypeManual       = "manual"',
  'InstallDistributionArtifact',
  'SourceTypeManual, false',
  'SourceTypeDeployment, false',
  'func canonicalSourceType(',
  'case "system", "managed":',
  'case "standalone", "bundle":',
  'func (s *Store) PruneDistribution(',
  'distribution > deployment > manual',
]) need(store, token, `NAR provenance store missing ${token}`);
if (store.includes('func (s *Store) InstallSystemArtifact(')) fail('legacy InstallSystemArtifact is still the runtime distribution API');
if (store.includes('func (s *Store) PruneSystem(')) fail('legacy PruneSystem is still the runtime distribution API');
ok('NAR store separates distribution/deployment/manual provenance from artifact kind');

const reconciler = read('backend/internal/server/system_nar.go');
for (const token of ['store.PruneDistribution(desiredIDs)', 'store.ReconcileDistributionArtifact(artifact.filename, artifact.raw, source']) {
  need(reconciler, token, `distribution reconciler missing ${token}`);
}
ok('manifest-selected image artifacts use distribution provenance');

const tests = read('backend/internal/narstore/store_test.go') + read('backend/internal/server/system_nar_test.go') + read('backend/internal/server/app_runtime_test.go');
for (const token of [
  'TestLegacySourceTypesNormalizeToProvenance',
  'SourceTypeManual',
  'SourceTypeDistribution',
  'SourceTypeDeployment',
  'TestDistributionArtifactOutranksDeploymentConflict',
  'installed.SourceType != SourceTypeDistribution',
]) need(tests, token, `provenance regression coverage missing ${token}`);
ok('new provenance values, priority and legacy normalization are regression tested');

const models = read('frontend/src/app/core/nelvi.models.ts');
for (const token of ["'distribution'|'deployment'|'manual'|string"]) need(models, token, 'frontend sourceType model is stale');
if (models.includes("'standalone'|'bundle'|'system'")) fail('frontend still exposes packaging/system values as provenance');
ok('frontend models expose the three provenance values');

const appManager = read('apps/apps/ui/apps.nxsh') + read('apps/apps/locales/de-DE.json');
for (const token of ['fn sourceLabel(string source)', 'sourceLabel(item.sourceType)', '"apps.field.origin": "Herkunft"', 'value={selected.sourceLabel}', '"apps.field.managedSource": "Managed Source"', 'value={selected.managedSource}']) need(appManager, token, `Apps component management does not expose provenance/source generically: ${token}`);
ok('Apps component management presents provenance and managed source generically');


console.log('\nNELVI 1.0 RC3.1.2 DISTRIBUTION PROVENANCE CHECK OK');
