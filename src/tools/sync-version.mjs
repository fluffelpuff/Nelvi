import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { npmVersionForBuild } from './build-version-registry.mjs';
import { releaseContract, selectLedgerSeries } from './release-contract.mjs';

const args=process.argv.slice(2);
if (args.length && (args.length!==1 || args[0]!=='--build-metadata-only')) throw Error('unknown version sync option');
const metadataOnly=args.includes('--build-metadata-only');
const root = path.resolve('..');
const version = fs.readFileSync(path.join(root, 'VERSION'), 'utf8').trim();
// npm/Electron require SemVer (three numeric segments). Keep the full immutable
// Docker build version in VERSION, app metadata, UI and Core; encode the same
// release identity as SemVer build metadata for package managers.
const npmVersion = npmVersionForBuild(version);
// A single source of truth: never hardcode one release-name branch per ZIP.
const ledger = JSON.parse(fs.readFileSync(path.join(root, '.internal/releases/versions.json'), 'utf8'));
if (ledger.currentVersion !== version || !/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(ledger.releaseName))
  throw new Error('release ledger and VERSION must agree before syncing');
const selected = selectLedgerSeries(ledger);
const contract = releaseContract(version, selected.releaseType);
fs.writeFileSync('release-contract.json', JSON.stringify(contract,null,2)+'\n');
const buildSuffix = ledger.releaseName;
const build = `Nelvi-${version}-${buildSuffix}`;
// Keep src/VERSION aligned with the repository release: full Compose contracts read both.
fs.writeFileSync('VERSION', version + '\n');

const writeJson = (file, mutate) => {
  const data = JSON.parse(fs.readFileSync(file, 'utf8'));
  mutate(data);
  fs.writeFileSync(file, JSON.stringify(data, null, 2) + '\n');
};

writeJson('package.json', x => x.version = npmVersion);
writeJson('package-lock.json', x => { x.version = npmVersion; if (x.packages?.['']) x.packages[''].version = npmVersion; });
if (fs.existsSync('desktop/electron/package.json')) writeJson('desktop/electron/package.json', x => x.version = npmVersion);
if (fs.existsSync('desktop/electron/package-lock.json')) writeJson('desktop/electron/package-lock.json', x => { x.version = npmVersion; if (x.packages?.['']) x.packages[''].version = npmVersion; });
for (const dir of fs.readdirSync('apps')) {
  const file = path.join('apps', dir, 'app.json');
  if (fs.existsSync(file)) writeJson(file, x => x.version = version);
}
for (const dir of fs.readdirSync('distributions')) {
  const file = path.join('distributions', dir, 'distribution.json');
  if (fs.existsSync(file)) writeJson(file, x => x.version = version);
}
fs.writeFileSync('frontend/public/nelvi-frontend-version.json', JSON.stringify({...contract,buildMode:'MAIN'},null,2)+'\n');
fs.writeFileSync('frontend/src/app/nelvi-release-build.ts', '// Generated from the canonical release contract at build time.\nexport const NELVI_BUILD_MODE = "MAIN";\n');
fs.writeFileSync('frontend/src/app/workspace-release-tools.ts',"// Generated from the canonical release contract at build time.\nimport type { Type } from '@angular/core';\nexport const workspaceReleaseTool: Type<unknown> | null = null;\n");
fs.writeFileSync('frontend/src/app/core/workspace-diagnostics.ts',"// Generated from the canonical release contract at build time.\nexport * from './workspace-diagnostics-main';\n");
fs.writeFileSync('frontend/src/app/nelvi-version.ts', `export const NELVI_UI_VERSION = '${version}';\nexport const NELVI_BUILD_MARKER = '${build}';\nexport const NELVI_RELEASE_TYPE = ${JSON.stringify(contract.releaseType)};\n`);
const ngswFile = 'ngsw-config.json';
if (fs.existsSync(ngswFile)) writeJson(ngswFile, x => { if (x.appData?.nelvi) x.appData.nelvi.version = version; });
const indexFile='frontend/src/index.html';
let index=fs.readFileSync(indexFile,'utf8');
index=index.replace(/<meta name="nelvi-ui-version" content="[^"]*">/, `<meta name="nelvi-ui-version" content="${version}">`);
fs.writeFileSync(indexFile,index);

