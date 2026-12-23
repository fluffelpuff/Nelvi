import { Component, ElementRef, HostBinding, Input, OnChanges, OnDestroy, SimpleChanges, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService, NelviAppWindowDescriptor } from './nelvi-app-runtime.service';
import { NelviNexaAppComponent } from '../nexa/nelvi-nexa-app.component';
import { NelviWindowShellComponent } from '../../shell/window-shell/nelvi-window-shell.component';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviWindowManagerService } from '../../shell/window-manager/nelvi-window-manager.service';
import { NelviDialogService } from '../../shell/dialog/nelvi-dialog.service';
import { NelviSystemSurfaceHostComponent } from '../../shell/system-surface/nelvi-system-surface-host.component';
import { NelviNativeAppHostComponent } from './nelvi-native-app-host.component';

@Component({
  selector: 'nelvi-app-window',
  standalone: true,
  imports: [NelviWindowShellComponent, NelviNexaAppComponent, NelviSystemSurfaceHostComponent, NelviNativeAppHostComponent],
  template: `
    @if (!failed) {
      <nelvi-window-shell
        [windowId]="descriptor.id"
        [title]="descriptor.title"
        [subtitle]="descriptor.app.name"
        [icon]="descriptor.icon"
        [preferredWidth]="descriptor.window.width||960"
        [preferredHeight]="descriptor.window.height||700"
        [minWidth]="descriptor.window.minWidth||280"
        [minHeight]="descriptor.window.minHeight||280"
        [resizable]="descriptor.window.resizable!==false"
        [allowMaximize]="descriptor.window.allowMaximize!==false"
        [controls]="descriptor.window.controls||'standard'"
        [resizeWidth]="descriptor.window.resizeWidth!==false"
        [resizeHeight]="descriptor.window.resizeHeight!==false"
        [fixed]="descriptor.window.fixed===true"
        (close)="requestClose()">
        <div class="app-frame-wrap">
          @if (descriptor.systemSurface) {
            <nelvi-system-surface-host [descriptor]="descriptor"></nelvi-system-surface-host>
          } @else if (descriptor.app.type === 'native-linux') {
            <nelvi-native-app-host [descriptor]="descriptor"></nelvi-native-app-host>
          } @else {
            <!-- The Nexa VM is loaded only when a window really runs a program. -->
            @defer (on immediate) {
              <nelvi-nexa-app [descriptor]="descriptor" [launcherPresentation]="launcherPresentation" [launcherActive]="launcherActive" (loadFailed)="handleLoadFailure($event)"></nelvi-nexa-app>
            }
          }
        </div>
      </nelvi-window-shell>
    }
  `,
  changeDetection: ChangeDetectionStrategy.Eager,
  styles: [`
    :host{position:absolute;display:block;min-width:0;min-height:0;overflow:hidden}
    :host.is-app-starting{opacity:0;pointer-events:none}
    .app-frame-wrap{position:relative;display:flex;flex:1 1 auto;width:100%;height:100%;min-width:0;min-height:0;overflow:hidden}
    .app-frame-wrap>nelvi-nexa-app,.app-frame-wrap>nelvi-system-surface-host,.app-frame-wrap>nelvi-native-app-host{flex:1 1 auto;min-width:0;min-height:0}
  `]
})
export class NelviAppWindowComponent implements OnChanges, OnDestroy {
  @Input({ required: true }) descriptor!: NelviAppWindowDescriptor;
  @Input() launcherPresentation = false;
  /** A hidden launcher window must not retain an active navigation drawer/focus trap. */
  @Input() launcherActive = false;
  @HostBinding('class.app-window') readonly windowClass = true;
  @HostBinding('style.display') get displayStyle(): string | null { return this.failed ? 'none' : null; }
  @HostBinding('class.is-app-starting') get startingClass(): boolean { return this.descriptor?.lifecycle === 'created' || this.descriptor?.lifecycle === 'starting'; }
  @HostBinding('class.is-app-ready') get readyClass(): boolean { return this.descriptor?.lifecycle === 'active'; }
  private revealFrame = 0;
  private revealObserver?: MutationObserver;
  private destroyed = false;
  failed = false;
  private failureDialogOpen = false;
  constructor(readonly apps: NelviAppRuntimeService, readonly locale: NelviLocaleService, private readonly windowManager: NelviWindowManagerService, private readonly dialogs: NelviDialogService, private readonly element: ElementRef<HTMLElement>) {}
  ngOnChanges(changes: SimpleChanges): void {
    if (!changes['descriptor'] || this.destroyed || this.descriptor?.lifecycle !== 'active' || changes['descriptor'].previousValue?.lifecycle === 'active') return;
    // The first render of a program has substantially more work than restoring a
    // minimized, already-rasterized window. Let Angular commit the app tree and
    // allow the browser to paint it before starting the shared restore motion.
    // Two unconditional rAFs were insufficient on complex pages: DOM/layout
    // work could still arrive on the animation's first frames.
    this.prepareFirstReveal();
  }
  private prepareFirstReveal(): void {
    this.cancelPendingReveal();
    const host = this.element.nativeElement;
    const windowId = this.descriptor.id;
    const startedAt = performance.now();
    let stableFrames = 0;
    let changed = true;
    // Observe the existing window content, not the desktop or window manager.
    // Do not wait indefinitely for apps that continuously stream live updates.
    if (typeof MutationObserver !== 'undefined') {
      this.revealObserver = new MutationObserver(() => { changed = true; stableFrames = 0; });
      this.revealObserver.observe(host, { childList: true, characterData: true, attributes: true, subtree: true });
    }
    const frame = () => {
      this.revealFrame = 0;
      if (this.destroyed || this.failed || this.descriptor.id !== windowId || this.descriptor.lifecycle !== 'active') {
        this.cancelPendingReveal();
        return;
      }
      // The program must actually have drawn its window. Trusted system surfaces use their existing host.
      const content = this.descriptor.systemSurface
        ? host.querySelector('nelvi-system-surface-host')
        : this.descriptor.app.type === 'native-linux' ? host.querySelector('nelvi-native-app-host') : host.querySelector('.nx-root');
      const laidOut = !!content && host.isConnected && host.clientWidth > 0 && host.clientHeight > 0;
      stableFrames = laidOut && !changed ? stableFrames + 1 : 0;
      changed = false;
      // Prefer three quiet, painted frames; bounded to avoid preventing the
      // launch of apps whose content is legitimately updated continuously.
      if (stableFrames >= 3 || (laidOut && performance.now() - startedAt >= 320) || (host.isConnected && performance.now() - startedAt >= 900)) {
        this.cancelPendingReveal();
        this.windowManager.openWhenReady(windowId, true);
        return;
      }
      this.revealFrame = requestAnimationFrame(frame);
    };
    this.revealFrame = requestAnimationFrame(frame);
  }

