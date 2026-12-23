import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const need = (s,t,m) => { if (!s.includes(t)) fail(m || `missing ${t}`); };
const version = read('../VERSION').trim();

const angular = JSON.parse(read('angular.json'));
const desktop = angular.projects?.nelvi?.architect?.build?.configurations?.desktop;
if (desktop?.outputHashing !== 'all') fail('desktop Angular assets must use outputHashing=all');
if (desktop?.baseHref !== './') fail('desktop Angular build must retain relative baseHref');

const main = read('desktop/electron/main.cjs');
for (const token of [
  'session.defaultSession.clearCache()',
  "userFile('renderer-build-version')",
  "return 'no-store, max-age=0'",
  "return 'public, max-age=31536000, immutable'",
  "'X-Nelvi-Build-Version'",
  'localRendererResponse(request, file)',
  'nelvi://app/index.html?v=${encodeURIComponent(String(config.version'
]) need(main, token, `desktop cache/build parity missing ${token}`);
if (main.includes('pathToFileURL(file)')) fail('desktop renderer must not delegate local asset caching to file:// fetch');

const prepare = read('desktop/electron/prepare-package.mjs');
need(prepare, 'name="nelvi-build-version"', 'desktop index must carry the packaged build version');

const styles = read('frontend/src/styles.scss');
for (const token of [
  'nelvi-icon.variant-app[data-icon="folder"]',
  'nelvi-icon.variant-app[data-icon="settings"]',
  'nelvi-icon.variant-app[data-icon="app"]',
  'nelvi-icon.variant-app[data-icon="users"]',
  'nelvi-icon.variant-app[data-icon="cpu"]',
  'nelvi-icon.variant-app[data-icon="key"]'
]) need(styles, token, `shared app-icon palette missing ${token}`);

for (const file of ['desktop/electron/main.cjs','desktop/electron/preload.cjs']) {
  const source = read(file);
  if (/variant-app|data-icon\s*=|launcher-app-icon/.test(source)) fail(`${file} must not own launcher/app icon styling`);
}

console.log('Nelvi RC6.33 DESKTOP ASSET PARITY CHECK OK');