const replaceRootVersion = (relative, replacements) => {
  const file = path.join(root, relative);
  let source = fs.readFileSync(file, 'utf8');
  for (const [pattern, replacement] of replacements) source = source.replace(pattern, replacement);
  fs.writeFileSync(file, source);
};
replaceRootVersion('.env.example', [
  [/^NELVI_CORE_IMAGE=.*$/m, `NELVI_CORE_IMAGE=nelvi-core:${version}`],
  [/^NELVI_FILE_SERVICE_IMAGE=.*$/m, `NELVI_FILE_SERVICE_IMAGE=nelvi-file-service:${version}`],
  [/^NELVI_FRONTEND_IMAGE=.*$/m, `NELVI_FRONTEND_IMAGE=nelvi-frontend:${version}`],
  [/^NELVI_SERVICE_CONTROLLER_IMAGE=.*$/m, `NELVI_SERVICE_CONTROLLER_IMAGE=nelvi-service-controller:${version}`],
  [/^NELVI_METRICS_AGENT_IMAGE=.*$/m, `NELVI_METRICS_AGENT_IMAGE=nelvi-metrics-agent:${version}`],
  [/^NELVI_DOCKER_READ_PROXY_IMAGE=.*$/m, `NELVI_DOCKER_READ_PROXY_IMAGE=nelvi-docker-read-proxy:${version}`],
]);
replaceRootVersion('compose.yml', [
  [/NELVI_VERSION:-[^}]+/g, `NELVI_VERSION:-${version}`],
  [/\$\{NELVI_SERVICE_CONTROLLER_IMAGE:-nelvi-service-controller:[^}]+\}/g, match => match.replace(/nelvi-service-controller:[^}]+/, `nelvi-service-controller:${version}`)],
]);
replaceRootVersion('docker/compose.production.yml', [
  [/\$\{NELVI_[A-Z_]+_IMAGE:-nelvi-core:[^}]+\}/g, match => match.replace(/nelvi-core:[^}]+/, `nelvi-core:${version}`)],
  [/\$\{NELVI_[A-Z_]+_IMAGE:-nelvi-file-service:[^}]+\}/g, match => match.replace(/nelvi-file-service:[^}]+/, `nelvi-file-service:${version}`)],
  [/\$\{NELVI_[A-Z_]+_IMAGE:-nelvi-frontend:[^}]+\}/g, match => match.replace(/nelvi-frontend:[^}]+/, `nelvi-frontend:${version}`)],
  [/\$\{NELVI_[A-Z_]+_IMAGE:-nelvi-metrics-agent:[^}]+\}/g, match => match.replace(/nelvi-metrics-agent:[^}]+/, `nelvi-metrics-agent:${version}`)],
  [/\$\{NELVI_[A-Z_]+_IMAGE:-nelvi-docker-read-proxy:[^}]+\}/g, match => match.replace(/nelvi-docker-read-proxy:[^}]+/, `nelvi-docker-read-proxy:${version}`)],
  [/\$\{NELVI_SERVICE_CONTROLLER_IMAGE:-nelvi-service-controller:[^}]+\}/g, match => match.replace(/nelvi-service-controller:[^}]+/, `nelvi-service-controller:${version}`)],
]);

fs.mkdirSync('backend/internal/buildinfo',{recursive:true});
fs.writeFileSync('backend/internal/buildinfo/version.go', `package buildinfo\n\nconst (\n\tVersion = "${version}"\n\tBuild   = "${build}"\n\tReleaseType = ${JSON.stringify(contract.releaseType)}\n)\n${contract.releaseType==='Stable'?'\n// Stable cannot be compiled with the developer build tag.\nvar _ [0-int(developerBuild)]struct{}\n':''}\n`);
console.log(`synced Nelvi version ${version}`);

// Native Go host preview shares the same immutable release identity.
fs.mkdirSync(path.join(root, 'host', 'internal', 'commands'), {recursive: true});
fs.writeFileSync(path.join(root, 'host', 'internal', 'commands', 'version.go'), `package commands\n\nconst Version = "${version}"\nconst ReleaseType = ${JSON.stringify(contract.releaseType)}\n`);

// The fixed, opt-in smoke recipe pins the exact versioned Admin Center NAPP.
// Refresh that proof only in the maintainer's explicit version sync. Never
// authorize a different service, route or policy at installation time.
if (!metadataOnly) {
const smokeRoot = 'distributions/nelvi-phase6-smoke';
const smokePath = path.join(smokeRoot, 'distribution.json');
const smoke = JSON.parse(fs.readFileSync(smokePath,'utf8'));
const surface = smoke.systemUiSurfaces?.[0];
if (smoke.id !== 'nelvi.phase6-smoke' || smoke.systemUiSurfaces.length !== 1 ||
    surface.appId !== 'nelvi.admin-center' || surface.appArtifactPath !== 'artifacts/nelvi.admin-center.napp' ||
    surface.serviceId !== 'org.nelvi.system-surface-smoke' || surface.serviceArtifactPath !== 'artifacts/org.nelvi.system-surface-smoke.nservice' ||
    surface.route !== '/ui/' || surface.permission !== 'nelvi.system.read')
  throw Error('Unexpected smoke distribution authority; refusing to refresh pin');
const buildSmoke = spawnSync('go', ['run','-C','backend','./cmd/nelvi-nar','repo-apps','-root','..','-distribution','nelvi-phase6-smoke'], {stdio:'inherit'});
if (buildSmoke.status !== 0) throw Error('Could not rebuild the versioned smoke caller');
const sha = filename => createHash('sha256').update(fs.readFileSync(path.join(smokeRoot,filename))).digest('hex');
if (sha(surface.serviceArtifactPath) !== surface.serviceSha256) throw Error('Smoke service bytes changed; explicit authority review required');
surface.appSha256 = sha(surface.appArtifactPath);
fs.writeFileSync(smokePath, JSON.stringify(smoke,null,2)+'\n');
}
// Refresh committed derived metadata from the canonical versioned manifests.
for (const args of [
  ['tools/generate-system-app-catalog.mjs'],
  ['tools/generate-client-build-config.mjs','--branding-only','--distribution','nelvi'],
]) {
  const generated = spawnSync(process.execPath,args,{stdio:'inherit'});
  if (generated.status !== 0) throw Error(`Could not regenerate ${args[0]}`);
}

