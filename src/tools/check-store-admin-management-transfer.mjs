import { readFileSync } from 'node:fs';

// Store discovery remains unchanged. The privileged administrative entry points
// live in the existing Admin Center and retain the canonical Core RPCs.
const read = file => readFileSync(file, 'utf8');
const store = read('apps/apps/ui/apps.nxsh');
const shell = read('apps/admin-center/ui/admin-center.nxsh');
const repositories = read('apps/admin-center/ui/repositories.nxsh');
const packages = read('apps/admin-center/ui/packages.nxsh');
const adminManifest = JSON.parse(read('apps/admin-center/app.json'));
const assert = (condition, message) => { if (!condition) throw Error(`Store/Admin Center transfer: ${message}`); };

for (const call of ['TryAddRepository','TryRemoveRepository','TryRefreshRepository','TryTrustRepositoryKey','TryUntrustRepositoryKey','TryRepositoryTrustPolicy','TryInspectArtifact','TryInstallArtifact'])
  assert(!store.includes(`nelvi::${call}(`), `Store still exposes privileged call ${call}`);
for (const permission of ['nelvi.repositories.read','nelvi.repositories.manage','nelvi.files.use','nelvi.bundles.manage'])
  assert(adminManifest.permissions.includes(permission), `Admin Center missing ${permission}`);
for (const call of ['TryListRepositories','TryAddRepository','TryRemoveRepository','TryRefreshRepository','TryTrustRepositoryKey','TryUntrustRepositoryKey','TryRepositoryTrustPolicy'])
  assert(repositories.includes(`nelvi::${call}(`), `Admin Center does not call canonical ${call}`);
for (const call of ['TryInspectArtifact','TryInstallArtifact']) assert(packages.includes(`nelvi::${call}(`), `Admin Center does not call canonical ${call}`);
assert(packages.includes('InstallArtifactRequest{fileId: fileId, expectedSha256: sha256, expectedCurrentSha256: some(currentSha256)'), 'File installs must be conditional on exact inspected and existing SHA-256');
assert(/fn change\(\) \{\s*preview = false;\s*installable = false;\s*fileId = "";/.test(packages) && packages.includes('if !installable || busy {'), 'File install must reject a changed selection');
assert(packages.includes('result.fileId != fileId'), 'File inspection must belong to the selected file');
assert(shell.includes('repositories: files && repositoriesError == nil') && shell.includes('installFromFile: files') && packages.includes('installFromFile'), 'Repository management and contextual file installation must be capability-gated');

// Package management, catalog and sources share one sidebar group; file
// installation is contextual and never a navigation page.
const group = title => shell.match(new RegExp(`<section title=\\{unwrap\\(t\\["${title}"\\]\\)\\}[\\s\\S]*?</section>`))?.[0] || '';
const appsGroup = group('Apps & Erweiterungen');
const systemGroup = group('System');
for (const target of ['apps','catalog','repositories','grants']) {
  assert(appsGroup.includes(`target="${target}"`), `Apps sidebar group missing ${target}`);
  assert(!systemGroup.includes(`target="${target}"`), `App page ${target} placed under System`);
}
for (const target of ['catalog','repositories'])
  assert(new RegExp(`<if when=\\{caps\\.repositories\\}>\\s*<SideLink [^>]*target="${target}"`).test(appsGroup), `${target} must be capability-gated`);
assert(!shell.includes('target="file-install"'), 'File package wizard must not occupy a sidebar page');
assert(systemGroup.includes('target="settings"'), 'System settings must remain under System');
assert(shell.includes('<if when={caps.settings || caps.systemActivity || caps.systemTests}>'), 'App permissions must not produce an empty System group');

assert(store.includes('nelvi::TryInstallFromRepository('), 'Store catalog install path must remain available');
console.log('OK App Store catalog preserved; repository and verified file administration are only in Admin Center');
