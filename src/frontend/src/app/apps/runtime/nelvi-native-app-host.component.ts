import { AfterViewInit, Component, effect, ElementRef, HostListener, Input, OnDestroy, signal, untracked, ViewChild, ChangeDetectionStrategy } from '@angular/core';
import { NelviCoreApiService } from '../../core/nelvi-core-api.service';
import { NelviProtocolError } from '../../core/nelvi-websocket.service';
import { NelviClientPlatformService } from '../../core/nelvi-client-platform.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviWindowManagerService } from '../../shell/window-manager/nelvi-window-manager.service';
import { NelviDialogService } from "../../shell/dialog/nelvi-dialog.service";
import { NelviAppRuntimeService, NelviAppWindowDescriptor } from './nelvi-app-runtime.service';
import { matchesNativeApp, matchesNativeAppIdentity, nativeDisplaySize, nativeAppStreamURL, NativeDisplaySize, sameNativeDisplaySize, nativeWindowContext, nativeSessionPresentation } from './nelvi-native-app-contract';
import type RFB from '../../../vendor/novnc/core/rfb.js';
import { observePixelRatio } from '../../../vendor/novnc/core/nelvi-display.js';

interface NativeRfb extends RFB { releaseInput(): void; handshakePhase(): string; }

/** Workspace-only installed Native App host. */
@Component({
  selector: 'nelvi-native-app-host', standalone: true,
  template: `
    <div #surface class="native-surface" (pointerdown)="focusSurface()" (focusout)="onSurfaceBlur($event)"></div>
    @if (state() !== 'ready' || resizeFailed()) {
      <div class="native-status" role="status">
        <span>{{ locale.t(resizeFailed() ? 'native.resizeFailed' : 'native.' + state()) }}</span>
        @if (detailKey()) { <span>{{ locale.t(detailKey()) }}</span> }
        @if (state() === 'disconnected' || state() === 'suspended' || state() === 'failed' || state() === 'terminated' || resizeFailed()) {
          <button type="button" (click)="retry()">{{ locale.t(state() === 'suspended' ? 'native.resume' : 'native.retry') }}</button>
        }
      </div>
    }
  `,
  changeDetection: ChangeDetectionStrategy.Eager,
  styles: [`:host{position:relative;display:block;min-width:0;min-height:0;width:100%;height:100%;overflow:hidden}
    .native-surface{position:absolute;inset:0;overflow:hidden}
    .native-status{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:12px;background:var(--nelvi-surface,#242424);color:var(--nelvi-text,#fff);text-align:center;padding:16px}
    .native-status button{font:inherit;cursor:pointer}`]
})
export class NelviNativeAppHostComponent implements AfterViewInit, OnDestroy {
  @Input({required:true}) descriptor!: NelviAppWindowDescriptor;
  @ViewChild('surface', {static:true}) private surface!: ElementRef<HTMLDivElement>;
  readonly state = signal<'connecting'|'starting'|'ready'|'disconnected'|'suspended'|'recovering'|'stopping'|'terminated'|'failed'>('connecting');
  readonly detailKey = signal('');
  readonly resizeFailed = signal(false);
  private rfb?: NativeRfb;
  private observer?: ResizeObserver;
  private stopPixelRatio?: () => void;
  private timer?: ReturnType<typeof setTimeout>;
  private connectTimer?: ReturnType<typeof setTimeout>;
  private generation = 0;
  private disposed = false;
  private connecting = false;
  private resizing = false;
  private desired: NativeDisplaySize | null = null;
  private applied: NativeDisplaySize | null = null;
  private inputEnabled = false;
  private ownerId = '';
  private organizationId = '';
  private readonly stopConnection: () => void;
  private readonly stopSessionEvents: () => void;
  private statusChecking = false;
  private statusPending = false;
  private statusTimer?: ReturnType<typeof setTimeout>;
  private restarting = false;
  private everReady = false;
  private failureDialogOpen = false;
  private failureReported = false;

