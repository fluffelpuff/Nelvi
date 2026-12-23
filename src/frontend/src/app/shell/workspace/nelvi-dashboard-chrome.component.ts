import { Component, computed, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviThemeService } from '../../core/nelvi-theme.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { NelviWorkspaceModeService } from './nelvi-workspace-mode.service';

@Component({
  selector: 'nelvi-dashboard-chrome', standalone: true, imports: [NelviIconComponent],
  template: `
    <header class="nelvi-dashboard-topbar">
      <button type="button" class="nelvi-dashboard-brand" (click)="modes.showDashboard()" [attr.aria-label]="locale.t('workspace.dashboard.home')">
        <nelvi-icon name="start"></nelvi-icon><strong>{{runtime.branding().productName}}</strong>
      </button>
      <span class="nelvi-dashboard-section">{{modes.showDashboardHome() ? locale.t('workspace.dashboard.title') : activeTitle()}}</span>
      @if (!modes.showDashboardHome()) { <button type="button" class="nelvi-dashboard-home-button" (click)="modes.showDashboard()"><nelvi-icon name="home"></nelvi-icon>{{locale.t('workspace.dashboard.home')}}</button> }
      <div class="nelvi-dashboard-actions">
        <button type="button" (click)="toggleTheme()" [attr.aria-label]="locale.t('workspace.sidebar.theme')"><nelvi-icon [name]="theme.resolved()==='dark'?'sun':'moon'"></nelvi-icon></button>
        <button type="button" (click)="openSettings()" [attr.aria-label]="locale.t('workspace.sidebar.settings')"><nelvi-icon name="settings"></nelvi-icon></button>
        <button type="button" (click)="logout()" [attr.aria-label]="locale.t('start.logout')"><nelvi-icon name="logout"></nelvi-icon></button>
      </div>
    </header>
    @if (error()) { <div role="alert" class="nelvi-dashboard-error">{{error()}}</div> }
  `,
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl: './nelvi-dashboard-chrome.component.scss'
})
export class NelviDashboardChromeComponent {
  readonly error=signal('');
  readonly activeTitle=computed(()=>this.manager.windows().find(w=>w.active&&!w.minimized)?.title||this.locale.t('workspace.dashboard.title'));
  constructor(readonly runtime:NelviRuntimeService,readonly manager:NelviWindowManagerService,readonly modes:NelviWorkspaceModeService,readonly apps:NelviAppRuntimeService,readonly theme:NelviThemeService,readonly locale:NelviLocaleService){}
  openSettings():void {
    const app=this.apps.apps().find(a=>a.id==='nelvi.settings');
    if (!app) return;
    const existing=this.apps.windows().find(w=>w.app.id===app.id && this.manager.windows().some(r=>r.id===w.id));
    this.modes.dashboardHome.set(false);
    if (existing) this.manager.focus(existing.id);
    else this.apps.open(app);
  }
  async toggleTheme():Promise<void> {
    const next=this.theme.resolved()==='dark'?'light':'dark';
    try { await this.runtime.websocket.request('settings.update',{theme:next}); this.theme.apply(next,undefined,undefined,undefined,undefined,this.theme.wallpaperSource());this.error.set(''); }
    catch(err){this.error.set(err instanceof Error?err.message:String(err));}
  }
  async logout():Promise<void>{await this.runtime.logout();}
}
