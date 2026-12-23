import { NgComponentOutlet } from '@angular/common';
import { workspaceReleaseTool } from './workspace-release-tools';
import { AfterViewInit, Component, HostListener, OnDestroy, ViewEncapsulation, ChangeDetectionStrategy } from '@angular/core';
import { NelviRuntimeService } from './core/nelvi-runtime.service';
import { NelviPwaUpdateService } from './core/nelvi-pwa-update.service';
import { NelviUpdateOrchestratorService } from './core/nelvi-update-orchestrator.service';
import { NelviShellStateService } from './shell/nelvi-shell-state.service';
import { NelviCommandService } from './ui/commands/nelvi-command.service';
import { NelviCommandOverlayComponent } from './ui/commands/nelvi-command-overlay.component';
import { NelviCommandOverlayService } from './ui/commands/nelvi-command-overlay.service';
import { NelviWindowManagerService } from './shell/window-manager/nelvi-window-manager.service';
import { NelviBootScreenComponent } from './shell/boot/nelvi-boot-screen.component';
import { NelviStartMenuComponent } from './shell/start-menu/nelvi-start-menu.component';
import { NelviDialogComponent } from './shell/dialog/nelvi-dialog.component';
import { NelviDialogService } from './shell/dialog/nelvi-dialog.service';
import { NelviTopbarComponent } from './shell/topbar/nelvi-topbar.component';
import { NelviWorkspaceComponent } from './shell/workspace/nelvi-workspace.component';
import { NelviWorkspaceModeService } from './shell/workspace/nelvi-workspace-mode.service';
import { NelviSingleAppChromeComponent } from './shell/workspace/nelvi-single-app-chrome.component';
import { NelviTabsChromeComponent } from './shell/workspace/nelvi-tabs-chrome.component';
import { NelviSidebarChromeComponent } from './shell/workspace/nelvi-sidebar-chrome.component';
import { NelviDashboardChromeComponent } from './shell/workspace/nelvi-dashboard-chrome.component';

@Component({
  selector: 'app-root',
  standalone: true,
  imports: [NgComponentOutlet,NelviBootScreenComponent, NelviStartMenuComponent, NelviTopbarComponent, NelviSingleAppChromeComponent, NelviTabsChromeComponent, NelviSidebarChromeComponent, NelviDashboardChromeComponent, NelviWorkspaceComponent, NelviCommandOverlayComponent, NelviDialogComponent],
  templateUrl: './app.component.html',
  styleUrls: [
    './app.component.scss',
    './app.wallpaper-window-overlays.scss',
    './app.workspace-modes.scss',
    './app.mobile-launcher.scss',
    './shell/workspace/nelvi-single-app-surface.scss',
    './shell/workspace/nelvi-tabs-surface.scss',
    './shell/workspace/nelvi-sidebar-surface.scss',
    './shell/workspace/nelvi-dashboard-surface.scss'
  ],
  changeDetection: ChangeDetectionStrategy.Eager,
  encapsulation: ViewEncapsulation.None
})
export class AppComponent implements AfterViewInit, OnDestroy {
  readonly workspaceReleaseTool = workspaceReleaseTool;
  constructor(readonly runtime: NelviRuntimeService, readonly shell: NelviShellStateService, private readonly commands: NelviCommandService, readonly commandOverlay: NelviCommandOverlayService, private readonly windows: NelviWindowManagerService, private readonly dialogs: NelviDialogService, readonly updates: NelviPwaUpdateService, private readonly updateOrchestrator: NelviUpdateOrchestratorService, readonly workspaceModes: NelviWorkspaceModeService) {}
  ngAfterViewInit(): void { void this.startWorkspace(); }

  private async startWorkspace(): Promise<void> {
    this.updates.start();
    try {
      // No window, app runtime, or desktop is initialized before this gate.
      if (!await this.updateOrchestrator.ensureLatestBeforeDesktop()) return;
      await this.runtime.start();
      this.updateOrchestrator.startDeployedVersionMonitor();
    } catch (error) {
      this.runtime.error.set(error instanceof Error ? error.message : String(error));
      this.runtime.ready.set(true);
    }
  }
  ngOnDestroy(): void { this.updateOrchestrator.stopDeployedVersionMonitor(); this.updates.stop(); this.runtime.stop(); }

  @HostListener('window:resize') viewportChange(): void { this.workspaceModes.refreshViewport(); }
  @HostListener('document:pointerdown', ['$event']) pointerDown(event: PointerEvent): void { this.workspaceModes.handlePointerDown(event); }

  @HostListener('document:click', ['$event'])
  outside(event: MouseEvent): void {
    const target = event.target as Element | null;
    if (!target || !this.shell.startMenuOpen()) return;
    if (!target.closest('.start-menu') && !target.closest('.start-launcher')) this.shell.closeStartMenu();
  }
  @HostListener('document:keydown.escape') escape(): void { this.shell.closeStartMenu(); this.workspaceModes.mobileSwitcher.set(false); }
  @HostListener('document:keydown', ['$event']) keyboard(event: KeyboardEvent): void {
    if(this.dialogs.current())return;
    if(this.workspaceModes.mode()==='single')return;
    const active=this.windows.activeWindowId()||undefined;
    if(this.commandOverlay.handleGlobalShortcut(event,active))return;
    void this.commands.executeShortcut(active,event);
  }
}