  constructor(private readonly api: NelviCoreApiService, private readonly platform: NelviClientPlatformService,
    private readonly runtime: NelviRuntimeService, private readonly manager: NelviWindowManagerService,
    private readonly apps: NelviAppRuntimeService, readonly locale: NelviLocaleService, private readonly dialogs: NelviDialogService) {
    effect(() => {
      const windowState = this.manager.windows().find(w => w.id === this.descriptor?.id);
      const authenticated = this.runtime.authenticated();
      const user = this.runtime.user();
      const organization = this.runtime.organization()?.id || user?.organizationId || '';
      const ready = this.state() === 'ready';
      const failed = this.resizeFailed();
      if (this.state() === "failed" || (!this.everReady && this.state() === "terminated")) { void this.reportStartupFailure(); }
      if ((this.rfb || this.connecting || this.waitingForStartup()) && (!authenticated || (this.ownerId && (this.ownerId !== user?.id || this.organizationId !== organization)))) this.drop();
      this.setInput(!!windowState?.active && !windowState.minimized && ready && !failed && authenticated && !document.hidden && document.hasFocus());
      if (windowState && !windowState.minimized && ready) this.measure();
    });
    this.stopConnection = this.runtime.websocket.onConnection(state => {
      if (this.disposed) return;
      if (state !== 'connected') {
        if (this.state() === "failed" || this.state() === "terminated") return;
        if (this.waitingForStartup()) { this.detailKey.set('native.statusUnavailable'); return; }
        this.drop(); this.detailKey.set('native.errorTransport'); return;
      }
      if (this.waitingForStartup()) { void this.refreshSessionState(); return; }
      // A transport reconnect may reattach an already bound session, but must
      // never launch a new app or resume a suspended one implicitly.
      if (this.runtime.workspacePresentationReady() && this.runtime.websocket.workspaceLease() && this.surface && this.descriptor && this.state() === 'disconnected' && this.visible() && this.runtime.authenticated() &&
          this.apps.windows().some(w => w.id === this.descriptor?.id && !!w.nativeSession)) void this.connect();
    });
    // Transport connected can precede Workspace lease reattachment. Retry an
    // existing detached view only when the verified Workspace is available.
    effect(()=>{
      const ready=this.runtime.workspacePresentationReady();
      const lease=this.runtime.websocket.workspaceLease();
      const connected=this.runtime.websocket.state()==='connected';
      if(ready&&lease&&connected)untracked(()=>{
        if(!this.disposed&&this.surface&&this.descriptor&&this.state()==='disconnected'&&this.visible()&&this.runtime.authenticated()&&this.apps.windows().some(w=>w.id===this.descriptor.id&&!!w.nativeSession))void this.connect();
      });
    });
    this.stopSessionEvents = this.runtime.websocket.on<{nativeChanged?:boolean;ownerId?:string}>("nelvi.runtime.session.updated", data => { if(data?.nativeChanged && data.ownerId === this.runtime.user()?.id) void this.refreshSessionState(); });
  }

  ngAfterViewInit(): void {
    this.observer = new ResizeObserver(() => this.measure());
    this.observer.observe(this.surface.nativeElement);
    this.stopPixelRatio = observePixelRatio(() => this.measure());
    void this.connect();
  }

