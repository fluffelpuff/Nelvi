/** Enforced boundary: authored apps are Nexa programs, not web apps. */
import assert from 'node:assert/strict';
import {existsSync,readFileSync,readdirSync} from 'node:fs';
import path from 'node:path';

const root='apps';
assert.ok(existsSync(root),'Managed app sources must exist in the frontend Docker source scope');
const extensions=new Set(['.nxsh','.json','.md','.png','.jpg','.jpeg','.webp']);
function walk(dir){return readdirSync(dir,{withFileTypes:true}).flatMap(entry=>entry.isDirectory()?walk(path.join(dir,entry.name)):[path.join(dir,entry.name)]);}
function violation(file){
 const ext=path.extname(file).toLowerCase();
 return extensions.has(ext)?null:`forbidden app file type ${ext || '[none]'} (apps consist of Nexa sources, metadata and images)`;
}
for(const file of walk(root))assert.equal(violation(file),null,`${file}: ${violation(file)}`);
// No grandfathered app identity selector: shared renderer CSS must be generic.
function styles(dir){return readdirSync(dir,{withFileTypes:true}).flatMap(e=>e.isDirectory()?styles(path.join(dir,e.name)):e.name.endsWith('.scss')||e.name.endsWith('.css')?[path.join(dir,e.name)]:[]);}
for(const file of styles('frontend/src')){
 const source=readFileSync(file,'utf8');
 assert.doesNotMatch(source,/\[data-nx-app-id\s*(?:=|\])/i,`${file}: app-specific renderer styling is forbidden; expose a reusable tag or option`);
}
const build=JSON.parse(readFileSync('angular.json','utf8'));
for(const target of ['build','test']) {
 const entries=build.projects.nelvi.architect[target].options.styles;
 assert.ok(!entries.some(file=>/styles\.[^/]*files|compose|performance/i.test(file)),`${target}: app-only global stylesheet is forbidden`);
}
if(process.argv.includes('--self-test')){
 for(const name of ['app.css','app.html','app.js','app'])assert.ok(violation(name),`negative test must reject ${name}`);
 assert.equal(violation('app.nxsh'),null);
}
console.log('OK managed app authoring boundary: Nexa only, no CSS/HTML/plain JS and no app-ID-specific frontend CSS');
