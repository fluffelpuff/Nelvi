/** The PDF.js worker is part of the frontend release, never loaded from a CDN.
 * Stage it BEFORE Angular copies public assets and produces ngsw.json; verify
 * emitted bytes AFTER build. Mismatched versions or missing assets fail the build.
 */
import { readFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { createHash } from 'node:crypto';

const name = 'pdf.worker.min.mjs';
const source = resolve('node_modules/pdfjs-dist/build', name);
const destination = resolve(process.argv.includes('--verify') ? 'dist/assets/pdfjs' : 'frontend/public/assets/pdfjs', name);
const sha = data => createHash('sha256').update(data).digest('hex');
const fail = message => { console.error(`PDF.js worker: ${message}`); process.exit(1); };
let original;
try { original = readFileSync(source); } catch { fail(`npm-installed pdfjs-dist worker missing: ${source}`); }
if (!original.length || original.length < 10000) fail('npm-installed PDF worker is invalid/empty');
if (process.argv.includes('--verify')) {
  let emitted;
  try { emitted = readFileSync(destination); } catch { fail(`built frontend is missing ${destination}`); }
  if (sha(emitted) !== sha(original)) fail('built PDF.js worker does not match installed pdfjs-dist version');
  // PWA manifest must know about this file, or first/offline loads can silently
  // return the HTML app shell instead of the expected JavaScript module.
  let ngsw;
  try { ngsw = JSON.parse(readFileSync(resolve('dist/ngsw.json'),'utf8')); } catch { fail('Angular PWA manifest missing'); }
  const file = '/assets/pdfjs/' + name;
  if (!Object.prototype.hasOwnProperty.call(ngsw.hashTable || {}, file)) fail(`PWA manifest does not contain ${file}`);
  if (ngsw.hashTable[file] !== createHash('sha1').update(emitted).digest('hex')) fail('PWA manifest hash does not match the emitted worker');
  console.log(`PDF.js worker verified: ${file} sha256=${sha(emitted)}`);
} else {
  mkdirSync(dirname(destination),{recursive:true});
  writeFileSync(destination,original);
  console.log(`PDF.js worker staged: ${destination} sha256=${sha(original)}`);
}