  private async connect(resume = false): Promise<void> {
    if (this.disposed || this.connecting || this.rfb) return;
    const generation = ++this.generation;
    this.connecting = true;
    this.state.set('connecting');
    this.detailKey.set('');
    let stage = 'native.errorLaunch';
    try {
      if (this.descriptor.app.type !== 'native-linux' || !this.runtime.authenticated() || this.platform.kind() !== 'web') throw new Error('Native app unavailable');
      const user = this.runtime.user();
      const org = this.runtime.organization()?.id || user?.organizationId || '';
      this.ownerId = user?.id || '';
      this.organizationId = org;
      const context = nativeWindowContext(this.descriptor);
      const id = await this.apps.ensureNativeSession(this.descriptor);
      if (!this.current(generation)) return;

      await this.apps.syncNativeExecution(this.descriptor.instanceId);
      if (!this.current(generation)) return;

      stage = 'native.errorSession';
      const url = nativeAppStreamURL(id, location.origin, this.platform.websocketUrl());
      let session = await this.api.runtimeSession(id,context);
      if (!this.current(generation)) return;
      if (!matchesNativeAppIdentity(session,id,user?.id||'',org,this.descriptor)) throw new Error('Native app mismatch');
      if (session.state === "suspended" && matchesNativeAppIdentity(session,id,user?.id||"",org,this.descriptor)) {
        if (!resume) { this.state.set("suspended"); return; }
        session = await this.api.startRuntimeSession(id,{},context);
        if (!this.current(generation)) return;
      }
      if (!matchesNativeAppIdentity(session,id,user?.id||'',org,this.descriptor)) throw new Error('Native app mismatch');
      const presentation = nativeSessionPresentation(session);
      if (presentation) { this.state.set(presentation.state); this.detailKey.set(presentation.detailKey); this.scheduleStatus(); return; }
      if (!matchesNativeApp(session, id, user?.id || '', org,this.descriptor)) throw new Error('Native app mismatch');
      stage = 'native.errorAttach';
      const attached = await this.api.attachRuntimeSession(id,{},context);
      if (!this.current(generation)) return;
      if (!matchesNativeApp(attached, id, user?.id || '', org,this.descriptor) || attached.attachment?.['transport'] !== 'rfb-websocket' || attached.attachment?.['developmentFixture'] === true) throw new Error('Native stream unavailable');
      stage = 'native.errorTransport';
      const {default: Client} = await import('../../../vendor/novnc/core/rfb.js');
      if (!this.current(generation)) return;
      // noVNC 1.5.0 has no public release-all-pointer API. Keep the pinned adapter
      // local to this host; release before setting viewOnly (which suppresses key-up).
      class SessionClient extends Client implements NativeRfb {
        private sawPixels = false;
        private firstFrame = false;
        protected override _handleRect(): boolean {
          const pixels = this._FBU.encoding !== null && this._FBU.encoding >= 0 && this._FBU.width > 0 && this._FBU.height > 0;
          const done = super._handleRect();
          if (pixels && done) this.sawPixels = true;
          return done;
        }
        protected override _framebufferUpdate(): boolean {
          const done = super._framebufferUpdate();
          if (done && this.sawPixels && !this.firstFrame) {
            this.firstFrame = true;
            void this._display.flush().then(() => this.dispatchEvent(new Event("nelvi-frame-ready")));
          }
          return done;
        }
        handshakePhase(): string { return this._rfbInitState; }
        protected override _handleMouseButton(x: number, y: number, down: boolean, mask: number): void {
          this._mousePos = {x,y};
          super._handleMouseButton(x,y,down,mask);
        }
        releaseInput(): void {
          this._keyboard._allKeysUp();
          if (this._mouseMoveTimer !== null) clearTimeout(this._mouseMoveTimer);
          this._mouseMoveTimer = null;
          if (this._mouseButtonMask) this._sendMouse(this._mousePos.x || 0, this._mousePos.y || 0, 0);
          this._mouseButtonMask = 0;
        }
      }
      const client = new SessionClient(this.surface.nativeElement, url, {shared:false, wsProtocols:['binary'], nelviLossless:true});
      this.rfb = client;
      client.viewOnly = true;
      client.focusOnClick = false;
      client.scaleViewport = true;
      client.clipViewport = false;
      client.resizeSession = false; // exclusively through authenticated Core resize API
      client.addEventListener('connect', () => {
        if (!this.current(generation) || this.rfb !== client) return;
        this.clearConnectTimer();
        this.state.set("starting");
        this.scheduleStatus();
      });
      client.addEventListener("nelvi-frame-ready", () => {
        if (!this.current(generation) || this.rfb !== client) return;
        this.clearConnectTimer();
        this.detailKey.set('');
        this.state.set('ready');
        this.everReady = true;
        this.scheduleStatus();
        this.apps.patch(this.descriptor.id,{lifecycle:'active'});
        this.apps.patchInstance(this.descriptor.instanceId,{lifecycle:'active'});
        this.measure();
      });
      client.addEventListener('disconnect', () => { if (this.current(generation) && this.rfb === client) { this.awaitTransportObservation('native.errorTransport', false); } });
      for (const event of ['credentialsrequired','securityfailure','serververification']) client.addEventListener(event, () => { if (this.current(generation)) { this.drop(); this.detailKey.set('native.errorStreamSecurity'); if (!this.everReady) this.state.set("failed"); } });
      // Only a stalled graphical handshake, never total application startup.
      let phase = client.handshakePhase();
      let progressAt = performance.now();
      const watchHandshake = () => {
        if (!this.current(generation) || this.rfb !== client || this.state() === 'ready') return;
        const next = client.handshakePhase();
        if (next !== phase) { phase = next; progressAt = performance.now(); }
        if (performance.now() - progressAt >= 15000) { this.awaitTransportObservation('native.errorHandshake'); return; }
        this.connectTimer = setTimeout(watchHandshake, 1000);
      };
      this.connectTimer = setTimeout(watchHandshake, 1000);
    } catch (error) {
      if (this.current(generation) && error instanceof NelviProtocolError && error.code === "NATIVE_IMAGE_REFRESH_PENDING") {
        this.state.set("starting"); this.detailKey.set("native.phaseImage");
        this.connectTimer = setTimeout(() => { this.connectTimer = undefined; if (this.current(generation)) void this.connect(); }, 2000);
        return;
      }
      if (this.current(generation)) {
        if ((stage === "native.errorAttach" || stage === "native.errorTransport") && !(error instanceof NelviProtocolError && error.code === "PERMISSION_DENIED")) { this.awaitTransportObservation(stage); return; }
        this.drop();
        this.detailKey.set(error instanceof NelviProtocolError && error.code === "NATIVE_IMAGE_REFRESH_FAILED" ? "native.errorImageRefresh" : error instanceof NelviProtocolError && error.code === 'PERMISSION_DENIED' ? 'native.errorAuthorization' : error instanceof NelviProtocolError && error.code === 'RUNTIME_UNAVAILABLE' && stage === 'native.errorLaunch' ? 'native.errorRuntimeUnavailable' : stage);
        if (!this.everReady) this.state.set("failed");
      }
    } finally { if (this.current(generation)) this.connecting = false; }
  }

