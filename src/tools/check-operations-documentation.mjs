#!/usr/bin/env node
// Full-monorepo, source-backed operations/NDK docs contract for Nelvi 1.0.0.
// This must NOT be run in the Docker frontend-only source scope.
import { readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const read = p => readFileSync(join(root,p),'utf8');
const fail = message => { throw new Error('Nelvi 1.0.0 operator documentation contract: ' + message); };
const pages = ['INSTALLATION.md','CONFIGURATION.md','OPERATIONS.md','SECURITY.md','BACKUP-RESTORE.md'];
const manifest = JSON.parse(read('docs/public/manifest.json'));
const docs = new Map(pages.map(p => [p,read('docs/public/'+p)]));
const get = p => docs.get(p);
function requireContent(source, content, fragment) {
  if (!content.includes(fragment)) fail(source+' does not document '+JSON.stringify(fragment));
}
function checkPageNames() {
  if (manifest.version !== '1.0.0' || manifest.status !== 'draft' && manifest.status !== 'approved') fail('public manifest/version invalid');
  for (const page of pages) {
    if (!manifest.documents.includes(page)) fail('manifest is missing mandatory operations page '+page);
    requireContent(page, get(page), 'Nelvi 1.0.0');
    requireContent('README.md',read('docs/public/README.md'),']('+page+')');
    requireContent('DEPLOYMENT.md',read('docs/public/DEPLOYMENT.md'),']('+page+')');
  }
}
function checkCLI(commands, documentation, page) {
  for (const name of commands) {
    if (!documentation.includes(name)) fail(page+' missing source-supported command '+name);
  }
}
function sourceContracts() {
  const compose=read('compose.yml');
  const production=read('docker/compose.production.yml');
  const env=read('.env.example');
  const ndk=read('ndk/internal/cli/cli.go');
  const backup=read('src/backend/cmd/nelvi/backup.go');
  if (!ndk.includes("const help = `Nelvi Developer Kit")) fail("NDK help contract not found");
  checkCLI(['ndk create','ndk build','ndk validate','ndk dev','ndk inspect','ndk doctor','ndk keygen','ndk sign','ndk package'], get('DEVELOPMENT.md') || read('docs/public/DEVELOPMENT.md'), 'DEVELOPMENT.md');
  for (const cmd of ['create','build','validate','dev','inspect','doctor','keygen','sign','package']) {
    if (!ndk.includes('ndk '+cmd)) fail('NDK command described but missing from NDK help: '+cmd);
  }
  for (const sub of ['create','verify','inspect','restore']) {
    if (!backup.includes('case "'+sub+'"') && !(sub==='inspect' && backup.includes('case "verify", "inspect"'))) fail('backup subcommand missing: '+sub);
    requireContent('BACKUP-RESTORE.md',get('BACKUP-RESTORE.md'),'nelvi backup '+sub);
  }
  if (!backup.includes('ignore-secrets-key') || !backup.includes('secretsKeyFingerprint')) fail('backup secrets behavior changed');
  for (const variable of ['NELVI_HTTP_PORT','NELVI_PUBLIC_ORIGIN','NELVI_SECRETS_MASTER_KEY','NELVI_SERVICE_TOKEN','NELVI_POSTGRES_PASSWORD','NELVI_S3_ACCESS_KEY','NELVI_S3_SECRET_KEY']) {
    if (!env.includes(variable) && !compose.includes(variable) && !production.includes(variable)) fail('undocumented source of variable '+variable);
    requireContent('CONFIGURATION.md',get('CONFIGURATION.md'),variable);
  }
  for (const volume of ['postgres-data','redis-data','object-store-data','nelvi-data','nelvi-bundles']) {
    if (!compose.includes(volume+':')) fail('compose volume missing: '+volume);
  }
  for (const service of ['nelvi-core','nelvi-file-service','nelvi-frontend']) {
    if (!compose.includes(service+':')) fail('local compose service missing: '+service);
    requireContent('OPERATIONS.md',get('OPERATIONS.md'),service);
  }
  if (!compose.includes('/var/run/docker.sock:/var/run/docker.sock:ro')) fail('metrics socket assumption changed');
  for (const warning of ['docker.sock','`:ro`','Secrets-Master-Key']) requireContent('SECURITY.md',get('SECURITY.md'),warning);
  const deployment = get('INSTALLATION.md');
  for (const cmd of ['./nelvi.sh install','./nelvi.sh update','./nelvi.sh runtime audit']) requireContent('INSTALLATION.md',deployment,cmd);
  for (const cmd of ['./nelvi.sh runtime audit','./nelvi.sh upgrades backup-postgres','./nelvi.sh upgrades backup-verify']) requireContent('BACKUP-RESTORE.md',get('BACKUP-RESTORE.md'),cmd);
  for (const page of pages) {
    if (/\b1\.0\.0[-.]rc\b|\bRC\d+(?:[.\-]\d+)*/i.test(get(page))) fail(page+' contains internal version identifier');
  }
}
function negativeTests() {
  const old=docs.get('SECURITY.md');
  docs.set('SECURITY.md',old.replace('docker.sock','other-socket'));
  let rejected = false;
  try { sourceContracts(); } catch(e) { rejected = String(e).includes('docker.sock'); }
  if (!rejected) fail('negative test accepted missing Docker socket warning');
  docs.set('SECURITY.md',old);
  const saved=docs.get('BACKUP-RESTORE.md');
  docs.set('BACKUP-RESTORE.md',saved.replace('nelvi backup restore','nelvi backup recover'));
  rejected = false;
  try { sourceContracts(); } catch(e) { rejected = String(e).includes('nelvi backup restore'); }
  if (!rejected) fail('negative test accepted undocumented backup command');
  docs.set('BACKUP-RESTORE.md',saved);
  console.log('OK Nelvi operator docs negative tests reject missing safety warning and backup command');
}
checkPageNames();
sourceContracts();
if (process.argv.includes('--self-test')) negativeTests();
console.log('OK Nelvi 1.0.0 operations docs: 5 canonical pages, NDK commands, backup CLI, Compose assumptions and secrets verified');
