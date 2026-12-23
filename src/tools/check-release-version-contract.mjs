import {existsSync, readFileSync, readdirSync} from 'node:fs';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {readReleaseContract} from './release-contract.mjs';
import {parseVersion,npmVersionForBuild} from './build-version-registry.mjs';

// Run against the full repository (not the deliberately isolated frontend
// Docker stage, which has no backend, root VERSION, or deployment files).
export const projectRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const parse = value => {
  const rc = /^1\.0\.0-rc\.(\d+)\.(\d+)$/.exec(value);
  if (rc) return {kind:0, major:Number(rc[1]), minor:Number(rc[2])};
  // Earlier immutable releases stay in the audit ledger unchanged. New builds
  // exclusively use YYMMDD followed by an unpadded positive daily number.
  const legacyCandidate = /^(\d{2})\.(0[1-9]|1[0-2])\.(0|[1-9]\d{0,2})\.(\d{8})(\d{3})$/.exec(value);
  const legacy = legacyCandidate && legacyCandidate[1] === legacyCandidate[4].slice(2,4) && legacyCandidate[2] === legacyCandidate[4].slice(4,6) ? legacyCandidate : null;
  if (!legacy) {
    const parsed=parseVersion(value);
    return {kind:1,date:Number(parsed.day),sequence:parsed.sequence,revision:parsed.revision,productSeries:parsed.productSeries,current:true};
  }
  const day=legacy[4], sequence=Number(legacy[5]), revision=Number(legacy[3]);
  const date=new Date(`${day.slice(0,4)}-${day.slice(4,6)}-${day.slice(6,8)}T00:00:00.000Z`);
  if (!Number.isFinite(date.getTime()) || date.toISOString().slice(0,10).replaceAll('-','')!==day || sequence<1)
    throw Error(`Invalid historical Nelvi build date/counter: ${value}`);
  return {kind:1,date:Number(day),sequence,revision,productSeries:`${legacy[1]}.${legacy[2]}`,current:false};
};
export const npmPackageVersion = version => {
  const v=parse(version);
  if(v.kind!==1) throw Error('Only dated Nelvi builds have an npm projection');
  if(v.current) return npmVersionForBuild(version);
  const day=String(v.date);
  return `${v.productSeries.split('.').map(Number).join('.')}.${v.revision}+${day.slice(2)}${v.sequence}`;
};
// Historical ledger follows build issuance order across product release series.
// The host update comparator follows product-version order instead.
export const compare = (a,b) => {
  const left=parse(a), right=parse(b);
  if(left.kind !== right.kind) return left.kind-right.kind;
  return left.kind === 0 ? (left.major-right.major || left.minor-right.minor) :
    (left.date-right.date || left.sequence-right.sequence || left.revision-right.revision);
};
export function assertReleaseHistory(ledger, version) {
  if (ledger.schema !== 1 || ledger.product !== 'nelvi' || ledger.publicVersion !== '1.0.0')
    throw Error('Invalid internal release ledger');
  if (ledger.currentVersion !== version) throw Error(`Release ledger mismatch: ${ledger.currentVersion} != ${version}`);
  if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(ledger.releaseName)) throw Error('Invalid archive release name');
  const parsedCurrent = parse(version);
  if(parsedCurrent.kind !== 1 || !parsedCurrent.current) throw Error('New Nelvi builds must use the short YYMMDD + unpadded counter schema');
  const seen=new Set();
  let previous;
  for(const item of ledger.previousVersions) {
    parse(item.version);
    if(seen.has(item.version)) throw Error(`Duplicate release number: ${item.version}`);
    seen.add(item.version);
    if(previous && compare(previous,item.version)>=0) throw Error('Release ledger must be strictly increasing');
    previous=item.version;
  }
  if(seen.has(version) || (previous && compare(previous,version)>=0))
    throw Error(`Reused or non-incremented release number: ${version}`);
  return true;
}

