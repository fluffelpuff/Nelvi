import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtempSync,readFileSync,writeFileSync,existsSync,realpathSync,rmSync,mkdirSync,chmodSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join,resolve} from 'node:path';
import {secureCriticalHtml,secureOutput} from './nelvi-secure-critical-css.mjs';
import {runInNewContext} from 'node:vm';

const input=`<!doctype html><html><head><base href="/"><style>body{background:#fff}</style>
<link rel="stylesheet" href="styles-AB12.css" media="print" data-beasties-media="all">
<noscript><link rel="stylesheet" href="styles-AB12.css"></noscript>
<script src="main-1.js" type="module"></script></head><body><app-root></app-root><script>document.querySelectorAll('link[data-beasties-media]').forEach(function(l){l.media=l.getAttribute('data-beasties-media');l.removeAttribute('data-beasties-media')})</script></body></html>`;
test('Angular Critical CSS retained, inline script removed, one same-origin external loader',()=>{
 const {html,stylesheets}=secureCriticalHtml(input);
 assert.equal(stylesheets,1);
 assert.match(html,/<style>body\{background:#fff\}<\/style>/);
 assert.match(html,/<link rel="stylesheet" href="styles-AB12.css" media="print" data-nelvi-deferred-style="">/);
 assert.match(html,/<script defer src="\.\/nelvi-deferred-styles\.js"><\/script>/);
 assert.doesNotMatch(html,/data-beasties|querySelectorAll/);
 assert.match(html,/<noscript>/);
 assert.equal((html.match(/nelvi-deferred-styles.js/g)||[]).length,1);
});
test('Multiple CSS chunks reuse the same helper and do not generate duplicate runtime loaders',()=>{
 const extra=`<link rel="stylesheet" href="window-shell-123.css" media="print" data-beasties-media="all">`;
 const {html,stylesheets}=secureCriticalHtml(input.replace('</head>',extra+'</head>'));
 assert.equal(stylesheets,2);
 assert.equal((html.match(/data-nelvi-deferred-style=""/g)||[]).length,2);
 assert.equal((html.match(/src="\.\/nelvi-deferred-styles.js"/g)||[]).length,1);
});
test('Unknown loader patterns and inline handlers abort the production build rather than relaxing CSP',()=>{
 for(const source of [
   input.replace("l.removeAttribute","alert(1);l.removeAttribute"),
   input.replace('data-beasties-media="all">','data-beasties-media="screen">'),
   input.replace('href="styles-AB12.css"','href="https://evil.example/a.css"'),
   input.replace('data-beasties-media="all">','onload="this.media=\'all\'">'),
   input.replace('</body>','<div onmouseover="alert(1)"></div></body>'),
   input.replace('<script src="main-1.js" type="module"></script>','<script>alert(1)</script>'),
   input.replace('</body>','<a href="javascript:alert(1)">x</a></body>')
 ]) assert.throws(()=>secureCriticalHtml(source));
});
test('Ordinary stylesheet HTML is unchanged and never receives an extra loader',()=>{
 const html='<!doctype html><html><head><link rel="stylesheet" href="styles.css"></head><body></body></html>';
 assert.deepEqual(secureCriticalHtml(html),{html,stylesheets:0});
});
test('External script activates only Angular-marked links after parse',()=>{
 const code=readFileSync(new URL('./nelvi-deferred-styles.js',import.meta.url),'utf8');
 const good=[{rel:'stylesheet',media:'print'},{rel:'stylesheet',media:'print'}];
 const other={rel:'preload',media:'print'};
 runInNewContext(code,{document:{querySelectorAll:()=>[...good,other]}});
 assert.deepEqual(good.map(e=>e.media),['all','all']);
 assert.equal(other.media,'print');
});
test('Build-output file sanitizer operates in one canonical path and refuses repetition',()=>{
 const dir=mkdtempSync(join(realpathSync(tmpdir()),'nelvi-css-'));
 try{
   writeFileSync(join(dir,'index.html'),input);
   assert.deepEqual(secureOutput(dir),{stylesheets:1,pwa:false});
   assert.ok(existsSync(join(dir,'nelvi-deferred-styles.js')));
   assert.doesNotMatch(readFileSync(join(dir,'index.html'),'utf8'),/querySelectorAll/);
   assert.throws(()=>secureOutput(dir),/invoked twice/);
 }finally{rmSync(dir,{force:true,recursive:true});}
});

// Contract regression for the Docker production build. Angular's ngsw-config
// prepends its workspace root to the first CLI arg. An absolute arg causes
// /src/dist -> /src/src/dist (ENOENT), even when the Angular build succeeded.
test('PWA CLI receives workspace-relative output and hashes final sanitized HTML',()=>{
 const originalCwd=process.cwd();
 const workspace=mkdtempSync(join(realpathSync(tmpdir()),'nelvi-pwa-path-'));
 const out=join(workspace,'dist');
 try {
   mkdirSync(join(workspace,'node_modules','.bin'),{recursive:true});
   mkdirSync(out,{recursive:true});
   writeFileSync(join(workspace,'ngsw-config.json'),'{}');
   writeFileSync(join(out,'index.html'),input);
   const stub=join(workspace,'node_modules','.bin','ngsw-config');
   writeFileSync(stub,`#!/usr/bin/env node
const fs=require('node:fs');
const path=require('node:path');
const crypto=require('node:crypto');
const arg=process.argv[2];
const root=path.join(process.cwd(),arg); // same resolution that caused ENOENT
const html=fs.readFileSync(path.join(root,'index.html'));
const helper=fs.readFileSync(path.join(root,'nelvi-deferred-styles.js'));
const hash=data=>crypto.createHash('sha1').update(data).digest('hex');
fs.writeFileSync(path.join(root,'ngsw.json'),JSON.stringify({hashTable:{'/index.html':hash(html),'/nelvi-deferred-styles.js':hash(helper)}}));
fs.writeFileSync(path.join(process.cwd(),'ngsw-invocation.json'),JSON.stringify({arg,root}));
`);
   chmodSync(stub,0o755);
   process.chdir(workspace);
   // Existing CLI supports both caller forms, but receives a relative path.
   assert.deepEqual(secureOutput(resolve('dist'),{pwa:true}),{stylesheets:1,pwa:true});
   assert.deepEqual(JSON.parse(readFileSync(join(workspace,'ngsw-invocation.json'),'utf8')),{arg:'dist',root:out});
   assert.doesNotMatch(readFileSync(join(out,'index.html'),'utf8'),/querySelectorAll/);
 } finally {process.chdir(originalCwd);rmSync(workspace,{recursive:true,force:true});}
});
