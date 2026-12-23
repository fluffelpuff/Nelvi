import { readFileSync, readdirSync } from 'node:fs';
import { join, resolve } from 'node:path';

// Angular NG5002: alias declarations belong on a primary @if only.
// Keep this check inside compose/, which is copied into the isolated
// Compose Docker build. Do not expand its source scope to the whole repo.
const invalidElseIfAlias = /@else\s+if\s*\([^{}]*;\s*as\s+[a-zA-Z_$][\w$]*\s*\)\s*\{/g;
const isInvalid = source => invalidElseIfAlias.test(source);

if (process.argv.includes('--self-test')) {
  const bad = "@if (ok) {} @else if (state() === 'active' && session(); as authorized) {}";
  const good = "@if (ok) {} @else if (state() === 'active' && session()) { @if (session(); as authorized) {} }";
  if (!isInvalid(bad) || isInvalid(good)) throw Error('NG5002 regression sentinel broken');
  console.log('OK Compose NG5002 regression self-test');
  process.exit(0);
}

const root = resolve('compose/src/app');
let scanned = 0;
const walk = directory => {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const file = join(directory, entry.name);
    if (entry.isDirectory()) { walk(file); continue; }
    if (!entry.isFile() || !/\.(?:ts|html)$/.test(entry.name)) continue;
    scanned++;
    if (isInvalid(readFileSync(file, 'utf8'))) {
      throw Error(`NG5002: unsupported @else if (...; as alias) in ${file}. Use nested @if for aliasing.`);
    }
  }
};
walk(root);
console.log(`OK Compose Angular NG5002 control-flow alias contract (${scanned} files)`);
