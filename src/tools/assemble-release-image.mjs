import {
  chmodSync,
  copyFileSync,
  existsSync,
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { createHash } from 'node:crypto';
import { dirname, join, relative } from 'node:path';

const fail = message => {
  console.error(`ERROR  ${message}`);
  process.exit(1);
};

const source = {
  core: 'dist-server/nelvi',
  narTool: 'dist-server/nelvi-nar',
  web: 'dist',
  distribution: 'dist-distribution/image',
};
const output = 'dist-release/image';
const appRoot = join(output, 'app');

for (const [name, path] of Object.entries(source)) {
  if (!existsSync(path)) fail(`missing ${name} release input: ${path}`);
}
if (!statSync(source.core).isFile()) fail('Core release input must be a file');
if (!statSync(source.narTool).isFile()) fail('NAR tool release input must be a file');
if (!existsSync(join(source.web, 'index.html'))) fail('frontend release input is missing index.html');
if (!existsSync(join(source.distribution, 'distribution.json'))) fail('distribution release input is missing distribution.json');

const forbiddenSuffixes = ['.map', '.ts', '.tsx', '.go', '.scss'];
const forbiddenNames = new Set(['package.json', 'package-lock.json', 'go.mod', 'go.sum', 'tsconfig.json', 'angular.json']);

function walk(root, current = root) {
  const entries = readdirSync(current, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name));
  const result = [];
  for (const entry of entries) {
    const full = join(current, entry.name);
    const info = lstatSync(full);
    if (info.isSymbolicLink()) fail(`release input must not contain symlink: ${full}`);
    if (entry.isDirectory()) result.push(...walk(root, full));
    else if (entry.isFile()) result.push({ full, rel: relative(root, full).replaceAll('\\', '/') });
    else fail(`unsupported release input entry: ${full}`);
  }
  return result;
}

function assertRuntimeTree(root, label) {
  for (const file of walk(root)) {
    const base = file.rel.split('/').at(-1);
    if (forbiddenNames.has(base) || forbiddenSuffixes.some(suffix => base.endsWith(suffix))) {
      fail(`${label} contains source/development file: ${file.rel}`);
    }
  }
}

assertRuntimeTree(source.web, 'frontend output');
assertRuntimeTree(source.distribution, 'distribution output');

rmSync(output, { recursive: true, force: true });
mkdirSync(appRoot, { recursive: true });

function copyTree(from, to) {
  for (const file of walk(from)) {
    const target = join(to, file.rel);
    mkdirSync(dirname(target), { recursive: true });
    copyFileSync(file.full, target);
  }
}

copyFileSync(source.core, join(appRoot, 'nelvi'));
copyFileSync(source.narTool, join(appRoot, 'nelvi-nar'));
chmodSync(join(appRoot, 'nelvi'), 0o755);
chmodSync(join(appRoot, 'nelvi-nar'), 0o755);
copyTree(source.web, join(appRoot, 'web'));
copyTree(source.distribution, join(appRoot, 'distribution'));

const projectVersion = readFileSync('VERSION', 'utf8').trim();
const uiVersionSource = readFileSync('src/app/nelvi-version.ts', 'utf8');
const buildMatch = uiVersionSource.match(/NELVI_BUILD_MARKER\s*=\s*'([^']+)'/);
if (!buildMatch) fail('cannot resolve Nelvi build marker');
const distribution = JSON.parse(readFileSync(join(appRoot, 'distribution', 'distribution.json'), 'utf8'));
if (distribution.version !== projectVersion) {
  fail(`distribution version ${distribution.version} does not match project ${projectVersion}`);
}

const files = walk(appRoot)
  .map(file => {
    const bytes = readFileSync(file.full);
    return {
      path: file.rel,
      size: bytes.length,
      sha256: createHash('sha256').update(bytes).digest('hex'),
    };
  })
  .sort((a, b) => a.path.localeCompare(b.path));

const release = {
  schema: 'nelvi.release-image/v1',
  version: projectVersion,
  build: buildMatch[1],
  distribution: {
    id: distribution.id,
    version: distribution.version,
  },
  files,
};
writeFileSync(join(appRoot, 'release.json'), `${JSON.stringify(release, null, 2)}\n`);

console.log(`OK  final release root assembled at ${output}`);
console.log(`OK  distribution ${distribution.id}@${distribution.version}; ${files.length} immutable payload files`);
