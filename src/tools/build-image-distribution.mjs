import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { isAbsolute, join } from 'node:path';
import { spawnSync } from 'node:child_process';

const fail = message => {
  console.error(`ERROR  ${message}`);
  process.exit(1);
};

let distribution = (process.env.NELVI_DISTRIBUTION || 'nelvi').trim();
let output = 'dist-distribution/image';
let buildAll = false;
let explicitDistribution = false;
let dryRun = false;
const args = process.argv.slice(2);
for (let index = 0; index < args.length; index += 1) {
  const arg = args[index];
  if (arg === '--dry-run') {
    dryRun = true;
  } else if (arg === '--all') {
    buildAll = true;
  } else if (arg === '--distribution') {
    explicitDistribution = true;
    distribution = (args[++index] || '').trim();
  } else if (arg.startsWith('--distribution=')) {
    explicitDistribution = true;
    distribution = arg.slice('--distribution='.length).trim();
  } else if (arg === '--output') {
    output = (args[++index] || '').trim();
  } else if (arg.startsWith('--output=')) {
    output = arg.slice('--output='.length).trim();
  } else {
    fail(`unknown argument ${arg}`);
  }
}

if (buildAll && explicitDistribution) fail('--all cannot select a single distribution');
if (buildAll && output === 'dist-distribution/image') output = 'dist-distribution/variants';
if (!output) fail('output path is required');

function run(command, commandArgs) {
  if (dryRun) { console.log(`PLAN ${command} ${commandArgs.join(' ')}`); return; }
  const result = spawnSync(command, commandArgs, { stdio: 'inherit' });
  if (result.error) fail(result.error.message);
  if (result.status !== 0) process.exit(result.status ?? 1);
}

function backendPath(path) { return isAbsolute(path) ? path : join('..', path); }

function buildRecipe(selected, destination) {
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(selected))
    fail('distribution must be a simple repository distribution id');
  const sourceRoot = join('distributions', selected);
  const manifestPath = join(sourceRoot, 'distribution.json');
  if (!existsSync(manifestPath)) fail(`distribution not found: ${selected}`);
  let manifest;
  try { manifest = JSON.parse(readFileSync(manifestPath, 'utf8')); }
  catch (error) { fail(`cannot parse ${manifestPath}: ${error.message}`); }
  if (typeof manifest.id !== 'string' || !manifest.id.trim()) fail('distribution manifest id is required');

  // Materialize exactly the recipe-selected artifacts through the canonical
  // NAR and distribution tools, one self-contained output tree per variant.
  // No second distribution format, installer or runtime selector is created.
  run('go', ['run','-C','backend','./cmd/nelvi-nar','repo-apps','-root','..','-distribution',selected]);
  run('go', ['run','-C','backend','./cmd/nelvi-distribution','build',
    '-source',backendPath(sourceRoot),'-output',backendPath(destination)]);
  console.log(`${dryRun ? 'PLAN' : 'OK'}  image distribution '${manifest.id}' ${dryRun ? 'would be materialized' : 'materialized'} at ${destination}`);
}

if (!buildAll) {
  buildRecipe(distribution, output);
} else {
  const recipes = readdirSync('distributions', { withFileTypes: true })
    .filter(entry => entry.isDirectory() && existsSync(join('distributions', entry.name, 'distribution.json')))
    .map(entry => entry.name).sort();
  if (!recipes.length) fail('no distribution recipes available');
  for (const recipe of recipes) buildRecipe(recipe, join(output, recipe, 'image'));
  console.log(`${dryRun ? 'PLAN' : 'OK'}  ${recipes.length} separately ${dryRun ? 'planned' : 'materialized'} distribution images`);
}
