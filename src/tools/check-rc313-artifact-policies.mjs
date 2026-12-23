import { readFileSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

const manifestSource = read('backend/internal/distribution/manifest.go');
for (const token of [
  'type ArtifactPolicy struct',
  'Required    bool `json:"required"`',
  'Removable   bool `json:"removable"`',
  'Disableable bool `json:"disableable"`',
  'Replaceable bool `json:"replaceable"`',
  'Managed     bool `json:"managed"`',
  'Policy *ArtifactPolicy `json:"policy"`',
  'policy is required',
  'required and removable cannot both be true',
]) need(manifestSource, token, `distribution policy manifest missing ${token}`);
ok('distribution manifest carries explicit independent artifact policy');

const store = read('backend/internal/narstore/store.go');
// Go format aligns fields to the longest name. Verify declarations rather than
// depending on the whitespace width of the surrounding Installation fields.
for (const field of ['Required','Removable','Disableable','Replaceable']) {
  if (!new RegExp(`\\b${field}\\s+bool\\s+\`json:"${field.toLowerCase()}"\``).test(store)) fail(`NAR installation policy field missing ${field}`);
}

for (const token of [
  'type ArtifactPolicy struct',
  'InstallDistributionArtifact(filename string, raw []byte, source string, policy ArtifactPolicy)',
  'policy does not allow disabling',
  'policy does not allow uninstall',
  'if !sameOwner && !existing.Replaceable',
  'out.Mutable = out.Removable || out.Disableable',
  '"required": v.Required',
  '"removable": v.Removable',
  '"disableable": v.Disableable',
  '"replaceable": v.Replaceable',
  'if !policyFieldsPresent',
]) need(store, token, `NAR store policy model missing ${token}`);
if (store.includes('if candidate.Managed && !enabled')) fail('disable lifecycle is still derived from managed');
if (store.includes('if removed.Managed')) fail('uninstall lifecycle is still derived from managed');
ok('NAR lifecycle uses explicit policy instead of provenance/managed shortcuts');

const reconciler = read('backend/internal/server/system_nar.go');
// gofmt aligns struct fields with variable whitespace when their names change.
// Verify the actual declared policy field, not a frozen column width.
if (!/\bpolicy\s+narstore\.ArtifactPolicy\b/.test(reconciler)) fail('distribution reconciler does not declare the artifact policy field');
for (const token of ['Required: selected.Policy.Required', 'Managed: selected.Policy.Managed', 'ReconcileDistributionArtifact(artifact.filename, artifact.raw, source, policy)']) {
  need(reconciler, token, `distribution reconciler does not transport manifest policy: ${token}`);
}
ok('distribution policy reaches NAR installation state');

const manifest = JSON.parse(read('distributions/nelvi/distribution.json'));
const policyKeys = ['required','removable','disableable','replaceable','managed'];
for (const artifact of manifest.artifacts) {
  if (!artifact.policy || typeof artifact.policy !== 'object') fail(`${artifact.path} has no policy`);
  for (const key of policyKeys) if (typeof artifact.policy[key] !== 'boolean') fail(`${artifact.path} policy.${key} is not boolean`);
}
ok('official distribution explicitly declares all five policies for every artifact');

const tests = read('backend/internal/narstore/store_test.go') + read('backend/internal/distribution/manifest_test.go');
for (const token of [
  'TestDistributionPolicyIsIndependentFromProvenance',
  'TestLifecyclePolicyDoesNotDependOnManagedFlag',
  'TestReplaceablePolicyControlsCrossSourceReplacement',
  'TestManifestRejectsTraversalAndDuplicates',
]) need(tests, token, `artifact policy regression coverage missing ${token}`);
ok('policy independence and validation are regression tested');

const models = read('frontend/src/app/core/nelvi.models.ts');
for (const token of ['required:boolean;', 'removable:boolean;', 'disableable:boolean;', 'replaceable:boolean;', 'managed:boolean;']) need(models, token, `frontend installation model missing ${token}`);
const appManager = read('apps/apps/ui/apps.nxsh');
for (const token of ['selected.requiredLabel', 'selected.removableLabel', 'selected.disableableLabel', 'selected.replaceableLabel', 'canDisable: item.enabled && item.disableable', 'canUninstall: item.removable', '"apps.disable", true, installation && selected.canDisable', '"apps.uninstall", true, installation && selected.canUninstall']) need(appManager, token, `Apps policy UI/lifecycle binding missing ${token}`);
ok('Apps component management exposes policy and binds lifecycle actions to the correct policy fields');


console.log('\nNELVI 1.0 RC3.1.3 ARTIFACT POLICY CHECK OK');
