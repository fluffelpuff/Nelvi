import { existsSync, readFileSync, readdirSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');
const need=(s,t,m)=>{if(!s.includes(t))fail(m)};
for(const f of ['../.internal/documentation/archive/docs/NELVI-NAR-UNIFIED-ARTIFACT-INSTALLER-RC214.md','backend/internal/narstore/store.go','backend/internal/server/nar.go','backend/internal/narstore/store_test.go'])if(!existsSync(f))fail(`missing RC2.14 artifact ${f}`);
const store=read('backend/internal/narstore/store.go');
for(const t of ['func InspectArtifact(','func (s *Store) InstallArtifact(','SourceType','ArtifactKind','"standalone"','extensionForArtifactKind','InstallationID','OwnerName'])need(store,t,`unified NAR store missing ${t}`);
const tests=read('backend/internal/narstore/store_test.go');
for(const t of ['TestStandaloneArtifactsInstallThroughUnifiedStore','TestArtifactPreviewShowsBundleContents','app.napp','service.nservice','addon.naddon'])need(tests,t,`unified NAR regression coverage missing ${t}`);
ok('standalone apps, services and addons share the NAR v1 component store with bundles');
const server=read('backend/internal/server/nar.go');
for(const t of ['nar.artifacts.inspect','nar.artifacts.install','nar.installations.list','nar.installations.enable','nar.installations.disable','nar.installations.uninstall','InstallManualWithNativePublications(rc.Context, item.Name, raw,','components": preview.Components'])need(server,t,`unified NAR control plane missing ${t}`);
const methods=read('backend/internal/server/method_registry.go');
for(const t of ['nar.artifacts.inspect','nar.artifacts.install','nar.installations.list','nar.installations.uninstall'])need(methods,t,`API contract missing ${t}`);
ok('unified inspect/install/lifecycle methods are registered in the control plane');
const appManager=read('apps/apps/ui/apps.nxsh')+read('apps/apps/locales/de-DE.json');
for(const t of ['nelvi::TryListInstallations','.napp, .nservice, .naddon und .nbundle','apps.nar.installed','sourceLabel','artifactKind'])need(appManager,t,`Apps component management missing unified NAR surface ${t}`);
const org=read('apps/organizations/ui/organizations.nxsh');
for(const t of ['nelvi::TryInstallArtifact','".napp,.nservice,.naddon,.nbundle"'])need(org,t,`Organization unified installer missing ${t}`);
// Reinstalling the same NAR filename must not conflict with a previous
// temporary upload. All temporary managed-app file-pickers share the existing
// unique-path frontend contract; the Files app retains normal stable paths.
for (const app of ['admin-center']) {
  for (const name of readdirSync(`apps/${app}/ui`).filter(file => file.endsWith('.nxsh'))) {
    for (const match of read(`apps/${app}/ui/${name}`).matchAll(/nelvi::(?:Try)?UploadFile\(([^;]*)\);/g)) {
      if (!match[1].includes('"temp"')) continue;
      if (!/"temp",\s*[^,]+,\s*true\b/.test(match[1])) fail(`${app}/${name}: temporary upload must use a unique path to avoid repeat-upload FILE_EXISTS`);
    }
  }
}
ok('Temporary NAR and branding uploads cannot collide on repeated filenames');
ok('Apps and Organization surfaces preserve unified artifact management, direct install and transparent component membership');
const tool=read('backend/cmd/nelvi-nar/main.go');need(tool,'InstallArtifact(filepath.Base(path), raw)','nelvi-nar store-install is still bundle-only');
const docs=read('../.internal/documentation/archive/docs/NELVI-NAR-UNIFIED-ARTIFACT-INSTALLER-RC214.md');
for(const t of ['NAR at format version 1','`.napp`, `.nservice`, `.naddon` and `.nbundle`','Transparent bundles','state version 1','compatibility aliases'])need(docs,t,`RC2.14 docs missing ${t}`);
ok('RC2.14 remains NAR v1 and documents standalone ownership plus bundle transparency');
console.log('\nNELVI 1.0 RC2.14 UNIFIED ARTIFACT INSTALLER CHECK OK');
