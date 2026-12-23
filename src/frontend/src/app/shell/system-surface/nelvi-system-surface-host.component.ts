import { AfterViewInit, Component, effect, ElementRef, HostListener, Input, OnDestroy, ViewChild, ChangeDetectionStrategy } from '@angular/core';
import { DomSanitizer, SafeResourceUrl } from '@angular/platform-browser';
import { NelviWebSocketService } from '../../core/nelvi-websocket.service';
import { NelviAppRuntimeService, NelviAppUnsavedChangesHandle, NelviAppWindowDescriptor } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { NelviDialogService } from '../dialog/nelvi-dialog.service';

interface SurfaceGrant {
  surfaceSessionId: string;
  surfaceId: string;
  serviceId: string;
  appId: string;
  windowId: string;
  instanceId: string;
  expiresAt: string;
  transportReady: boolean;
  surfaceOrigin?: string;
  bootstrapPath?: string;
  bootstrapTicket?: string;
}

/** The sole privileged iframe host. Never supply untrusted app URLs to this component. */
@Component({
  selector: 'nelvi-system-surface-host', standalone: true,
  templateUrl: './nelvi-system-surface-host.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrls: ['./nelvi-system-surface-host.component.scss']
})
export class NelviSystemSurfaceHostComponent implements AfterViewInit, OnDestroy {
  @Input({ required: true }) descriptor!: NelviAppWindowDescriptor;
  @ViewChild('bootstrapForm') bootstrapForm?: ElementRef<HTMLFormElement>;
  @ViewChild('surfaceFrame') surfaceFrame?: ElementRef<{contentWindow:Window|null}>;
  readonly trustedSurfaceUrl: SafeResourceUrl;
  state: 'loading' | 'ready' | 'unavailable' | 'expired' | 'denied' | 'stopped' = 'loading';
  frameName = '';
  bootstrapAction = '';
  sessionId = '';
  bootstrapTicket = '';
  private interval: number | null = null;
  private disposed = false;
  private generation = 0;
  private readonly disconnect: () => void;
  private loadStarted = false;
  private failureDisplayed = false;
  private readonly nonce = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('');
  private surfaceOrigin = '';
  private dirtyHandle: NelviAppUnsavedChangesHandle | null = null;
  private resizeObserver: ResizeObserver | null = null;

  constructor(private readonly ws: NelviWebSocketService, sanitizer: DomSanitizer, private readonly dialogs: NelviDialogService, private readonly apps: NelviAppRuntimeService, private readonly manager: NelviWindowManagerService, private readonly host: ElementRef<HTMLElement>) {
    // The frame begins empty. A one-time, Core-issued POST boots the isolated
    // origin without putting credentials in the URL or state an app can see.
    this.trustedSurfaceUrl = sanitizer.bypassSecurityTrustResourceUrl('about:blank');
    effect(() => {
      const active = this.manager.windows().some(item => item.id === this.descriptor?.id && item.active && !item.minimized);
      if (this.sessionId) this.postToSurface(active ? 'focus' : 'blur');
    });
    this.disconnect = ws.onConnection(state => {
      if (state !== 'connected' && this.sessionId) void this.fail('expired', new Error('Verbindung zum Nelvi Core wurde unterbrochen.'));
    });
  }

  ngAfterViewInit(): void {
    if (typeof ResizeObserver !== 'undefined') {
      this.resizeObserver = new ResizeObserver(() => {
        const element=this.host.nativeElement;
        this.postToSurface('resize', {width:element.clientWidth,height:element.clientHeight});
      });
      this.resizeObserver.observe(this.host.nativeElement);
    }
    void this.open();
  }

  private valid(grant: SurfaceGrant): boolean {
    const request = this.descriptor.systemSurface;
    if (!request || !grant.transportReady || !grant.bootstrapTicket ||
        grant.serviceId !== request.serviceId || grant.surfaceId !== request.surfaceId ||
        grant.appId !== this.descriptor.app.id || grant.windowId !== this.descriptor.id ||
        grant.instanceId !== request.serviceInstanceId ||
        !/^[a-f0-9]{64}$/.test(grant.surfaceSessionId) || !/^[a-f0-9]{64}$/.test(grant.bootstrapTicket)) return false;
    try {
      const origin = new URL(grant.surfaceOrigin || '');
      const path = grant.bootstrapPath || '';
      return origin.protocol === 'https:' && origin.origin === grant.surfaceOrigin &&
        origin.host !== location.host && !origin.username && !origin.password &&
        path === '/_nelvi/system-ui/bootstrap';
    } catch { return false; }
  }

