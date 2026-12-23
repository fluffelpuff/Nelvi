// Browser/API contract regression, not a visual or UI test.
import { nativeDisplaySize, nativeAppStreamURL, matchesNativeApp, sameNativeDisplaySize, nativeSessionPresentation } from '../frontend/src/app/apps/runtime/nelvi-native-app-contract.ts';
import type { NelviRuntimeSession } from '../frontend/src/app/core/nelvi.models.ts';

function assert(condition: unknown, message: string): asserts condition { if (!condition) throw new Error(message); }
function rejects(action: () => unknown): boolean { try { action(); return false; } catch { return true; } }
export function testNativeAppContract(): void {
  const id = 'session-0123456789abcdef01234567';
  assert(sameNativeDisplaySize(nativeDisplaySize(1280,720),{width:1280,height:720}),'exact content area');
  assert(sameNativeDisplaySize(nativeDisplaySize(1280,720,2),{width:2560,height:1440}),"Retina physical pixels");
  assert(sameNativeDisplaySize(nativeDisplaySize(5000,3000),{width:3600,height:2160}),'server upper bounds preserve aspect');
  assert(sameNativeDisplaySize(nativeDisplaySize(100,100),{width:320,height:240}),'server lower bounds');
  assert(nativeDisplaySize(0,0)===null && nativeDisplaySize(Infinity,700)===null,'hidden and invalid geometry');
  assert(nativeAppStreamURL(id,'https://nelvi.example','wss://nelvi.example/ws')===`wss://nelvi.example/_nelvi/native/${id}/stream`,'fixed same-origin stream');
  assert(rejects(()=>nativeAppStreamURL(id,'https://nelvi.example','ws://nelvi.example/ws')),'downgrade denied');
  assert(rejects(()=>nativeAppStreamURL(id,'https://nelvi.example','wss://other.example/ws')),'foreign origin denied');
  assert(rejects(()=>nativeAppStreamURL('../evil','https://nelvi.example','wss://nelvi.example/ws')),'invalid id denied');
  assert(rejects(()=>nativeAppStreamURL(id,'https://nelvi.example','wss://user:pass@nelvi.example/ws')),'URL credentials denied');
  const win={app:{id:'org.example.editor',bundleId:'bundle'},id:'window',instanceId:'instance',windowType:'main'};
  const session: NelviRuntimeSession={id,providerId:'provider',runtimeKind:'native-linux',organizationId:'org',userId:'user',appId:'org.example.editor',native:{bundleId:'bundle',artifactSha256:'a'.repeat(64),appInstanceId:'instance',windowId:'window',windowType:'main'},state:'running',createdAt:'',updatedAt:''};
  assert(matchesNativeApp(session,id,'user','org',win),'own running native app');
  assert(nativeSessionPresentation({...session,state:'starting',attachment:{startupPhase:'graphics'}})?.state==='starting','startup not a transport failure');
  assert(nativeSessionPresentation({...session,state:'terminated',lastError:'NATIVE_START_PROCESS_EXITED'})?.detailKey==='native.errorProcess','diagnosis survives cleanup');
  assert(nativeSessionPresentation({...session,state:"failed",lastError:"NATIVE_DISPLAY_INITIALIZATION_FAILED"})?.detailKey==="native.errorDisplay","display failure remains distinguishable");
  assert(!matchesNativeApp({...session,nativeLifecycle:{recoveryTarget:'running'}},id,'user','org',win),'recovery fence denies attach');
  assert(!matchesNativeApp(session,id,'other','org',win) && !matchesNativeApp(session,id,'user','other',win),'tenant mismatch denied');
  assert(!matchesNativeApp({...session,state:'suspended'},id,'user','org',win),'suspended native app denied');
  assert(!matchesNativeApp({...session,appId:'other'},id,'user','org',win),'other app denied');
  assert(!matchesNativeApp(session,id,'user','org',{...win,id:'other-window'}),'wrong window denied');
  assert(!matchesNativeApp({...session,native:undefined},id,'user','org',win),'unbound session denied');
}

testNativeAppContract();
console.log('OK native app browser contract');
