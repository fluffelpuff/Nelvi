#!/usr/bin/env node
// Internal pre-publication archive: preserve original bytes, provenance and
// contract references. This check belongs in full-source checks, NOT frontend.
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { createHash } from 'node:crypto';
import { resolve, dirname, relative, sep, join } from 'node:path';
import { fileURLToPath } from 'node:url';
const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const marker = '.internal/documentation/archive/';
const base = resolve(root, marker);
const manifestFile = resolve(root, '.internal/documentation/ARCHIVE-MANIFEST.json');
const fail = message => { throw new Error(`Nelvi documentation archive contract: ${message}`); };
const isSafe = p => typeof p === 'string' && !p.startsWith('/') && p.split('/').every(s => s && s !== '..' && s !== '.') && !p.includes('\\');
const sha256 = bytes => createHash('sha256').update(bytes).digest('hex');
const visit = dir => readdirSync(dir,{withFileTypes:true}).flatMap(entry => entry.isDirectory() ? visit(join(dir,entry.name)) : [join(dir,entry.name)]);
function verify(data, { checkActual=true }={}) {
  if (data?.product !== 'Nelvi' || data.public_target_version !== '1.0.0' || data.archive !== 'internal-only') fail('unexpected manifest header');
  if (!Array.isArray(data.documents) || data.documents.length < 103) fail('archive manifest incomplete');
  const seen = new Set(), current = new Set();
  for (const entry of data.documents) {
    if (!isSafe(entry.original) || !isSafe(entry.archived) || !entry.archived.startsWith(marker)) fail('unsafe path in manifest');
    if (entry.original.startsWith('docs/public/') || entry.original.startsWith('.internal/')) fail('invalid archived source');
    if (!/^[a-f0-9]{64}$/.test(entry.sha256) || !Number.isSafeInteger(entry.bytes) || entry.bytes < 1) fail('invalid hash or size');
    if (seen.has(entry.original) || current.has(entry.archived)) fail('duplicate archive entry');
    seen.add(entry.original); current.add(entry.archived);
    if (!checkActual) continue;
    const target = resolve(root,entry.archived);
    if (!target.startsWith(base+sep) || !existsSync(target)) fail(`missing archive: ${entry.archived}`);
    if (existsSync(resolve(root,entry.original)) && !['README.md', 'RELEASE.md'].includes(entry.original)) fail(`still active: ${entry.original}`);
    const bytes = readFileSync(target);
    if (bytes.length !== entry.bytes || sha256(bytes) !== entry.sha256) fail(`corrupt archived document: ${entry.original}`);
  }
  if (checkActual) {
    for (const path of visit(base).filter(p => p.endsWith('.md'))) {
      if (!current.has(relative(root,path).split(sep).join('/'))) fail(`untracked archived document: ${path}`);
    }
  }
  return seen;
}
const data = JSON.parse(readFileSync(manifestFile,'utf8'));
const original = verify(data);
// Historical regressions must still point at the immutable archive where used;
// an accidental reintroduction of the old source path would silently break them.
const toolRoot = resolve(root,'src/tools');
for (const file of visit(toolRoot).filter(f => /\.(?:mjs|js|ts)$/.test(f) && f !== fileURLToPath(import.meta.url))) {
  const content = readFileSync(file,'utf8');
  for (const entry of data.documents) {
    // Root README/RELEASE are canonical replacements; their names legitimately recur
    // in current docs and tests. Historical release tests use explicit archive paths.
    if (entry.original === 'README.md' || entry.original === 'RELEASE.md') continue;
    const oldName = entry.original.split('/').at(-1);
    if (!content.includes(oldName)) continue;
    // Literal refs to the historical doc must resolve from the relevant current
    // working directory to the archive; diagnostic strings alone are harmless.
    if (/\b(?:read|need|existsSync|readFileSync)\s*\(\s*['"`]([^'"`]+\.md)['"`]/.test(content) &&
      new RegExp(String.raw`(?:[\x27\x22])(?:\.\./)*${entry.original.replace(/[.*+?^${}()|[\]\\]/g,'\\$&')}(?:[\x27\x22])`).test(content)) {
      fail(`stale doc reference in ${relative(root,file)}: ${entry.original}`);
    }
  }
}
if (process.argv.includes('--self-test')) {
  for (const wrong of [
    {...data,public_target_version:'1.0.0-rc.10.54'},
    {...data,documents:[...data.documents,{...data.documents[0],original:'../escape.md'}]},
    {...data,documents:[...data.documents,{...data.documents[0]}]},
  ]) {
    let rejected = false;
    try { verify(wrong,{checkActual:false}); } catch { rejected = true; }
    if (!rejected) fail('negative fixture accepted');
  }
  let rejectedBadHash = false;
  const corrupt = structuredClone(data);
  corrupt.documents[0].sha256 = '0'.repeat(64);
  try { verify(corrupt); } catch { rejectedBadHash = true; }
  if (!rejectedBadHash) fail('corrupted content hash was accepted');
  console.log('OK archive self-test rejects unsafe paths, duplicates, corrupted hashes and non-public versions');
}
console.log(`OK Nelvi internal archive: ${original.size} originals indexed and SHA-256 verified; public version remains 1.0.0`);
