import { readFileSync } from 'node:fs';

const read = p => readFileSync(p, 'utf8');
const json = p => JSON.parse(read(p));
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const need = (s,t,m) => { if (!s.includes(t)) fail(m || `missing ${t}`); };

const contract = read('docs/NELVI-WORKSPACE-BRANDING-COMPATIBILITY-CONTRACT.md');
for (const token of [
  'Nelvi Workspace',
  'official product logo MUST display **Nelvi Workspace**',
  '`/_nelvi/...`',
  '`nelvi....`',
  '`NELVI_...`',
  '`nelvi-...`',
  'MUST NOT by itself produce technical renames',
  'Changing a technical prefix is an API/protocol migration, not a branding task',
]) need(contract, token, `branding compatibility contract missing ${token}`);

const official=json('distributions/nelvi/distribution.json');
if(official.name!=='Nelvi Workspace'||official.branding?.productName!=='Nelvi Workspace') fail('official distribution must expose Nelvi Workspace as visible product identity');
const minimal=json('distributions/nelvi-minimal/distribution.json');
if(minimal.branding?.productName!=='Nelvi Workspace Minimal') fail('minimal distribution must stay in the Nelvi Workspace product family');

const logo=readFileSync('distributions/nelvi/branding/logo.png');
if(logo.length<24||logo.toString('ascii',1,4)!=='PNG') fail('official Nelvi Workspace logo is not a PNG');
const logoWidth=logo.readUInt32BE(16);
if(logoWidth<=420) fail(`official Nelvi Workspace logo width ${logoWidth} still matches the old Nelvi-only mark`);

const electron=json('desktop/electron/package.json');
if(electron.name!=='nelvi-desktop') fail('desktop technical package name must remain nelvi-desktop');
if(electron.build?.productName!=='Nelvi Workspace') fail('desktop app bundle must display Nelvi Workspace');

for(const [file,token] of [
  ['frontend/src/app/core/nelvi-runtime.service.ts',"this.locale.t('runtime.distribution')"],
  ['frontend/src/app/shell/window-shell/nelvi-window-shell.component.ts',"title = 'Nelvi Workspace'"],
  ['frontend/src/app/shell/workspace/nelvi-workspace.component.html',"locale.t('shell.desktopAria')"],
]) need(read(file),token,`visible Nelvi Workspace branding missing in ${file}`);
const localeCatalog=read('frontend/src/app/core/nelvi-locale.service.ts');
need(localeCatalog,'Danach öffnet Nelvi Workspace direkt deinen Arbeitsbereich.','localized boot branding missing in locale catalog');
need(localeCatalog,"'shell.desktopAria':'Nelvi Workspace Desktop'",'localized workspace desktop branding missing in locale catalog');
need(read('apps/settings/locales/de-DE.json'),'Zentrale Einstellungen von Nelvi Workspace.','localized Settings branding missing in de-DE bundle');

// Representative established contracts. These intentionally pin the technical namespace.
const server = read('backend/internal/server/server.go');
need(server, '/_nelvi/', 'backend route namespace /_nelvi/ was renamed');
const files = read('apps/files/app.json');
need(files, '"id": "nelvi.files"', 'managed app namespace nelvi.* was renamed');
need(files, '"nelvi.files.use"', 'permission namespace nelvi.* was renamed');
const healthCheck = read('tools/check-rc6-49-event-driven-health.mjs');
need(healthCheck, 'NELVI_HEALTH_RECOVERY_MIN_INTERVAL', 'NELVI_* configuration namespace was renamed');
const compose = read('../compose.yml');
need(compose, 'nelvi-core', 'nelvi- technical service/container family was renamed');
const program = read('apps/files/ui/files.nxsh');
need(program, 'nelvi::TryListFiles', 'Nelvi host namespace was renamed');

const forbidden = ['/_nelvi_workspace/','NELVI_WORKSPACE_HEALTH_','nelvi-workspace-core'];
const representative = [server, files, healthCheck, compose, program].join('\n');
for (const token of forbidden) if (representative.includes(token)) fail(`branding leaked into technical namespace: ${token}`);

console.log('Nelvi Workspace BRANDING / TECHNICAL NAMESPACE COMPATIBILITY CHECK OK');
