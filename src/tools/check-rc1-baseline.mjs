import { existsSync, readFileSync, readdirSync } from 'node:fs';
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const ok = m => console.log(`OK  ${m}`);
const read = f => readFileSync(f, 'utf8');
const need = (text, token, msg) => { if (!text.includes(token)) fail(msg); };
const forbid = (text, token, msg) => { if (text.includes(token)) fail(msg); };

const store = read('backend/internal/store/store.go');
if (!/\bstateVersion\s*=\s*1\b/.test(store)) fail('Core state baseline is not v1');
forbid(store, 'applyStateMigrationsLocked', 'pre-RC core-state migration path still wired');
if (existsSync('backend/internal/store/migrations.go')) fail('pre-RC state migration registry still exists');
need(read('backend/internal/store/baseline.go'), 'first supported persistence baseline', '1.0 baseline declaration missing');

const pg = read('backend/internal/postgresstate/backend.go');
need(pg, '{1, baselineMigrationName', 'PostgreSQL schema baseline is not v1');
need(pg, 'nelvi-1.0-rc1-baseline', 'PostgreSQL RC1 baseline marker missing');
for (const old of ['worker-leases', 'multi-instance-state-revision', 'multi-organization']) forbid(pg, `"${old}"`, `pre-RC PostgreSQL migration remains: ${old}`);

const cfg = read('backend/internal/config/config.go') + read('backend/cmd/nelvi/persistence.go');
forbid(cfg, 'PostgresImportLocalState', 'pre-RC local-to-Postgres import switch still exists');
forbid(cfg, 'NELVI_POSTGRES_IMPORT_LOCAL_STATE', 'pre-RC local-to-Postgres import env still exists');

const bundle = read('backend/internal/bundle/installer.go');
need(bundle, 'bundleStateVersion', 'bundle state baseline marker missing');
need(bundle, 'bundleStateVersion    = 1', 'bundle state baseline is not v1');
forbid(bundle, 'Legacy direct directories', 'legacy direct bundle discovery remains');
forbid(bundle, 'development/legacy direct-directory', 'legacy bundle asset fallback remains');

const backup = read('backend/internal/backup/backup.go');
need(backup, 'CompatibilityBaseline = "nelvi-1.0"', 'backup compatibility baseline missing');
need(backup, 'manifest.CompatibilityBaseline != CompatibilityBaseline', 'backup baseline validation missing');

const scripts = JSON.parse(read('package.json')).scripts;
if (!String(scripts['check:documentation'] || '').includes('node tools/check-technical-specifications.mjs') ||
    !String(scripts['check:contracts'] || '').includes('npm run check:documentation')) {
  fail('Nelvi 1.0.0 technical API documentation must stay in full-source contract gates');
}
// Nexa-only app authoring is an added security gate, not a retired pre-RC check.
if (!String(scripts['check:managed-apps'] || '').includes('node tools/check-managed-app-authoring.mjs')) {
  fail('managed app authoring security gate must remain mandatory');
}
const oldProdDocs = readdirSync('../docs').filter(n => /^PRODUCTION-TEST-0/.test(n));
if (oldProdDocs.length) fail(`pre-1.0 production test docs remain: ${oldProdDocs.join(', ')}`);

ok('1.0 RC1 is the first supported state/schema/bundle/backup baseline');
console.log('\nNelvi 1.0 RC1 BASELINE CHECK OK');
