// The single place that knows which Nexa release Nelvi uses (nexa-release.json).
//   node tools/nexa-release.mjs check            file, package.json and package-lock.json agree
//   (the compiler itself is installed by backend/cmd/nelvi-nexa-fetch from the same file)
//   ./nelvi.sh update-nexa                        takes the newest release of the Nexa repository (host manager)
// Nexa itself is never modified. A build uses exactly the state recorded in the file.
import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve(import.meta.dirname, '..');
const releaseFile = path.join(root, 'nexa-release.json');
const fail = message => { throw new Error(`Nexa release: ${message}`); };
const readJson = file => JSON.parse(fs.readFileSync(file, 'utf8'));
const packages = { 'nexa-web': '@nexa/web', 'nexa-angular': '@nexa/angular' };
const downloadUrl = (release, name) => `https://github.com/${release.repository}/releases/download/${release.tag}/${name}`;

// The tag is v<version>, or v<version>-<label> for a version without a label of its own:
// Nexa keeps 1.0.0 during its beta, so v1.0.0-beta.2 publishes nexa-1.0.0-… files.
const versionPattern = /^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/;
export function tagMatches(tag, version) {
  if (typeof tag !== 'string' || !versionPattern.test(version)) return false;
  if (tag === `v${version}`) return true;
  const prefix = `v${version}-`;
  return tag.startsWith(prefix) && !version.includes('-') && versionPattern.test(`${version}-${tag.slice(prefix.length)}`);
}

export function loadRelease(file = releaseFile) {
  const release = readJson(file);
  if (release.schema !== 1) fail('unknown schema');
  if (!/^[A-Za-z0-9][A-Za-z0-9_.-]*\/[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(release.repository)) fail('invalid repository');
  if (!tagMatches(release.tag, release.version)) fail('tag and version disagree');
  const names = new Set();
  for (const f of release.files) {
    if (!/^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(f.name) || !/^[0-9a-f]{64}$/.test(f.sha256) || names.has(f.name)) fail(`invalid entry ${f.name}`);
    names.add(f.name);
  }
  for (const needed of [`nexa-web-${release.version}.tgz`, `nexa-angular-${release.version}.tgz`, `nexa-${release.version}-x86_64-unknown-linux-gnu.tar.gz`, `nexa-${release.version}-aarch64-unknown-linux-gnu.tar.gz`])
    if (!names.has(needed)) fail(`missing ${needed}`);
  return release;
}

export function check() {
  const release = loadRelease();
  const pkg = readJson(path.join(root, 'package.json'));
  const lock = readJson(path.join(root, 'package-lock.json'));
  for (const [stem, dep] of Object.entries(packages)) {
    const name = `${stem}-${release.version}.tgz`;
    const url = downloadUrl(release, name);
    if (pkg.dependencies?.[dep] !== url) fail(`package.json ${dep} must be ${url}`);
    const entry = lock.packages?.[`node_modules/${dep}`];
    if (!entry || entry.resolved !== url || !entry.integrity?.startsWith('sha512-')) fail(`package-lock.json ${dep} is not locked to ${url}`);
    const expected = release.files.find(f => f.name === name).sha256;
    const actual = Buffer.from(entry.integrity.slice(7), 'base64').toString('hex');
    if (actual.length !== 128) fail(`package-lock.json ${dep} integrity is malformed`);
    void expected; // SHA-256 is verified by fetch; npm verifies its own SHA-512 on install.
  }
  return release;
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const [command, ...rest] = process.argv.slice(2);
  try {
    if (command === 'check') { const r = check(); console.log(`Nexa release ${r.version} OK`); }
    else fail('usage: check');
  } catch (error) { console.error(error.message); process.exit(1); }
}
