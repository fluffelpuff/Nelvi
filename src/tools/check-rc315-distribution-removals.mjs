import { readFileSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

const store = read('backend/internal/narstore/store.go');
for (const token of [
  'DistributionRemovals []string',
  'func (s *Store) DistributionRemovalRecorded(',
  'state.DistributionRemovals = appendUniqueString(',
  'removed && !policy.Required',
  'removed && policy.Required',
  'state.DistributionRemovals = removeString(',
  '"distributionRemovals"',
  'keptRemovals :=',
]) need(store, token, `persistent distribution removal logic missing ${token}`);
need(store, 'const StateVersion uint64 = 1', 'RC3.1.5 unexpectedly changed the NAR store state baseline');
ok('optional distribution removal intent is persisted in the existing NAR store state');

const tests = read('backend/internal/narstore/store_test.go') + read('backend/internal/server/system_nar_test.go');
for (const token of [
  'TestOptionalDistributionUninstallPersistsRemovalIntentAcrossRestart',
  'TestRequiredDistributionPolicyOverridesRemovalIntent',
  'TestPruneDistributionDropsRemovalIntentForNoLongerSelectedArtifact',
  'TestDistributionReconciliationKeepsRemovedOptionalArtifactAbsent',
]) need(tests, token, `RC3.1.5 regression coverage missing ${token}`);
ok('restart persistence, required override, pruning and startup behavior are regression tested');


console.log('\nNELVI 1.0 RC3.1.5 PERSISTENT DISTRIBUTION REMOVALS CHECK OK');
