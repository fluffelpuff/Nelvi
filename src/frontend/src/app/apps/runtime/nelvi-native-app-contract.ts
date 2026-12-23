import type { NelviClientContext, NelviRuntimeSession } from '../../core/nelvi.models';
import { nativeDisplaySize as framebufferSize } from '../../../vendor/novnc/core/nelvi-display.js';

export interface NativeDisplaySize { width: number; height: number; }
export interface NativeWindowIdentity { app: {id:string; bundleId?:string}; id:string; instanceId:string; windowType:string; }
export function nativeWindowContext(window: NativeWindowIdentity): NelviClientContext {
  return {appId:window.app.id,bundleId:window.app.bundleId,appInstanceId:window.instanceId,windowId:window.id,windowType:window.windowType};
}
export function nativeDisplaySize(width: number, height: number, dpr = 1): NativeDisplaySize | null {
  return framebufferSize(width, height, dpr);
}
export function sameNativeDisplaySize(a: NativeDisplaySize | null, b: NativeDisplaySize | null): boolean {
  return !!a && !!b && a.width === b.width && a.height === b.height;
}
/** Same-origin Core stream, never an address supplied by a provider or package. */
export function nativeAppStreamURL(sessionId: string, pageOrigin: string, coreWebsocket: string): string {
  if (!/^session-[a-f0-9]{24}$/.test(sessionId)) throw new Error('Invalid native session');
  const core = new URL(coreWebsocket);
  if (!['ws:', 'wss:'].includes(core.protocol) || core.username || core.password) throw new Error('Invalid native stream origin');
  if (new URL(core.origin.replace(/^ws/, 'http')).origin !== pageOrigin) throw new Error('Native app requires same-origin browser session');
  return `${core.origin}/_nelvi/native/${sessionId}/stream`;
}
export function matchesNativeAppIdentity(session: NelviRuntimeSession, id: string, userId: string, organizationId: string, window: NativeWindowIdentity): boolean {
  const binding = session.native;
  return /^session-[a-f0-9]{24}$/.test(id) && !!userId && !!organizationId && !!window.app.bundleId && session.id === id &&
    session.userId === userId && session.organizationId === organizationId && session.runtimeKind === 'native-linux' &&
    session.appId === window.app.id && !!binding && binding.bundleId === window.app.bundleId && binding.appInstanceId === window.instanceId &&
    binding.windowId === window.id && binding.windowType === window.windowType && /^[a-f0-9]{64}$/.test(binding.artifactSha256);
}
export function matchesNativeApp(session: NelviRuntimeSession, id: string, userId: string, organizationId: string, window: NativeWindowIdentity): boolean {
  return matchesNativeAppIdentity(session,id,userId,organizationId,window) && session.state === 'running' && !session.nativeLifecycle?.recoveryTarget;
}

/** Only display fixed, localized diagnostics, never provider stderr or addresses. */
export function nativeSessionPresentation(session: NelviRuntimeSession): {state:'starting'|'recovering'|'suspended'|'stopping'|'terminated'|'failed'; detailKey:string} | null {
  const errors: Record<string,string> = {
    NATIVE_START_PREPARATION_FAILED:'native.errorPreparation', NATIVE_START_PROCESS_EXITED:'native.errorProcess',
    NATIVE_DISPLAY_INITIALIZATION_FAILED:"native.errorDisplay",
    NATIVE_RUNTIME_EVIDENCE_UNAVAILABLE:"native.errorEvidence", NATIVE_RUNTIME_TIMEOUT:"native.errorTimeout", NATIVE_RUNTIME_STORAGE_FAILED:"native.errorStorage", NATIVE_RUNTIME_ISOLATION_FAILED:"native.errorIsolation", NATIVE_RUNTIME_RESOURCE_FAILED:"native.errorResources",
    NATIVE_START_PROVIDER_CHANGED:'native.errorProvider', 'native login or app authorization revoked':'native.errorAuthorization',
    'native egress activation not verified':'native.errorEgress', 'native launch interrupted':'native.errorPreparation'
  };
  if (session.state === 'failed' || session.state === 'terminated') return {state:session.lastError ? 'failed' : session.state, detailKey:session.lastError ? (Object.hasOwn(errors,session.lastError) ? errors[session.lastError] : 'native.errorSession') : ''};
  if (session.state === 'stopping' || session.state === 'suspended') return {state:session.state,detailKey:''};
  if (session.nativeLifecycle?.recoveryTarget) return {state:'recovering',detailKey:'native.phaseRecovery'};
  if (session.state === 'pending' || session.state === 'starting') {
    const phases:Record<string,string> = {preparing:'native.phasePreparing',creating:'native.phasePreparing',graphics:'native.phaseGraphics',egress:'native.phaseEgress',application:'native.phaseApplication'};
    const phase = session.attachment?.['startupPhase'];
    return {state:'starting',detailKey:typeof phase === 'string' && Object.hasOwn(phases,phase) ? phases[phase] : 'native.phasePreparing'};
  }
  return null;
}