export function checkReleaseVersion(root = projectRoot) {
  const read = name => readFileSync(path.join(root, name), 'utf8');
  const json = name => JSON.parse(read(name));
  const version = read('VERSION').trim();
  parse(version);
  const ledger = json('.internal/releases/versions.json');
  assertReleaseHistory(ledger, version);
  const contract=readReleaseContract(path.join(root,'src/release-contract.json'));
  if(contract.version!==version || contract.releaseType!==ledger.releaseType) throw Error('source release declaration mismatch');
  const need = (ok, message) => {if (!ok) throw Error(`Nelvi release version contract: ${message}`);};
  const ver = name => need(json(name).version === version, `${name} must use ${version}`);
  const packageVersion=npmPackageVersion(version);
  const npmver = name => need(json(name).version === packageVersion, `${name} must use SemVer ${packageVersion}`);
  npmver('src/package.json');
  npmver('src/package-lock.json');
  need(json('src/package-lock.json').packages?.['']?.version === packageVersion, 'npm root lockfile version mismatch');
  npmver('src/desktop/electron/package.json');
  const electronLock = 'src/desktop/electron/package-lock.json';
  if (existsSync(path.join(root,electronLock))) {
    npmver(electronLock);
    need(json(electronLock).packages?.['']?.version === packageVersion, 'Electron root lockfile mismatch');
  }
  for (const dir of readdirSync(path.join(root, 'src/apps'))) {
    const app = `src/apps/${dir}/app.json`;
    if (existsSync(path.join(root, app))) ver(app);
  }
  for (const dir of readdirSync(path.join(root, 'src/distributions'))) {
    const distribution = `src/distributions/${dir}/distribution.json`;
    if (existsSync(path.join(root, distribution))) ver(distribution);
  }
  need(json('src/ngsw-config.json').appData?.nelvi?.version === version, 'service worker appData version mismatch');
  const catalog=read('src/backend/internal/systemapps/catalog_generated.go');
  const appVersions=[...catalog.matchAll(/Version: "([^"]+)"/g)];
  need(appVersions.length>0 && appVersions.every(match=>match[1]===version), 'generated system-app catalog version mismatch');
  const compiled=read('src/frontend/src/app/nelvi-distribution-config.ts');
  need(compiled.includes(`"version": "${version}"`), 'compiled distribution version mismatch');
  const ui = read('src/frontend/src/app/nelvi-version.ts');
  need(ui.includes(`NELVI_RELEASE_TYPE = ${JSON.stringify(contract.releaseType)}`), 'compiled UI release type mismatch');
  const descriptor=json('src/frontend/public/nelvi-frontend-version.json');
  need(descriptor.version===version && descriptor.releaseType===contract.releaseType && descriptor.buildMode==='MAIN' && descriptor.implementation===contract.implementation, 'source frontend build descriptor mismatch');
  need(ui.includes(`NELVI_UI_VERSION = '${version}'`), 'compiled UI version mismatch');
  need(ui.includes(`Nelvi-${version}-${ledger.releaseName}`), 'UI build marker mismatch');
  need(read('src/frontend/src/index.html').includes(`<meta name="nelvi-ui-version" content="${version}">`), 'index meta version mismatch');
  const go = read('src/backend/internal/buildinfo/version.go');
  need(go.includes(`ReleaseType = ${JSON.stringify(contract.releaseType)}`), 'compiled Core release type mismatch');
  need(go.includes(`Version = "${version}"`), 'Go Core version mismatch');
  need(go.includes(`Build   = "Nelvi-${version}-${ledger.releaseName}"`), 'Go Core build marker mismatch');
  const compose = read('compose.yml');
  need((compose.match(/NELVI_VERSION:-[^}]+/g) || []).every(v => v === `NELVI_VERSION:-${version}`), 'Compose build arguments mismatch');
  need((compose.match(/NELVI_VERSION:-/g) || []).length >= 4, 'Missing Compose versioned build arguments');
  const production = read('docker/compose.production.yml');
  const env = read('.env.example');
  for (const service of ['nelvi-core','nelvi-frontend','nelvi-file-service','nelvi-metrics-agent','nelvi-service-controller']) {
    need(production.includes(`${service}:${version}`), `Production Compose tag outdated: ${service}`);
    need(env.includes(`${service}:${version}`), `.env.example tag outdated: ${service}`);
  }
  // NDK is independently versioned. Its own release is not rewritten here.
  const ndkVersion = json('ndk/vscode/extension/package.json').version;
  need(/^\d+\.\d+\.\d+/.test(ndkVersion), 'Independent NDK extension version invalid');
  return {version, archive:`Nelvi-${version}-${ledger.releaseName}.zip`, independentNdkVersion:ndkVersion};
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const result = checkReleaseVersion();
  console.log(`OK Nelvi ${result.version} version consistency, unique release ledger, metadata and Docker tags; NDK ${result.independentNdkVersion} independent`);
}
