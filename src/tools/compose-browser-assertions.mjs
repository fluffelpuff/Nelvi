import assert from 'node:assert/strict';
export const COMPOSE_VIEWPORTS=[{width:1440,height:900},{width:768,height:900},{width:390,height:844}];
export function assertComposeBrowserTarget(raw){
 const u=new URL(raw);
 assert.equal(u.protocol,'http:','isolated Compose browser must use HTTP');
 assert.ok(['127.0.0.1','localhost'].includes(u.hostname),'Compose browser is loopback-only');
 assert.equal(u.pathname,'/');assert.equal(u.search,'');assert.equal(u.hash,'');
 assert.equal(u.username,'');assert.equal(u.password,'');
 return u.origin+'/';
}
export function assertComposePage(state,heading){
 assert.equal(state.root,true,'compiled Compose did not render the page program');
 assert.ok(state.title.includes(heading),'document title not updated');
 assert.equal(state.heading,heading,'expected heading not rendered');
 assert.equal(state.collection,true,'public collection not displayed');
 assert.equal(state.localForm,true,'local form absent');
 assert.equal(state.coreForm,true,'submission form absent');
 assert.equal(state.caption,true,'image caption absent');
 assert.equal(state.hasFrames,false,'page unexpectedly contains a frame');
 assert.ok(state.bodyWidth<=state.viewport+2,`horizontal body overflow: ${state.bodyWidth}px > ${state.viewport}px`);
}
export function assertComposeDiagnostics(exceptions,brokenAssets,foreignScripts){
 assert.deepEqual(exceptions,[],'browser runtime exception');
 assert.deepEqual(brokenAssets,[],'compiled CSS/JS asset failed');
 assert.deepEqual(foreignScripts,[],'foreign script loaded into public Compose');
}
