import { Component, computed, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviThemeService } from '../../core/nelvi-theme.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { NelviWorkspaceModeService } from './nelvi-workspace-mode.service';

/** Nextcloud-inspired but Nelvi-native workspace. Does not own app instances or permissions. */
@Component({
  selector: 'nelvi-sidebar-chrome',
  standalone: true,
  imports: [NelviIconComponent],
  template: `
    <header class="nelvi-sidebar-topbar">
      <button class="nelvi-sidebar-menu-toggle" type="button" (click)="toggleDrawer()"
        [attr.aria-label]="locale.t('workspace.sidebar.menu')" [attr.aria-expanded]="drawerOpen()">
        <nelvi-icon name="menu"></nelvi-icon>
      </button>
      <div class="nelvi-sidebar-brand"><span class="nelvi-sidebar-logo"><nelvi-icon name="start"></nelvi-icon></span><strong>{{runtime.branding().productName}}</strong></div>
      <span class="nelvi-sidebar-current">{{activeTitle()}}</span>
      <div class="nelvi-sidebar-actions">
        <button type="button" (click)="toggleTheme()" [attr.aria-label]="locale.t('workspace.sidebar.theme')" [title]="locale.t('workspace.sidebar.theme')"><nelvi-icon [name]="theme.resolved()==='dark'?'sun':'moon'"></nelvi-icon></button>
        <button type="button" (click)="openSettings()" [attr.aria-label]="locale.t('workspace.sidebar.settings')" [title]="locale.t('workspace.sidebar.settings')"><nelvi-icon name="settings"></nelvi-icon></button>
        <button type="button" (click)="logout()" [attr.aria-label]="locale.t('start.logout')" [title]="locale.t('start.logout')"><nelvi-icon name="logout"></nelvi-icon></button>
      </div>
    </header>
    @if (drawerOpen()) {
      <button type="button" class="nelvi-sidebar-backdrop" (click)="drawerOpen.set(false)" [attr.aria-label]="locale.t('workspace.sidebar.closeNav')"></button>
    }
    <aside class="nelvi-sidebar-rail" [class.is-open]="drawerOpen()" [attr.aria-label]="locale.t('workspace.sidebar.navigation')">
      <label class="nelvi-sidebar-search"><nelvi-icon name="search"></nelvi-icon>
        <input type="search" autocomplete="off" [placeholder]="locale.t('workspace.sidebar.search')" [attr.aria-label]="locale.t('workspace.sidebar.search')" [value]="query()" (input)="query.set($any($event.target).value)" />
      </label>
      <div class="nelvi-sidebar-group-label">{{locale.t('workspace.sidebar.apps')}}</div>
      <nav class="nelvi-sidebar-apps" [attr.aria-label]="locale.t('workspace.sidebar.apps')">
        @for (app of filteredApps(); track app.id) {
          <button type="button" [class.is-selected]="activeAppId()===app.id" (click)="activateApp(app.id)" [attr.aria-current]="activeAppId()===app.id ? 'page' : null" [title]="app.name">
            <nelvi-icon [name]="app.icon||'app'" variant="app"></nelvi-icon><span>{{app.name}}</span>
          </button>
        } @empty { <p class="nelvi-sidebar-no-apps">{{locale.t('start.noApps')}}</p> }
      </nav>
      @if (openViews().length) {
        <div class="nelvi-sidebar-group-label">{{locale.t('workspace.sidebar.open')}}</div>
        <nav class="nelvi-sidebar-open" [attr.aria-label]="locale.t('workspace.sidebar.open')">
          @for (view of openViews(); track view.id) {
            <button type="button" [class.is-selected]="view.active" (click)="activateWindow(view.id)" [attr.aria-current]="view.active ? 'page' : null" [title]="view.title">
              <nelvi-icon [name]="view.icon" variant="app"></nelvi-icon><span>{{view.title}}</span>
            </button>
          }
        </nav>
      }
    </aside>
    @if (error()) {<div class="nelvi-sidebar-error" role="alert">{{error()}}</div>}
  `,
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl: './nelvi-sidebar-chrome.component.scss'
})
export class NelviSidebarChromeComponent {
  readonly drawerOpen = signal(false);
  readonly query = signal('');
  readonly error = signal('');
  readonly filteredApps = computed(() => {
    const term = this.query().trim().toLocaleLowerCase(this.locale.resolved());
    const catalog = this.apps.apps(); // catalog is already scoped by Core authentication + organization grants
    return term ? catalog.filter(app => app.name.toLocaleLowerCase(this.locale.resolved()).includes(term)) : catalog;
  });
  readonly openViews = computed(() => {
    const available = new Set(this.apps.apps().map(app => app.id));
    const registered = new Map(this.manager.windows().map(record => [record.id, record]));
    return this.apps.windows().filter(w => available.has(w.app.id)).map(w => ({id:w.id, title:w.title||w.app.name, icon:w.icon||w.app.icon||'app'})).filter(w => registered.has(w.id)).map(w => ({...w,active:!!registered.get(w.id)?.active}));
  });
  readonly activeAppId = computed(() => {
    const active = this.manager.windows().find(w => w.active && !w.minimized);
    return active ? this.apps.windows().find(w => w.id === active.id)?.app.id || '' : '';
  });
  readonly activeTitle = computed(() => this.manager.windows().find(w => w.active && !w.minimized)?.title || this.locale.t('start.workspace'));
  constructor(readonly runtime: NelviRuntimeService, readonly apps: NelviAppRuntimeService,
    readonly manager: NelviWindowManagerService,
    readonly theme: NelviThemeService, readonly locale: NelviLocaleService,
    readonly modes: NelviWorkspaceModeService) {}
  toggleDrawer(): void { this.drawerOpen.update(open => !open); }
  activateApp(id: string): void {
    // Never trust a caller-supplied app ID: consult the live, filtered catalog.
    const app = this.apps.apps().find(item => item.id === id);
    if (!app) return;
    const existing = this.apps.windows().find(w => w.app.id === app.id && this.manager.windows().some(record => record.id === w.id));
    this.drawerOpen.set(false);
    if (existing) this.manager.focus(existing.id);
    else this.apps.open(app);
  }
  activateWindow(id: string): void {
    if (!this.openViews().some(view => view.id === id)) return;
    this.drawerOpen.set(false);
    this.manager.focus(id);
  }
  openSettings(): void { this.activateApp('nelvi.settings'); }
  async toggleTheme(): Promise<void> {
    const value=this.theme.resolved()==='dark'?'light':'dark';
    try { await this.runtime.websocket.request('settings.update',{theme:value}); this.theme.apply(value,undefined,undefined,undefined,undefined,this.theme.wallpaperSource());this.error.set(''); }
    catch (err) { this.error.set(err instanceof Error?err.message:String(err)); }
  }
  async logout(): Promise<void> { await this.runtime.logout(); }
}
