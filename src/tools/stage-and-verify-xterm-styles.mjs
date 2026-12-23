/** Ship upstream xterm.css as a same-origin, lazy Terminal resource.
 * Build fails if it cannot be staged or if emitted bytes differ from npm.
 */
import { readFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { createHash } from 'node:crypto';

const upstream = resolve('node_modules/@xterm/xterm/css/xterm.css');
const built = process.argv.includes('--verify');
const destination = resolve(built ? 'dist/assets/xterm/xterm.css' : 'frontend/public/assets/xterm/xterm.css');
const fail = reason => { console.error(`xterm stylesheet: ${reason}`); process.exit(1); };
let source;
try { source = readFileSync(upstream); } catch { fail(`npm-installed stylesheet missing: ${upstream}`); }
if (source.length < 1000 || !source.includes(Buffer.from('.xterm'))) fail('upstream stylesheet is invalid');
if (built) {
  let emitted;
  try { emitted = readFileSync(destination); } catch { fail(`missing emitted stylesheet: ${destination}`); }
  if (!emitted.equals(source)) fail('emitted stylesheet differs from npm-installed version');
  let ngsw;
  try { ngsw = JSON.parse(readFileSync(resolve('dist/ngsw.json'), 'utf8')); }
  catch { fail('Angular PWA manifest missing'); }
  const url = '/assets/xterm/xterm.css';
  const hash = createHash('sha1').update(emitted).digest('hex');
  if (ngsw.hashTable?.[url] !== hash) fail('PWA manifest hash missing or mismatched');
  console.log(`xterm stylesheet verified: ${url}`);
} else {
  mkdirSync(dirname(destination), {recursive:true});
  writeFileSync(destination, source);
  console.log(`xterm stylesheet staged: ${destination}`);
}
