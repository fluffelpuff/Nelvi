#!/usr/bin/env node
// Full-monorepo documentation layout and historical-source isolation contract.
// Deliberately NOT runnable inside the Docker frontend-only COPY context.
import { readFileSync, readdirSync, existsSync } from 'node:fs';
import { resolve, relative, dirname, join, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
const root=resolve(dirname(fileURLToPath(import.meta.url)),'../..');
const read=p=>readFileSync(join(root,p),'utf8');
const fail=message=>{throw new Error('Nelvi 1.0.0 documentation layout contract: '+message)};
const archived=JSON.parse(read('.internal/documentation/ARCHIVE-MANIFEST.json')).documents;
// English is primary; every page also exists in German (.de.md) and Simplified Chinese (.zh-CN.md).
const withTranslations=names=>names.flatMap(n=>[n,n.replace(/\.md$/,'.de.md'),n.replace(/\.md$/,'.zh-CN.md')]);
const allowedDocs=new Set(withTranslations(['README.md','NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.md','NELVI-NDK-BUILD-CONTRACT.md']));
const entryPoints=withTranslations(['README.md','docs/entrypoints/README.md','docs/entrypoints/RELEASE.md','docs/README.md']);
// The project README in three languages; AGENTS.md stays internal and is absent from the public repository.
const rootReadme=withTranslations(['README.md']);
const allowedRootMarkdown=new Set(['AGENTS.md',...rootReadme]);
const internalVersion=/\bRC\s*[-_.]?\s*\d+(?:[.-]\d+)*\b|\b1\.0\.0\s*[-.]\s*rc\b/i;
const links=text=>{
  const result=[];let fenced=false;
  for(const line of text.split('\n')){
    if(/^\s*(```|~~~)/.test(line)){fenced=!fenced;continue;}
    if(fenced) continue;
    for(const m of line.matchAll(/(?<!!)\[[^\]]+\]\(([^)]+)\)/g))result.push(m[1].trim().split(/\s+"/)[0]);
  }
  return result;
};
function validateEntry(path,body){
  if(!body.includes('Nelvi 1.0.0'))fail(`missing public version in ${path}`);
  if(internalVersion.test(body))fail(`internal version in canonical entry point ${path}`);
  for(const raw of links(body)){
    if(/^(?:https?:|mailto:|#)/i.test(raw))continue;
    const target=resolve(root,dirname(path),decodeURIComponent(raw.split('#')[0].split('?')[0]));
    if(!target.startsWith(root+sep)||!existsSync(target))fail(`broken canonical link from ${path}: ${raw}`);
    if(target.includes(sep+'.internal'+sep))fail(`public entry links into historical archive: ${raw}`);
  }
}
function checkLayout({entryOverride, docsOverride}={}){
  const rootMarkdown = readdirSync(root, {withFileTypes:true}).filter(e=>e.isFile()&&/\.md$/i.test(e.name)).map(e=>e.name);
  const unexpectedRoot=rootMarkdown.filter(f=>!allowedRootMarkdown.has(f));
  if(unexpectedRoot.length)fail("root Markdown may contain only the project README and AGENTS.md: "+unexpectedRoot.join(', '));
  for(const required of rootReadme)if(!rootMarkdown.includes(required))fail('project README missing: '+required);
  for(const p of entryPoints){
    validateEntry(p,entryOverride?.[p]??read(p));
  }
  const current=docsOverride??readdirSync(join(root,'docs'),{withFileTypes:true})
    .filter(e=>e.isFile()&&e.name.endsWith('.md')).map(e=>e.name);
  const extra=current.filter(f=>!allowedDocs.has(f));
  if(extra.length)fail('obsolete documentation remains active: '+extra.join(', '));
  for(const required of allowedDocs)if(!current.includes(required))fail('required docs landing page/contract missing: '+required);
  if(existsSync(join(root,'docs/architecture'))) {
    const deep=readdirSync(join(root,'docs/architecture')).filter(f=>f.endsWith('.md'));
    if(deep.length)fail('obsolete architecture markdown remains active: '+deep.join(', '));
  }
  const requiredLegacy=['README.md','src/docs/NELVI-WORKSPACE-NEXT-RC-PLAN.md'];
  const origins=new Set(archived.map(d=>d.original));
  for(const p of requiredLegacy)if(!origins.has(p))fail('historical provenance missing: '+p);
  if(!read('docs/public/manifest.json').includes('"draft"'))fail('cleanup must not falsely grant public approval');
  if(!read('src/package.json').includes('check-documentation-layout.mjs'))fail('layout contract not mandatory in check:documentation');
}
function selfTest(){
  const cases=[
    [{ 'docs/entrypoints/README.md':'# Nelvi 1.0.0\nInternal RC10.57'},undefined,'internal version'],
    [{ 'docs/entrypoints/README.md':'# Nelvi 1.0.0\n[obsolete](docs/NELVI-NAR-V1.md)' },undefined,'broken canonical link'],
    [undefined,[...allowedDocs,'OBSOLETE.md'],'obsolete documentation'],
  ];
  for(const [entryOverride,docsOverride,expected] of cases){
    let rejected=false;
    try{checkLayout({entryOverride,docsOverride})}catch(e){rejected=String(e).includes(expected)}
    if(!rejected)fail('negative fixture was not rejected: '+expected);
  }
  console.log('OK documentation-layout negative tests reject internal version, dead links and obsolete live docs');
}
checkLayout();
if(process.argv.includes('--self-test')) selfTest();
console.log('OK Nelvi 1.0.0 canonical entry points, public draft policy, internal historical source separation and doc layout');