  private awaitTransportObservation(detail: string, disconnect = true): void {
    this.drop(disconnect);
    this.state.set("starting");
    this.detailKey.set(detail);
    this.scheduleStatus();
  }

  private async refreshSessionState(allowReconnect = true): Promise<void> {
    if(this.disposed || !this.runtime.authenticated() || !this.descriptor) return;
    const id=this.apps.windows().find(w=>w.id===this.descriptor.id)?.nativeSession?.sessionId;
    if(!id) return;
    if(this.statusChecking){this.statusPending=true;return;}
    this.statusChecking=true;
    const generation=this.generation;
    try {
      const session=await this.api.runtimeSession(id,nativeWindowContext(this.descriptor));
      if(!this.current(generation)||!matchesNativeAppIdentity(session,id,this.runtime.user()?.id||"",this.runtime.organization()?.id||this.runtime.user()?.organizationId||"",this.descriptor))return;
      const presentation = nativeSessionPresentation(session);
      if (!presentation && session.state === 'running') {
        if(allowReconnect && !this.rfb && !this.connecting && this.visible() && ['starting','recovering','disconnected','suspended'].includes(this.state())) void this.connect();
      } else if (presentation && (!this.connecting || ['terminated','failed','stopping'].includes(presentation.state))) {
        if (this.rfb || this.connecting) this.drop();
        this.state.set(presentation.state);
        this.detailKey.set(presentation.detailKey);
      }
    } catch { if(this.current(generation)) { if (!this.waitingForStartup()) this.drop(); this.detailKey.set('native.statusUnavailable'); } }
    finally{this.statusChecking=false;if(this.statusPending){this.statusPending=false;void this.refreshSessionState();}else this.scheduleStatus();}
  }

  private waitingForStartup(): boolean { return ['starting','recovering','stopping'].includes(this.state()); }
  private scheduleStatus(): void {
    if (this.statusTimer) clearTimeout(this.statusTimer);
    this.statusTimer = undefined;
    if (!this.disposed && this.waitingForStartup() && this.runtime.authenticated()) this.statusTimer = setTimeout(() => { this.statusTimer = undefined; void this.refreshSessionState(); }, 2000);
  }

