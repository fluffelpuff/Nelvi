/**
 * Release gate: npm ci requires a complete lockfile, including optional
 * transitive dependencies for platforms other than the build host.
 * Running npm install with an existing node_modules may otherwise hide them.
 */
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const src = join(dirname(fileURLToPath(import.meta.url)), '..');
const manifest = JSON.parse(readFileSync(join(src, 'package.json'), 'utf8'));
const lock = JSON.parse(readFileSync(join(src, 'package-lock.json'), 'utf8'));
const entries = lock.packages || {};
const failures = [];

if (lock.lockfileVersion !== 3 || !entries['']) {
  failures.push('Expected a complete npm lockfile v3 with its root package.');
}
if (entries['']?.name !== manifest.name || entries['']?.version !== manifest.version) {
  failures.push('Root package identity/version differs between package.json and package-lock.json.');
}
for (const kind of ['dependencies', 'devDependencies', 'optionalDependencies']) {
  const actual = manifest[kind] || {};
  const frozen = entries['']?.[kind] || {};
  if (JSON.stringify(Object.entries(actual).sort()) !== JSON.stringify(Object.entries(frozen).sort())) {
    failures.push(`Root ${kind} differs between package.json and package-lock.json.`);
  }
}

function lockedDependency(parent, name) {
  // npm can hoist to the root or keep a dependency underneath an ancestor.
  let path = parent;
  for (;;) {
    const candidate = `${path ? `${path}/` : ''}node_modules/${name}`;
    if (Object.hasOwn(entries, candidate)) return entries[candidate];
    if (!path) break;
    const nested = path.lastIndexOf('/node_modules/');
    path = nested < 0 ? '' : path.slice(0, nested);
  }
  return null;
}
for (const [path, entry] of Object.entries(entries)) {
  for (const kind of ['dependencies', 'optionalDependencies']) {
    for (const [name, requested] of Object.entries(entry[kind] || {})) {
      if (!lockedDependency(path, name)) {
        failures.push(`Missing locked ${kind}: ${name}@${requested}, required by ${path || '<root>'}.`);
      }
    }
  }
  if (path && (!entry.version || !entry.resolved || !entry.integrity)) {
    // Local/link/workspace packages intentionally do not have registry SRI.
    if (!entry.link && !entry.resolved?.startsWith('file:') && !entry.resolved?.startsWith('../')) {
      failures.push(`Incomplete lock metadata: ${path}.`);
    }
  }
}

if (failures.length) {
  console.error(`Nelvi npm lockfile is incomplete (${failures.length} issue(s)):\n${failures.join('\n')}`);
  process.exitCode = 1;
} else {
  console.log(`Nelvi npm lockfile: ${Object.keys(entries).length} packages and all declared dependencies accounted for.`);
}