  private cancelPendingReveal(): void {
    if (this.revealFrame) cancelAnimationFrame(this.revealFrame);
    this.revealFrame = 0;
    this.revealObserver?.disconnect();
    this.revealObserver = undefined;
  }

  ngOnDestroy(): void {
    this.destroyed = true;
    this.cancelPendingReveal();
  }
  async handleLoadFailure(message: string): Promise<void> {
    if (this.destroyed || this.failed || this.failureDialogOpen) return;
    this.failed = true;
    this.failureDialogOpen = true;
    const retry = await this.dialogs.message(
      `${this.descriptor.app.name}: ${this.locale.t('nexa.loadFailed')}`,
      message || this.locale.t('nexa.loadFailedDescription'),
      this.locale.t('nexa.retry'),
      this.locale.t('common.close'),
      'danger'
    );
    this.failureDialogOpen = false;
    if (this.destroyed || !this.apps.windows().some(window => window.id === this.descriptor.id)) return;
    if (retry) {
      this.apps.patch(this.descriptor.id, { lifecycle: 'starting' });
      this.apps.patchInstance(this.descriptor.instanceId, { lifecycle: 'starting' });
      this.failed = false;
      return;
    }
    this.apps.close(this.descriptor.id);
  }

  requestClose(): void { void this.apps.requestClose(this.descriptor.id); }
}