  private current(generation: number): boolean { return !this.disposed && generation === this.generation; }
  private visible(): boolean {
    return !document.hidden && this.manager.windows().some(w => w.id === this.descriptor.id && !w.minimized);
  }
  private measure(): void {
    if (this.disposed || !this.surface || !this.visible() || this.state() !== 'ready' || this.resizeFailed()) return;
    const el = this.surface.nativeElement;
    const rect = el.getBoundingClientRect();
    const next = nativeDisplaySize(rect.width, rect.height, window.devicePixelRatio || 1);
    if (!next) return;
    if (sameNativeDisplaySize(next, this.desired)) {
      if (!this.timer && !this.resizing && !sameNativeDisplaySize(next, this.applied)) this.scheduleResize();
      return;
    }
    this.desired = next;
    this.scheduleResize();
  }
  private scheduleResize(): void {
    if (this.timer) clearTimeout(this.timer);
    this.timer = setTimeout(() => { this.timer = undefined; void this.flushResize(); }, 100);
  }
  private async flushResize(): Promise<void> {
    const size = this.desired;
    const id = this.apps.windows().find(w=>w.id===this.descriptor.id)?.nativeSession?.sessionId;
    if (this.disposed || this.resizing || !id || !size || sameNativeDisplaySize(size, this.applied) || !this.visible() || this.state() !== 'ready' || this.resizeFailed()) return;
    const generation = this.generation;
    this.resizing = true;
    try {
      const result = await this.api.resizeRuntimeSession(id,size.width,size.height,nativeWindowContext(this.descriptor));
      if (!this.current(generation)) return;
      const user = this.runtime.user();
      if (!matchesNativeApp(result,id,user?.id || '',this.runtime.organization()?.id || user?.organizationId || '',this.descriptor)) throw new Error('Native resize rejected');
      this.applied = size;
    } catch {
      if (this.current(generation)) { this.resizeFailed.set(true); this.setInput(false); }
    } finally {
      this.resizing = false;
      if (!this.disposed && this.state() === 'ready' && !this.resizeFailed() && !sameNativeDisplaySize(this.desired,this.applied)) this.scheduleResize();
    }
  }
  private async reportStartupFailure(): Promise<void> {
    if (this.disposed || this.failureDialogOpen || this.failureReported || !this.descriptor || !this.runtime.authenticated()) return;
    this.failureDialogOpen = true;
    this.failureReported = true;
    const retry = await this.dialogs.message(
      `${this.descriptor.app.name}: ${this.locale.t("native.failed")}`,
      this.locale.t(this.detailKey() || "native.errorProcess"),
      this.locale.t("native.retry"), this.locale.t("common.close"), "danger");
    this.failureDialogOpen = false;
    if (this.disposed || !this.apps.windows().some(w => w.id === this.descriptor.id)) return;
    if (retry) { await this.retry(); } else { await this.apps.requestClose(this.descriptor.id); }
  }
  async retry(): Promise<void> {
    if (this.resizeFailed()) { this.resizeFailed.set(false); this.desired = null; this.measure(); return; }
    if (this.restarting) return;
    this.failureReported = false;
    if (this.state() === 'failed' || this.state() === 'terminated') {
      this.restarting = true;
      try { if (!await this.apps.restartNativeSession(this.descriptor) || this.disposed) { if (!this.disposed) { this.detailKey.set("native.terminateFailed"); void this.reportStartupFailure(); } return; } }
      finally { this.restarting = false; }
    }
    void this.connect(this.state() === "suspended");
  }
  private setInput(enable: boolean): void {
    if (!this.rfb || enable === this.inputEnabled) return;
    this.rfb.releaseInput();
    if (!enable) this.rfb.blur();
    this.rfb.viewOnly = !enable;
    this.inputEnabled = enable;
  }
  focusSurface(): void {
    if (this.disposed || this.state() !== 'ready' || this.resizeFailed() || !this.visible()) return;
    this.manager.focus(this.descriptor.id);
    const active = this.manager.windows().some(w => w.id === this.descriptor.id && w.active && !w.minimized);
    this.setInput(active && this.runtime.authenticated() && document.hasFocus());
    if (this.inputEnabled) this.rfb?.focus({preventScroll:true});
  }
  onSurfaceBlur(event: FocusEvent): void {
    if (!(event.relatedTarget instanceof Node) || !this.surface.nativeElement.contains(event.relatedTarget)) this.setInput(false);
  }
  @HostListener('window:blur') onBlur(): void { this.setInput(false); }
  @HostListener('window:focus') onFocus(): void { this.setInput(this.state() === 'ready' && !this.resizeFailed() && this.visible() && this.runtime.authenticated() && this.manager.windows().some(w=>w.id===this.descriptor.id && w.active)); }
  @HostListener('document:visibilitychange') onVisibility(): void { if (document.hidden) this.setInput(false); else { this.onFocus(); this.desired = null; this.measure(); void this.refreshSessionState(); } }
  private clearConnectTimer(): void { if (this.connectTimer) clearTimeout(this.connectTimer); this.connectTimer = undefined; }
  private drop(disconnect = true): void {
    ++this.generation;
    this.connecting = false;
    this.clearConnectTimer();
    if (this.statusTimer) clearTimeout(this.statusTimer);
    this.statusTimer = undefined;
    if (this.timer) clearTimeout(this.timer);
    this.timer = undefined;
    this.setInput(false);
    const client = this.rfb;
    this.rfb = undefined;
    if (disconnect) client?.disconnect();
    this.desired = this.applied = null;
    this.resizeFailed.set(false);
    this.state.set('disconnected');
  }
  ngOnDestroy(): void {
    this.disposed = true;
    this.stopConnection();
    this.stopSessionEvents();
    this.observer?.disconnect();
    this.stopPixelRatio?.();
    this.drop();
    // Session termination belongs to the explicit AppRuntime close/terminate path,
    // not a renderer unmount (e.g. browser reload or temporary presentation change).
  }
}
