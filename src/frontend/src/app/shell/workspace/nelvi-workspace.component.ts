import { AfterViewInit, Component, effect, ElementRef, HostListener, OnDestroy, signal, ViewChild, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviAppWindowComponent } from '../../apps/runtime/nelvi-app-window.component';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviThemeService } from '../../core/nelvi-theme.service';
import { NelviWorkspaceModeService } from './nelvi-workspace-mode.service';
import { NelviLauncherPresentationComponent } from '../launcher/nelvi-launcher-presentation.component';
import { NelviDashboardCanvasComponent } from './nelvi-dashboard-canvas.component';
import { assignedSingleAppWindowIds } from './nelvi-workspace-mode-policy';

@Component({
  selector: 'nelvi-workspace',
  standalone: true,
  imports: [NelviAppWindowComponent, NelviIconComponent, NelviDashboardCanvasComponent, NelviLauncherPresentationComponent],
  templateUrl: './nelvi-workspace.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styles: [':host{display:contents}']
})
export class NelviWorkspaceComponent implements AfterViewInit, OnDestroy {
  readonly wallpaperInfoOpen=signal(false);
  readonly appsPrepared=signal(false);
  @ViewChild('desktop', { static: true }) desktop!: ElementRef<HTMLElement>;
  constructor(readonly appRuntime: NelviAppRuntimeService, readonly manager: NelviWindowManagerService, readonly locale:NelviLocaleService, readonly theme:NelviThemeService, readonly modes:NelviWorkspaceModeService) {
    effect(() => {
      const mode = this.modes.mode();
      const assigned = this.modes.singleAppId();
      const available = this.appRuntime.windows();
      // The host never remounts during a presentation switch. Single App View
      // instead restricts the manager to windows belonging to its assigned app.
      this.manager.setPresentationAllowedWindows(mode === 'single'
        ? assignedSingleAppWindowIds(available, assigned)
        : null);
      this.appRuntime.apps(); this.manager.windows(); this.appsPrepared();
      this.ensureAssignedApp();
    });
  }
  ngAfterViewInit(): void { this.manager.attachDesktop(this.desktop.nativeElement); void this.prepareApps(); }
  /** Keep the existing app host mounted, but only the foreground Launcher app
   * may own a navigation drawer and document-level keyboard focus trap. */
  launcherWindowActive(id: string): boolean {
    return this.modes.launcher() && this.manager.windows().some(item => item.id === id && item.active && !item.minimized);
  }
  singleAppAvailable(): boolean { return this.appRuntime.apps().some(app => app.id === this.modes.singleAppId()); }
  private ensureAssignedApp(): void {
    if (this.modes.mode() !== 'single' || !this.modes.policyReady() || !this.appsPrepared()) return;
    const id = this.modes.singleAppId();
    const app = this.appRuntime.apps().find(item => item.id === id);
    if (!app) return; // never substitute an app if the user lacks the assignment
    const existing = this.appRuntime.windows().filter(item => item.app.id === id);
    if (!existing.length) {
      // Prevent duplicate launches while the initial app is still starting.
      if (!this.appRuntime.instances().some(item => item.app.id === id)) this.appRuntime.open(app);
      return;
    }
    const active = this.manager.windows().find(item => item.active);
    if (!active || !existing.some(item => item.id === active.id)) this.manager.focus(existing[0].id);
  }
  private async prepareApps():Promise<void>{ await this.appRuntime.refresh(); await this.appRuntime.restoreRecoveredWorkspace(); this.appsPrepared.set(true); }
  ngOnDestroy(): void { this.manager.closeAll(false); this.appRuntime.reset(); }
  @HostListener('window:resize') resize(): void { this.manager.syncLayouts(); }
  toggleWallpaperInfo(event:Event):void{event.stopPropagation();this.wallpaperInfoOpen.update(value=>!value);}
  @HostListener('document:click') closeWallpaperInfo():void{this.wallpaperInfoOpen.set(false);}
}
