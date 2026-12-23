import { Component, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { NelviWorkspaceModeService } from '../workspace/nelvi-workspace-mode.service';
import { NelviLauncherService } from './nelvi-launcher.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviRegisteredApp } from '../../core/nelvi.models';
import { NelviCommandOverlayService } from '../../ui/commands/nelvi-command-overlay.service';
import { NelviShellStateService } from '../nelvi-shell-state.service';

/** Presentation only. The desktop/window manager continues to own app sessions. */
@Component({
  selector: 'nelvi-launcher-presentation',
  standalone: true,
  imports: [NelviIconComponent],
  templateUrl: './nelvi-launcher-presentation.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styles: [':host{display:contents}']
})
export class NelviLauncherPresentationComponent {
  constructor(
    readonly appRuntime: NelviAppRuntimeService,
    readonly manager: NelviWindowManagerService,
    readonly modes: NelviWorkspaceModeService,
    readonly launcher: NelviLauncherService,
    readonly locale: NelviLocaleService,
    readonly shell: NelviShellStateService,
    private readonly commands: NelviCommandOverlayService
  ) {}

  launchApp(app: NelviRegisteredApp): void {
    if (!this.modes.launcher()) return;
    this.launcher.markUsed(app.id);
    this.modes.mobileHome.set(false);
    this.modes.mobileSwitcher.set(false);
    const existing = this.appRuntime.windows().find(window => window.app.id === app.id);
    if (existing) this.modes.activateWindow(existing.id);
    else this.appRuntime.open(app);
  }

  openMobileSearch(): void {
    if (this.modes.launcher()) this.commands.openPalette(this.manager.activeWindowId() || undefined);
  }

  closeMobileWindow(id: string): void {
    if (!this.modes.launcher()) return;
    if (this.appRuntime.windows().some(window => window.id === id)) void this.appRuntime.requestClose(id);
  }
}
