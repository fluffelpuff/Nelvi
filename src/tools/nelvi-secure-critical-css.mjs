import {copyFileSync,existsSync,readFileSync,writeFileSync} from 'node:fs';
import {join,resolve,dirname,relative,isAbsolute} from 'node:path';
import {fileURLToPath} from 'node:url';
import {spawnSync} from 'node:child_process';
import {createHash} from 'node:crypto';

// A single fail-closed output contract for all Angular frontends. Angular
// Beasties emits an inline script when inlineCritical=true. The Nelvi CSP
// forbids it and must never be relaxed to allow it.
const helper='nelvi-deferred-styles.js';
const helperSource=join(dirname(fileURLToPath(import.meta.url)),helper);
const EVENT=/\son[a-z][a-z0-9_-]*\s*=/i;
const SCRIPT_ELEMENT=/<script\b([^>]*)>/gi;
const LINK_ELEMENT=/<link\b[^>]*>/gi;
const beastiesLoader="<script>document.querySelectorAll('link[data-beasties-media]').forEach(function(l){l.media=l.getAttribute('data-beasties-media');l.removeAttribute('data-beasties-media')})</script>";
function attr(tag,name) {
  // Angular-generated attributes are quoted. Reject unknown encodings
  // rather than guessing that the output is safe.
  const match=new RegExp(`(?:^|\\s)${name}\\s*=\\s*(["'])(.*?)\\1`,'i').exec(tag);
  return match?.[2] ?? null;
}
function rejectExecutableMarkup(html){
  const unsafe=/<[a-z][^>]*\son[a-z][a-z0-9_-]*\s*=/i.exec(html);
  if (unsafe) throw Error('Unsafe inline HTML event remains in Angular output: '+unsafe[0].slice(0,160));
  for(const match of html.matchAll(SCRIPT_ELEMENT)){
    const tag=match[0];
    if (!attr(tag,'src') && attr(tag,'type') !== 'application/ld+json')
      throw Error('Unexpected inline script in Angular output');
    if (EVENT.test(tag)) throw Error('Inline script event attribute forbidden');
  }
  if (/javascript\s*:/i.test(html))throw Error('Forbidden javascript: URL in emitted HTML');
}
export function secureCriticalHtml(html){
  let rewritten=0;
  // Only the exact inlineCritical Beasties pattern may be rewritten.
  const found=html.split(beastiesLoader).length-1;
  if(found>1)throw Error('Deferred stylesheet loader emitted more than once');
  let result=html.replace(beastiesLoader,'').replace(LINK_ELEMENT,tag=>{
    if(attr(tag,'data-beasties-media')===null)return tag;
    if(found!==1 || attr(tag,'rel')!=='stylesheet' || attr(tag,'media')!=='print' ||
       attr(tag,'data-beasties-media')!=='all' ||
       !/^(?:\.\/)?[A-Za-z0-9_-]+\.css$/.test(attr(tag,'href')||''))
      throw Error('Unknown deferred stylesheet pattern: '+tag.slice(0,220));
    rewritten++;
    // Keep the Angular resource URL and media attribute; only the switch
    // moves to external JS.
    return tag.replace(/\sdata-beasties-media=(["'])all\1/i,' data-nelvi-deferred-style=""');
  });
  if(found!==(rewritten?1:0))throw Error('Deferred stylesheet loader without a matching stylesheet');
  if(rewritten){
    if(result.includes(helper))throw Error('Deferred stylesheet loader already present');
    if(!/<head(?:\s[^>]*)?>/i.test(result) || !/<\/head>/i.test(result))throw Error('Angular output has no document head');
    // Defer is supported under script-src 'self'; there is only one runtime
    // helper regardless of the number of generated stylesheets.
    result=result.replace(/<head(?:\s[^>]*)?>/i,match=>`${match}<script defer src="./${helper}"></script>`);
  }
  rejectExecutableMarkup(result);
  return {html:result,stylesheets:rewritten};
}
export function secureOutput(target,{pwa=false}={}){
  const out=resolve(target),index=join(out,'index.html');
  if(!existsSync(index))throw Error('Expected Angular index.html missing: '+index);
  const initial=readFileSync(index,'utf8');
  if(initial.includes('nelvi-deferred-styles.js'))throw Error('Angular CSS sanitizer invoked twice');
  const {html,stylesheets}=secureCriticalHtml(initial);
  if(stylesheets){
    // Never ship a public helper until the Angular output contract passes.
    copyFileSync(helperSource,join(out,helper));
    writeFileSync(index,html);
  }
  if(pwa){
    if(!existsSync('ngsw-config.json'))throw Error('Workspace SW config missing');
    const bin=resolve('node_modules/.bin/ngsw-config');
    if(!existsSync(bin))throw Error('Angular ngsw-config CLI missing: refusing stale SW hashes');
    // Angular generated ngsw.json before the HTML was sanitized. Regenerate
    // from the final emitted bytes, including the external helper.
    // ngsw-config resolves its first argument inside the workspace root.
    // Passing an absolute path such as /src/dist makes Angular inspect
    // /src/src/dist. Normalize to a workspace-relative path exactly once.
    const buildDir=relative(process.cwd(),out);
    if(!buildDir || buildDir==='..' || buildDir.startsWith('..'+(process.platform==='win32'?'\\':'/')) || isAbsolute(buildDir))
      throw Error('Angular service worker output must be inside the workspace: '+out);
    const res=spawnSync(bin,[buildDir,'ngsw-config.json'],{encoding:'utf8',stdio:'pipe'});
    if(res.status!==0)throw Error('Cannot regenerate Angular service worker hashes: '+(res.stderr||res.stdout));
    const sw=JSON.parse(readFileSync(join(out,'ngsw.json'),'utf8'));
    for(const rel of ['/index.html',...(stylesheets?['/'+helper]:[])]){
      if(!sw.hashTable?.[rel])throw Error('Service worker does not track '+rel);
    }
    // Ensure the service worker caches the sanitized HTML, not Angular's
    // unsanitized pre-transform index.
    const digest=createHash('sha1').update(readFileSync(index)).digest('hex');
    if(sw.hashTable['/index.html']!==digest)throw Error('Stale index.html hash in ngsw.json');
  }
  return {stylesheets,pwa};
}
// Keep the exported HTML transform pure for exhaustive fixture tests.
if(process.argv[1] && resolve(process.argv[1])===fileURLToPath(import.meta.url)){
  const target=process.argv[2];if(!target)throw Error('Usage: nelvi-secure-critical-css.mjs <dist> [--pwa]');
  const result=await secureOutput(target,{pwa:process.argv.includes('--pwa')});
  console.log('CSP-safe critical CSS:',result.stylesheets,'deferred stylesheet(s);',target);
}
