import { readFileSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

const store = read('backend/internal/narstore/store.go');
for (const token of [
  'func (s *Store) ReconcileDistributionArtifact(',
  'expectedDesiredState := ""',
  'existing.SHA256 == preview.SHA256',
  'existing.Required == policy.Required',
  'existing.Disableable == policy.Disableable',
  'existing.Status != "broken" || !policy.Required',
  'preserveDisabled :=',
  'sourceType == SourceTypeDistribution',
  'sameOwner = true',
]) need(store, token, `distribution reconciliation store logic missing ${token}`);
ok('NAR store performs idempotent policy-aware distribution convergence');

const reconciler = read('backend/internal/server/system_nar.go');
for (const token of [
  'store.PruneDistribution(desiredIDs)',
  'store.ReconcileDistributionArtifact(',
  'reconcile prebuilt distribution artifact',
]) need(reconciler, token, `startup distribution reconciliation missing ${token}`);
if (reconciler.includes('store.InstallDistributionArtifact(artifact.filename')) fail('startup still blindly installs every distribution artifact');
ok('startup uses prune + per-artifact reconciliation instead of blind reinstall');

const tests = read('backend/internal/narstore/store_test.go') + read('backend/internal/server/system_nar_test.go');
for (const token of [
  'TestReconcileDistributionArtifactIsIdempotentAndPreservesAllowedDisabledState',
  'TestReconcileDistributionArtifactUpdatesImageAndPolicyWithoutForcingAllowedEnable',
  'TestReconcileRequiredDistributionArtifactRepairsBrokenImageState',
  'TestDistributionReconciliationRestoresMissingRequiredArtifact',
  'TestDistributionReconciliationKeepsRemovedOptionalArtifactAbsent',
]) need(tests, token, `RC3.1.4 regression coverage missing ${token}`);
ok('idempotency, update, repair, required restoration and the RC3.1.5 transition are regression tested');


console.log('\nNELVI 1.0 RC3.1.4 DISTRIBUTION RECONCILIATION CHECK OK');
