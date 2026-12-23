import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import { spawnSync } from 'node:child_process';

const fail = message => { console.error(`ERROR ${message}`); process.exit(1); };
const root = process.cwd();
const sourceRoot = join(root, 'apps');
const distributionsRoot = join(root, 'distributions');
const appByArtifact = new Map();
for (const entry of readdirSync(sourceRoot, { withFileTypes: true })) {
  if (!entry.isDirectory()) continue;
  const appRoot = join(sourceRoot, entry.name);
  const manifestPath = join(appRoot, 'app.json');
  if (!existsSync(manifestPath)) continue;
  const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'));
  if ((manifest.delivery || 'transitional') !== 'prebuilt') continue;
  const artifactStem = manifest.id === 'nelvi.system-information' ? 'nelvi.system' : manifest.id;
  appByArtifact.set(`${artifactStem}.napp`, { appRoot, id: manifest.id });
}

const temp = mkdtempSync(join(tmpdir(), 'nelvi-app-parity-'));
try {
  const narTool = join(temp, 'nelvi-nar');
  const build = spawnSync('go', ['build', '-C', 'backend', '-o', narTool, './cmd/nelvi-nar'], { cwd: root, encoding: 'utf8' });
  if (build.error || build.status !== 0) fail(`could not build NAR parity tool: ${build.error?.message || build.stderr || build.stdout}`);

  const checked = new Set();
  let count = 0;
  for (const distributionName of readdirSync(distributionsRoot, { withFileTypes: true }).filter(item => item.isDirectory()).map(item => item.name).sort()) {
    const manifestPath = join(distributionsRoot, distributionName, 'distribution.json');
    if (!existsSync(manifestPath)) continue;
    const distribution = JSON.parse(readFileSync(manifestPath, 'utf8'));
    for (const artifact of distribution.artifacts || []) {
      if (typeof artifact?.path !== 'string' || !artifact.path.endsWith('.napp')) continue;
      const key = `${distributionName}/${artifact.path}`;
      if (checked.has(key)) continue;
      checked.add(key);
      const name = basename(artifact.path);
      const app = appByArtifact.get(name);
      if (!app) continue; // Third-party/custom NARs are not built from repository app sources.
      const expectedPath = join(distributionsRoot, distributionName, artifact.path);
      if (!existsSync(expectedPath)) fail(`${key} is selected but the artifact is missing`);
      const outputPath = join(temp, `${distributionName}-${name}`);
      const result = spawnSync(narTool, ['app', '-source', app.appRoot, '-output', outputPath], { cwd: root, encoding: 'utf8' });
      if (result.error || result.status !== 0) fail(`could not rebuild ${app.id}: ${result.error?.message || result.stderr || result.stdout}`);
      const expected = readFileSync(expectedPath);
      const rebuilt = readFileSync(outputPath);
      if (!expected.equals(rebuilt)) fail(`${key} does not match current ${app.id} source; run the distribution artifact build before packaging`);
      count += 1;
    }
  }
  if (count === 0) fail('no source-backed prebuilt app artifacts were checked');
  console.log(`OK ${count} selected prebuilt app artifacts exactly match their current source packages`);
} finally {
  rmSync(temp, { recursive: true, force: true });
}