  async open(): Promise<void> {
    const request = this.descriptor.systemSurface;
    if (!request || this.disposed) return;
    if (location.protocol === 'http:') { await this.fail('denied', new Error('System surfaces require HTTPS.')); return; }
    const token = ++this.generation;
    this.state = 'loading';
    this.sessionId = '';
    this.loadStarted = false;
    try {
      // The caller AppID is attached by the trusted AppWindow, not accepted
      // from the app. Core verifies it against the pinned distribution.
      const grant = await this.ws.request<SurfaceGrant>('system.surfaces.open', {
        appId: this.descriptor.app.id, serviceId: request.serviceId,
        surfaceId: request.surfaceId, instanceId: request.serviceInstanceId,
        windowId: this.descriptor.id
      });
      if (this.disposed || token !== this.generation) return;
      if (!this.valid(grant)) throw new Error('Systemoberfläche ist nicht für dieses Fenster freigegeben oder der Gateway ist nicht konfiguriert.');
      this.sessionId = grant.surfaceSessionId;
      this.bootstrapTicket = grant.bootstrapTicket!;
      this.surfaceOrigin = grant.surfaceOrigin!;
      this.bootstrapAction = grant.surfaceOrigin! + grant.bootstrapPath!;
      this.frameName = 'nelvi-surface-' + this.descriptor.id.replace(/[^a-zA-Z0-9_-]/g, '-');
      // Render the form and frame first. Iframe is declared once in the trusted host template.
      window.setTimeout(() => {
        if (this.disposed || token !== this.generation || !this.sessionId) return;
        this.loadStarted = true;
        const form=this.bootstrapForm?.nativeElement;
        if (!form) { void this.fail('expired', new Error('Surface bootstrap failed')); return; }
        form.submit();
        // The one-use secret must not remain in the live Workspace DOM.
        const secret=form.querySelector<HTMLInputElement>('input[name=bootstrapTicket]');
        if (secret) secret.value='';
        this.bootstrapTicket='';
      }, 0);
      this.interval = window.setInterval(() => void this.renew(token), 45_000);
    } catch (error) {
      if (!this.disposed && token === this.generation) await this.fail('denied', error);
    }
  }

  onFrameLoad(): void {
    if (this.loadStarted && this.state === 'loading') {
      // Non-cooperating UIs can be shown after a navigation, but only services
      // speaking the host protocol can report document-dirty / close-request.
      this.state = 'ready';
      this.postToSurface('hello');
    }
  }

  private postToSurface(type:string, payload:Record<string,unknown>={}):void {
    if (!this.surfaceOrigin || !this.sessionId) return;
    this.surfaceFrame?.nativeElement.contentWindow?.postMessage({
      protocol:'nelvi.system-surface/v1', type, windowId:this.descriptor.id, nonce:this.nonce, ...payload
    },this.surfaceOrigin);
  }

  @HostListener('window:message', ['$event'])
  onSurfaceMessage(event:MessageEvent):void {
    if (!this.sessionId || event.origin!==this.surfaceOrigin ||
        event.source!==this.surfaceFrame?.nativeElement.contentWindow ||
        !event.data || typeof event.data!=='object') return;
    const msg=event.data as Record<string,unknown>;
    if(msg['protocol']!=='nelvi.system-surface/v1' || msg['nonce']!==this.nonce || msg['windowId']!==this.descriptor.id) return;
    switch(msg['type']) {
      case 'ready': this.state='ready'; break;
      case 'document-dirty':
        if(typeof msg['dirty']!=='boolean')return;
        if(!this.dirtyHandle) {
          try { this.dirtyHandle=this.apps.registerUnsavedChangesContext(this.descriptor.instanceId,{key:`surface-${this.descriptor.id}`,windowId:this.descriptor.id,label:this.descriptor.title}); }
          catch {return;}
        }
        if(msg['dirty'])this.dirtyHandle.markDirty(); else this.dirtyHandle.markClean();
        break;
      case 'close-request': void this.apps.requestClose(this.descriptor.id); break;
    }
  }

  private async renew(token: number): Promise<void> {
    if (this.disposed || token !== this.generation || !this.sessionId) return;
    try {
      const grant = await this.ws.request<SurfaceGrant>('system.surfaces.renew', { surfaceSessionId: this.sessionId, windowId: this.descriptor.id });
      if (this.disposed || token !== this.generation) return;
      if (!grant.transportReady || grant.appId !== this.descriptor.app.id || grant.windowId !== this.descriptor.id) throw new Error('Surface authorization revoked');
      this.sessionId = grant.surfaceSessionId;
    } catch (error) { await this.fail('expired', error); }
  }

  private invalidate(state: 'expired' | 'stopped'): void {
    this.generation++;
    this.state = state;
    this.sessionId = '';
    this.bootstrapTicket = '';
    this.bootstrapAction = '';
    this.surfaceOrigin = '';
    if (this.interval !== null) window.clearInterval(this.interval);
    this.interval = null;
  }

  private async fail(state: 'expired' | 'denied', error: unknown): Promise<void> {
    this.invalidate(state === 'expired' ? 'expired' : 'stopped');
    this.state = state;
    if (this.failureDisplayed || this.disposed) return;
    this.failureDisplayed = true;
    const retry = await this.dialogs.message('Systemdienst-Oberfläche nicht verfügbar',
      error instanceof Error ? error.message : 'Die Surface-Sitzung wurde abgelehnt.', 'Erneut versuchen', 'Schließen');
    this.failureDisplayed = false;
    if (this.disposed) return;
    if (retry) void this.open();
    else this.apps.close(this.descriptor.id);
  }

  ngOnDestroy(): void {
    this.disposed = true;
    const id = this.sessionId;
    this.invalidate('stopped');
    this.disconnect();
    this.resizeObserver?.disconnect();
    this.dirtyHandle?.unregister();
    if (id && this.ws.state()==='connected') void this.ws.request('system.surfaces.close', { surfaceSessionId: id, windowId: this.descriptor.id }).catch(() => undefined);
  }
}
