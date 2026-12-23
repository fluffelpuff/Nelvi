#!/usr/bin/env node
/**
 * Real Chromium + built Angular Compose UI E2E.
 * Only page.json, submission POST and one test image are intercepted with
 * fixed public-shaped fixtures. The page programs come from the real generator and compiler
 * of the Core (needs Go and NELVI_NEXAC). This tests rendering, page actions and form UX; it is NOT a Core
 * publish/authentication E2E and does not claim to persist form submissions.
 * CI serves actual Compose binaries/builds on localhost:18430.
 */
import assert from 'node:assert/strict';
import {spawn,spawnSync} from 'node:child_process';
import {existsSync,mkdtempSync,readFileSync,rmSync,mkdirSync,writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {setTimeout as pause} from 'node:timers/promises';
import {publicFixture,validatePublicFixture} from './compose-browser-fixtures.mjs';
import {assertComposeBrowserTarget,assertComposePage,assertComposeDiagnostics,COMPOSE_VIEWPORTS} from './compose-browser-assertions.mjs';

const option=(key,defaultValue)=>{const idx=process.argv.indexOf(key);return idx<0?defaultValue:process.argv[idx+1];};
const target=assertComposeBrowserTarget(option('--url','http://localhost:18430/'));
const snapshotsDir=option('--screenshot-dir','');
const browser=[process.env.NELVI_BROWSER_BIN,'/usr/bin/chromium','/usr/bin/google-chrome','/usr/bin/chromium-browser'].filter(Boolean).find(existsSync);
if(!browser)throw Error('BLOCKED: real Chrome/Chromium required for this browser check');
const scratch=mkdtempSync(join(tmpdir(),'nelvi-compose-browser-'));
const profile=join(scratch,'chrome');
let proc,session,stderr='';
class CDP {
 constructor(url){this.url=url;this.pending=new Map();this.callbacks=new Map();this.serial=0;}
 async open(){
  this.ws=new WebSocket(this.url);
  await new Promise((resolve,reject)=>{this.ws.addEventListener('open',resolve,{once:true});this.ws.addEventListener('error',()=>reject(Error('CDP connection failed')),{once:true});});
  this.ws.addEventListener('message',event=>{
   let message;try{message=JSON.parse(String(event.data));}catch{return;}
   if(message.id){const p=this.pending.get(message.id);if(!p)return;this.pending.delete(message.id);clearTimeout(p.timer);message.error?p.reject(Error(message.error.message)):p.resolve(message.result||{});}
   else for(const handler of this.callbacks.get(message.method)||[])handler(message.params||{});
  });
  this.ws.addEventListener('close',()=>{for(const p of this.pending.values()){clearTimeout(p.timer);p.reject(Error('CDP browser closed'));}this.pending.clear();});
 }
 on(name,callback){const c=this.callbacks.get(name)||[];c.push(callback);this.callbacks.set(name,c);}
 call(method,params={}){return new Promise((resolve,reject)=>{
  const id=++this.serial;
  const timer=setTimeout(()=>{if(this.pending.delete(id))reject(Error(`CDP timeout ${method}`));},12000);
  this.pending.set(id,{timer,resolve,reject});
  this.ws.send(JSON.stringify({id,method,params}));
 });}
 close(){this.ws?.close();}
}
async function port(){
 for(let i=0;i<100;i++){
  const file=join(profile,'DevToolsActivePort');
  if(existsSync(file)){const n=Number(readFileSync(file,'utf8').split('\n')[0]);if(n>0)return n;}
  if(proc.exitCode!==null)throw Error('Chromium exited: '+stderr.slice(-1500));
  await pause(100);
 }
 throw Error('Chromium debug port unavailable: '+stderr.slice(-1200));
}
async function evaluate(expression){
 const data=await session.call('Runtime.evaluate',{expression,returnByValue:true,awaitPromise:true});
 if(data.exceptionDetails)throw Error(`Browser JS error: ${data.exceptionDetails.text} ${data.exceptionDetails.exception?.description||''}`);
 return data.result?.value;
}
async function until(expression,expected,description){
 for(let i=0;i<80;i++){
  const value=await evaluate(expression);
  if(typeof expected==='function'?expected(value):value===expected)return value;
  await pause(100);
 }
 throw Error(`Timed out waiting for ${description}; last=${JSON.stringify(await evaluate(expression))}`);
}
async function navigate(){
 const nav=await session.call('Page.navigate',{url:target});
 if(nav.errorText)throw Error(`Could not load actual Compose Angular: ${nav.errorText}`);
 await until('Boolean(document.querySelector("nelvi-compose-root .page-root, nelvi-compose-root .state[role=alert]"))',true,'Angular Compose to resolve');
}
const pageSnapshot=`(() => ({
 title:document.title,root:!!document.querySelector('nelvi-compose-page .page-root'),
 heading:document.querySelector('nelvi-compose-page h1')?.textContent?.trim()||'',
 count:document.querySelector('nelvi-compose-page .page-text')?.textContent?.trim()||'',
 collection:!!document.querySelector('.page-collection .page-item'),
 localForm:!!document.querySelector('form.page-form'),
 coreForm:!!document.querySelector('nelvi-compose-submission-form form'),
 caption:!!document.querySelector('figure.page-media figcaption'),
 hasFrames:!!document.querySelector('iframe,frame,frameset'),
 bodyWidth:Math.max(document.documentElement.scrollWidth,document.body.scrollWidth),viewport:innerWidth,
}))()`;
const click=`label => { const button=[...document.querySelectorAll('button')].find(el=>el.textContent?.trim()===label);if(!button)throw Error('Missing button: '+label);button.click();return true;}`;
const changeInput=`(selector,value)=>{const el=document.querySelector(selector);if(!el)throw Error('Missing input: '+selector);const prototype=el.tagName==='TEXTAREA'?HTMLTextAreaElement.prototype:HTMLInputElement.prototype;Object.getOwnPropertyDescriptor(prototype,'value').set.call(el,value);el.dispatchEvent(new Event('input',{bubbles:true}));return true;}`;
const submitForm=`selector=>{const form=document.querySelector(selector);if(!form)throw Error('Missing form: '+selector);form.requestSubmit();return true;}`;
const countText=`document.querySelector('nelvi-compose-page .page-text')?.textContent?.trim()`;
/** The answer of page.json: the page with the program the Core would deliver. */
function compiled(revision){
 const fixture=publicFixture(revision);
 validatePublicFixture(fixture);
 const input=join(scratch,`${revision}.json`),output=join(scratch,`${revision}.nxb`);
 writeFileSync(input,JSON.stringify({path:fixture.path,title:fixture.title,document:fixture.document}));
 const run=spawnSync('go',['test','-C',fileURLToPath(new URL('../backend',import.meta.url)),'./internal/composepage','-run','^TestBrowserFixture$','-count=1'],{encoding:'utf8',env:{...process.env,NELVI_COMPOSE_PAGE_IN:input,NELVI_COMPOSE_PAGE_OUT:output}});
 if(run.status!==0)throw Error('Could not compile the fixture page: '+(run.stderr||'')+(run.stdout||''));
 const {document,...page}=fixture;
 return {...page,program:readFileSync(output).toString('base64')};
}
const pages={first:compiled('first'),updated:compiled('updated')};
let currentFixture=pages.first, mode='normal',submissionResponse=503;
const submissions=[], networkExceptions=[],brokenAssets=[],foreignScripts=[],failedInterceptions=[],unexpectedMutations=[];
const origin=new URL(target).origin;
const jsonHeaders=[{name:'Content-Type',value:'application/json; charset=utf-8'},{name:'Cache-Control',value:'no-store'}];
function respond(event){
 const url=new URL(event.request.url);
 if(event.request.method==='GET' && url.href==='https://example.invalid/fixture-image.png') {
  const pixel='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wla3mQAAAAASUVORK5CYII=';
  return session.call('Fetch.fulfillRequest',{requestId:event.requestId,responseCode:200,responseHeaders:[{name:'Content-Type',value:'image/png'},{name:'Cache-Control',value:'no-store'}],body:pixel});
 }
 if(url.origin!==origin){failedInterceptions.push('Unexpected intercepted origin '+url.origin);return session.call('Fetch.failRequest',{requestId:event.requestId,errorReason:'BlockedByClient'});}
 if(url.pathname==='/_nelvi/compose/page.json' && event.request.method==='GET'){
  const result=mode==='unavailable'?{error:'unavailable'}:mode==='invalid'?{...currentFixture,path:'/wrong'}:currentFixture;
  const code=mode==='unavailable'?404:200;
  return session.call('Fetch.fulfillRequest',{requestId:event.requestId,responseCode:code,responseHeaders:jsonHeaders,body:Buffer.from(JSON.stringify(result)).toString('base64')});
 }
 if(url.pathname==='/_nelvi/compose/submission' && event.request.method==='POST'){
  try{submissions.push(JSON.parse(event.request.postData||'{}'));}catch{failedInterceptions.push('Malformed form submission');}
  return session.call('Fetch.fulfillRequest',{requestId:event.requestId,responseCode:submissionResponse,responseHeaders:jsonHeaders,body:Buffer.from(submissionResponse===200?'{}':'{"error":"denied"}').toString('base64')});
 }
 failedInterceptions.push(`Unexpected route: ${event.request.method} ${url.pathname}`);
 return session.call('Fetch.failRequest',{requestId:event.requestId,errorReason:'BlockedByClient'});
}
try {
 const live=await fetch(target,{signal:AbortSignal.timeout(10000)});
 assert.equal(live.status,200,'actual Compose service is not serving its Angular entrypoint');
 assert.match(live.headers.get('content-security-policy')||'',/frame-ancestors 'none'/,'live Compose missing frame protection');
 proc=spawn(browser,['--headless=new','--no-sandbox','--disable-dev-shm-usage','--disable-gpu','--disable-background-networking','--no-first-run','--no-default-browser-check','--disable-extensions','--remote-debugging-port=0',`--user-data-dir=${profile}`,'about:blank'],{stdio:['ignore','ignore','pipe']});
 proc.stderr.on('data',chunk=>{stderr=(stderr+String(chunk)).slice(-5000);});
 const p=await port();const tabs=await (await fetch(`http://127.0.0.1:${p}/json/list`,{signal:AbortSignal.timeout(5000)})).json();
 const tab=tabs.find(t=>t.type==='page');assert.ok(tab?.webSocketDebuggerUrl,'Chrome did not expose real page');
 session=new CDP(tab.webSocketDebuggerUrl);await session.open();
 session.on('Runtime.exceptionThrown',event=>networkExceptions.push(event.exceptionDetails?.text||'uncaught exception'));
 session.on('Network.responseReceived',event=>{
  if(event.response?.status>=400&&/\.(js|css)(\?|$)/i.test(event.response?.url||''))brokenAssets.push(`${event.response.status}: ${event.response.url}`);
 });
 session.on('Network.loadingFailed',event=>{if(['Script','Stylesheet'].includes(event.type))brokenAssets.push(`${event.type}: ${event.errorText}`);});
 session.on('Network.requestWillBeSent',event=>{
  if(event.type==='Script'&&new URL(event.request.url).origin!==origin)foreignScripts.push(event.request.url);
  if(!['GET','HEAD','OPTIONS'].includes(event.request.method) && !event.request.url.startsWith(origin+'/_nelvi/compose/submission'))unexpectedMutations.push(event.request.method+' '+event.request.url);
 });
 session.on('Fetch.requestPaused',event=>{void respond(event).catch(err=>failedInterceptions.push(err.message));});
 await session.call('Page.enable');await session.call('Runtime.enable');await session.call('Network.enable');
 await session.call('Network.setCacheDisabled',{cacheDisabled:true});
 await session.call('Network.setBypassServiceWorker',{bypass:true});
 // Browser fixture intercepts public JSON, form response and a 1px test image, never the main Angular JS/CSS.
 await session.call('Fetch.enable',{patterns:[
  {urlPattern:'*/_nelvi/compose/page.json*',requestStage:'Request'},
  {urlPattern:'*/_nelvi/compose/submission',requestStage:'Request'},
  {urlPattern:'https://example.invalid/fixture-image.png',requestStage:'Request'}
 ]});
 for(const viewport of COMPOSE_VIEWPORTS){
  currentFixture=pages.first;mode='normal';submissionResponse=503;submissions.length=0;
  await session.call('Emulation.setDeviceMetricsOverride',{...viewport,deviceScaleFactor:1,mobile:false});
  await navigate();await until('document.querySelector("nelvi-compose-page h1")?.textContent?.trim()','Browserprobe','fixture heading');
  assertComposePage(await evaluate(pageSnapshot),'Browserprobe');
  assert.equal(await evaluate(countText),'Zähler: 0');
  await evaluate(`(${click})('Erhöhen')`);
  await until(countText,'Zähler: 1','increment action');
  await evaluate(`(${click})('Mehr anzeigen')`);
  await until('document.body.textContent.includes("Sichtbarer Hinweis")',true,'conditional text');
  await evaluate(`(${click})('Mehr anzeigen')`);
  await until('document.body.textContent.includes("Sichtbarer Hinweis")',false,'hidden text');
  await evaluate(`(${submitForm})('form.page-form')`);
  assert.equal(await evaluate('document.querySelector("form.page-form input")?.matches(":invalid")'),true,'required input must be invalid');
  assert.equal(await evaluate('document.body.textContent.includes("Lokale Bestätigung")'),false,'invalid local form ran its action');
  await evaluate(`(${changeInput})('form.page-form input','Ada')`);
  await evaluate(`(${submitForm})('form.page-form')`);
  await until('document.body.textContent.includes("Lokale Bestätigung")',true,'local form submit');
  assert.equal(submissions.length,0,'local form must not call Core');
  await evaluate(`(${click})('Zurücksetzen')`);
  await until(countText,'Zähler: 0','reset action');
  await until('document.body.textContent.includes("Lokale Bestätigung")',false,'visibility after reset');
  if(viewport.width===1440){
   // Contact form request is deliberately intercepted: exercise error -> success UI
   // without persisting a message or claiming the Core accepted it.
   await evaluate(`(${changeInput})('nelvi-compose-submission-form input[name=email]','ada@example.test')`);
   await evaluate(`(${changeInput})('nelvi-compose-submission-form textarea[name=message]','Hallo Nelvi')`);
   await evaluate(`(${submitForm})('nelvi-compose-submission-form form')`);
   await until('Boolean(document.querySelector("nelvi-compose-submission-form [role=alert]"))',true,'Core-form rejection UI');
   assert.equal(submissions.length,1);
   assert.equal(submissions[0].values.email,'ada@example.test');
   assert.equal(submissions[0].values.message,'Hallo Nelvi');
   assert.equal(submissions[0].path,'/');
   assert.equal(submissions[0].website,'');
   submissionResponse=200;
   await evaluate(`(${submitForm})('nelvi-compose-submission-form form')`);
   await until('Boolean(document.querySelector("nelvi-compose-submission-form [role=status]"))',true,'Core-form success UI');
   assert.equal(submissions.length,2);
  }
  if(snapshotsDir){mkdirSync(snapshotsDir,{recursive:true});const shot=await session.call('Page.captureScreenshot',{format:'png',captureBeyondViewport:false});writeFileSync(join(snapshotsDir,`compose-${viewport.width}.png`),Buffer.from(shot.data,'base64'));}
  console.log(`PASS compiled Compose ${viewport.width}px: page program, actions, form, responsive and no frames`);
 }
 currentFixture=pages.updated;
 await navigate();await until('document.querySelector("nelvi-compose-page h1")?.textContent?.trim()','Seite aktualisiert','updated publication-shaped fixture');
 assertComposePage(await evaluate(pageSnapshot),'Seite aktualisiert');
 assert.equal(await evaluate(countText),'Zähler: 0','page reload must have its own values');
 mode='invalid';await navigate();await until('Boolean(document.querySelector("nelvi-compose-root .state[role=alert]"))',true,'invalid page projection fail-closed');
 assert.equal(await evaluate('Boolean(document.querySelector("nelvi-compose-page"))'),false,'stale page rendered after invalid server projection');
 mode='unavailable';await navigate();await until('Boolean(document.querySelector("nelvi-compose-root .state[role=alert]"))',true,'unpublished page fail-closed');
 assert.equal(await evaluate('Boolean(document.querySelector("nelvi-compose-page"))'),false,'unavailable page kept content');
 assertComposeDiagnostics(networkExceptions,brokenAssets,foreignScripts);
 assert.deepEqual(failedInterceptions,[],'fixture transport unexpectedly failed');
 assert.deepEqual(unexpectedMutations,[],'public Compose performed an unexpected state-changing HTTP request');
 console.log('PASS real browser: page reinitialization, unavailable/invalid projections fail closed, compiled assets and browser diagnostics');
 console.log('NOTE: public JSON and form responses were injected at the browser boundary; Core create/publish/rollback and authorized submissions require separate live Core tests.');
}finally{
 session?.close();proc?.kill('SIGTERM');
 if(proc)await Promise.race([new Promise(r=>proc.once('exit',r)),pause(1500)]);
 if(proc?.exitCode===null)proc.kill('SIGKILL');
 rmSync(scratch,{force:true,recursive:true,maxRetries:10,retryDelay:200});
}
