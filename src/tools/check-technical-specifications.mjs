#!/usr/bin/env node
// Source-driven, full-monorepo documentation contract for Nelvi 1.0.0.
// NEVER run this in the frontend-only Docker context: it checks Go and NDK sources.
import { readFileSync, writeFileSync, existsSync } from 'node:fs';
import { resolve, dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const target = join(root, 'docs/public');
const readSource = path => readFileSync(join(root,path), 'utf8');
const fail = message => { throw new Error(`Nelvi 1.0.0 technical documentation contract: ${message}`); };
const generatedBlocks = new Map();
function block(document, name, content) {
  const key = `${document}:${name}`;
  if (generatedBlocks.has(key)) fail(`duplicate generator block ${key}`);
  generatedBlocks.set(key, content);
}
function extractCoreMethods(source) {
  const start = source.indexOf('definitions := []coreMethodDefinition{');
  if (start < 0) fail('Core method registry not found');
  const end = source.indexOf('\n\t}', start);
  if (end < 0) fail('Core method registry end not found');
  const definitions = source.slice(start, end).matchAll(/^\s*\{Name:\s*"([^"]+)"([^\n]*)\},?$/gm);
  const entries = [...definitions].map(m => {
    const flags = m[2];
    return {name:m[1], appCallable:/\bAppCallable:\s*true\b/.test(flags), readOnly:/\bReadOnly:\s*true\b/.test(flags), dynamic:/\bDynamic:\s*true\b/.test(flags), permissions: [...flags.matchAll(/"(nelvi\.[^"]+)"/g)].map(p=>p[1])};
  });
  if (entries.length < 100) fail(`only ${entries.length} registry methods read`);
  if (new Set(entries.map(e=>e.name)).size !== entries.length) fail('duplicate Core method name');
  return entries.filter(m=>m.appCallable).sort((a,b)=>a.name.localeCompare(b.name,'en'));
}
function extractFormats(source) {
  const formats = [...source.matchAll(/Format(App|Service|Addon|Bundle)\s*=\s*"([^"]+)"/g)];
  const extensions = [...source.matchAll(/Extension(App|Service|Addon|Bundle)\s*=\s*"([^"]+)"/g)];
  if (formats.length !== 4 || extensions.length !== 4) fail('NAR formats/extensions changed');
  const extensionsByKind = new Map(extensions.map(x=>[x[1],x[2]]));
  return formats.map(x=>({format:x[2], ext:extensionsByKind.get(x[1])}));
}
function extractLimits(source) {
  const limits = [...source.matchAll(/\b(MaxArtifactBytes|MaxResourceBytes|MaxResources|MaxComponents)\s*=\s*([^\n/]+)/g)].map(m=>({name:m[1], value:m[2].trim()}));
  if (limits.length!==4) fail('NAR limits missing');
  return limits;
}
function extractManifest(source) {
  const match = source.match(/type AppManifest struct \{([\s\S]*?)\n\}/);
  if (!match) fail('NDK app source manifest missing');
  const fields = [...match[1].matchAll(/^\s*(\w+)\s+(.+?)\s+`json:"([^",]+)(?:,([^"\n]+))?"`/gm)].map(m=>({name:m[3], type:m[2].trim(), optional: (m[4]||'').includes('omitempty')}));
  if (fields.length<12 || !fields.some(f=>f.name==='launchPermission')) fail('manifest fields incomplete');
  return fields;
}
function escapeCell(value){return String(value).replaceAll('|','\\|').replace(/\r?\n/g,' ');}
function markdownTable(headers, rows) {return ['| '+headers.join(' | ')+' |','| '+headers.map(()=>'---').join(' | ')+' |',...rows.map(row=>'| '+row.map(escapeCell).join(' | ')+' |')].join('\n');}
const core = extractCoreMethods(readSource('src/backend/internal/server/method_registry.go'));
const nar = readSource('src/backend/internal/nar/model.go');
const manifest = extractManifest(readSource('src/backend/internal/narsource/app.go'));
const orgSource=readSource('src/backend/internal/store/organizations.go');
if (!orgSource.includes('DefaultOrganizationID = "org-default"')) fail('org root changed');
if (!readSource('src/backend/internal/server/method_registry.go').includes('users.organization.move')) fail('organization move API changed');

// English is the primary documentation language; German and Simplified Chinese
// are full translations with the same generated tables in their own language.
const languages = [
  {suffix:'', yes:'yes', no:'no', source:'Source reference',
    formats:['File extension','NAR format'], limits:['Go constant','Value (Go expression)'],
    manifest:['JSON field','Go type','Optional when serialized'],
    methods:['Method (`appCallable`)','Read-only','Dynamic check','Static permissions']},
  {suffix:'.de', yes:'ja', no:'nein', source:'Quellcode-Bezug',
    formats:['Dateiendung','NAR-Format'], limits:['Go-Konstante','Wert (Go-Ausdruck)'],
    manifest:['JSON-Feld','Go-Typ','Optional bei der Serialisierung'],
    methods:['Methode (`appCallable`)','Nur lesend','Dynamische Prüfung','Statische Permissions']},
  {suffix:'.zh-CN', yes:'是', no:'否', source:'源代码出处',
    formats:['文件扩展名','NAR 格式'], limits:['Go 常量','值（Go 表达式）'],
    manifest:['JSON 字段','Go 类型','序列化时可选'],
    methods:['方法（`appCallable`）','只读','动态检查','静态权限']},
];
const localized = (doc, lang) => doc.replace(/\.md$/, lang.suffix + '.md');
const methodTable = (lang, methods) => markdownTable(lang.methods, methods.map(m=>['`'+m.name+'`',m.readOnly?lang.yes:lang.no,m.dynamic?lang.yes:lang.no,m.permissions.length?m.permissions.map(x=>'`'+x+'`').join(', '):'—']));
for (const lang of languages) {
  const yesNo = value => value ? lang.yes : lang.no;
  block(localized('NAR.md',lang),'NAR-FORMATS',markdownTable(lang.formats, extractFormats(nar).map(x=>['`'+x.ext+'`','`'+x.format+'`'])));
  block(localized('NAR.md',lang),'NAR-LIMITS',markdownTable(lang.limits,extractLimits(nar).map(x=>['`'+x.name+'`','`'+x.value+'`'])));
  block(localized('NAR.md',lang),'APP-MANIFEST-FIELDS',markdownTable(lang.manifest,manifest.map(f=>['`'+f.name+'`','`'+f.type+'`',yesNo(f.optional)])));
  block(localized('APP-API.md',lang),'CORE-APP-METHODS',methodTable(lang, core));
}

function compare(text, name, content) {
  const start = `<!-- BEGIN GENERATED:${name} -->`;
  const end = `<!-- END GENERATED:${name} -->`;
  if (text.split(start).length!==2 || text.split(end).length!==2) fail(`missing/duplicate generated section ${name}`);
  const regex = new RegExp(start.replace(/[.*+?^${}()|[\]\\]/g,'\\$&')+'([\\s\\S]*?)'+end.replace(/[.*+?^${}()|[\]\\]/g,'\\$&'));
  const next = text.replace(regex, `${start}\n${content}\n${end}`);
  if(next===text && !text.includes(content))fail(`unable to replace ${name}`);
  return next;
}
function validateDocument(doc, contents, lang) {
  if(!contents.includes('1.0.0')) fail(`${doc} omits target version`);
  if(/\bRC\s*[-_.]?\s*\d+(?:[.-]\d+)*\b|1\.0\.0\s*[-.]\s*rc/i.test(contents))fail(`${doc} exposes internal release identifier`);
  if(!contents.includes(lang.source) && ['NAR.md','NEXA.md','APP-API.md','ORGANIZATIONS.md'].map(d=>localized(d,lang)).includes(doc)) fail(`${doc} lacks traceable source attribution`);
}
for (const lang of languages) for (const base of ['TECHNICAL-SPECIFICATIONS.md','NAR.md','NEXA.md','APP-API.md','ORGANIZATIONS.md','PERMISSIONS.md']) {
  const doc=localized(base,lang);
  const path=join(target, doc);
  if(!existsSync(path))fail(`document missing ${doc}`);
  const text=readFileSync(path,'utf8');
  validateDocument(doc,text,lang);
  const blocks=[...generatedBlocks.entries()].filter(([name])=>name.startsWith(doc+':'));
  let expected=text;
  for(const [name,body] of blocks)expected=compare(expected,name.slice(doc.length+1),body);
  if (process.argv.includes('--write')) {if(expected!==text)writeFileSync(path,expected);}
  else if(expected!==text) fail(`${doc} differs from source-generated contract; run node tools/check-technical-specifications.mjs --write and review`);
}
for (const lang of languages) {
  const index=readFileSync(join(target,localized('TECHNICAL-SPECIFICATIONS.md',lang)),'utf8');
  for(const doc of ['NAR.md','NEXA.md','APP-API.md','ORGANIZATIONS.md','PERMISSIONS.md'])if(!index.includes(`](${localized(doc,lang)})`))fail(`public technical index ${localized('TECHNICAL-SPECIFICATIONS.md',lang)} does not link ${localized(doc,lang)}`);
}
const apiDoc=readFileSync(join(target,'APP-API.md'),'utf8');
if (!apiDoc.includes('system.api.describe'))fail('authoritative Core interface guidance missing');
if (!readFileSync(join(target,'PERMISSIONS.md'),'utf8').includes('dynamicPermission'))fail('dynamic permission documentation missing');
if (!readFileSync(join(target,'ORGANIZATIONS.md'),'utf8').includes('org-default'))fail('root organization documentation missing');
if(process.argv.includes('--self-test')) {
  const mutated=core.map(m=>({...m})); mutated[0].name += '.renamed';
  const changed=methodTable(languages[0], mutated);
  if(changed===generatedBlocks.get('APP-API.md:CORE-APP-METHODS'))fail('mutation did not change API table');
  console.log('OK Nelvi technical documentation negative fixture detects API drift');
}
console.log(`OK Nelvi 1.0.0 technical documentation: ${core.length} app-callable Core methods, ${manifest.length} source-manifest fields and 4 NAR formats checked`);
