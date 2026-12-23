import { Component, computed, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviThemeService } from '../../core/nelvi-theme.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';

/** Separate Tab Mode chrome. Existing window hosts/NDK controllers remain mounted. */
@Component({
  selector: 'nelvi-tabs-chrome',
  standalone: true,
  imports: [NelviIconComponent],
  template: `
    <header class="nelvi-tabs-topbar">
      <div class="nelvi-tabs-brand"><span class="nelvi-tabs-logo"><nelvi-icon name="start"></nelvi-icon></span><strong>{{runtime.branding().productName}}</strong></div>
      <div class="nelvi-tabs-app-control">
        <button type="button" class="nelvi-tabs-apps-button" (click)="togglePicker()" [attr.aria-expanded]="pickerOpen()" aria-controls="nelvi-tabs-app-list"><nelvi-icon name="app"></nelvi-icon>{{locale.t('workspace.tabs.apps')}}<nelvi-icon name="chevronDown"></nelvi-icon></button>
        @if (pickerOpen()) {
          <nav id="nelvi-tabs-app-list" class="nelvi-tabs-app-list" [attr.aria-label]="locale.t('workspace.tabs.allowedApps')">
            @for (app of apps.apps(); track app.id) { <button type="button" (click)="launch(app.id)"><nelvi-icon [name]="app.icon||'app'" variant="app"></nelvi-icon><span>{{app.name}}</span></button> }
            @empty { <p>{{locale.t('workspace.tabs.noApps')}}</p> }
          </nav>
        }
      </div>
      <nav class="nelvi-tabs-strip" role="tablist" [attr.aria-label]="locale.t('workspace.tabs.openApps')" (keydown)="onTabKey($event)">
        @for (tab of tabs(); track tab.id) {
          <div class="nelvi-tabs-entry" [class.is-selected]="tab.active" role="presentation">
            <button type="button" role="tab" [id]="'nelvi-tab-'+tab.id" [attr.aria-selected]="tab.active" [attr.tabindex]="tab.active?0:-1" [attr.title]="tab.title" (click)="activate(tab.id)">
              <nelvi-icon [name]="tab.icon||'window'" variant="app"></nelvi-icon><span>{{tab.title}}</span>
            </button>
            <button type="button" class="nelvi-tabs-close" [attr.aria-label]="locale.t('workspace.tabs.close',{title:tab.title})" [title]="locale.t('workspace.tabs.close',{title:tab.title})" (click)="closeTab(tab.id)"><nelvi-icon name="close"></nelvi-icon></button>
          </div>
        }
      </nav>
      <div class="nelvi-tabs-tools">
        <button type="button" [title]="locale.t('workspace.tabs.settings')" [attr.aria-label]="locale.t('workspace.tabs.settings')" (click)="openSettings()"><nelvi-icon name="settings"></nelvi-icon></button>
        <button type="button" [title]="theme.resolved()==='dark'?locale.t('topbar.lightTheme'):locale.t('topbar.darkTheme')" [attr.aria-label]="locale.t('workspace.tabs.theme')" (click)="toggleTheme()"><nelvi-icon [name]="theme.resolved()==='dark'?'sun':'moon'"></nelvi-icon></button>
        <button type="button" [title]="locale.t('start.logout')" [attr.aria-label]="locale.t('start.logout')" (click)="logout()"><nelvi-icon name="logout"></nelvi-icon></button>
      </div>
    </header>
    @if (error()) {<div class="nelvi-tabs-error" role="alert">{{error()}}</div>}
  `,
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl: './nelvi-tabs-chrome.component.scss'
})
export class NelviTabsChromeComponent {
  readonly pickerOpen = signal(false);
  readonly error = signal('');
  readonly tabs = computed(() => {
    const registered = new Map(this.manager.windows().map(x => [x.id, x]));
    const entries = this.apps.windows().map(x => ({id:x.id,title:x.title||x.app.name,icon:x.icon||x.app.icon||'app'}));
    return entries.filter(x => registered.has(x.id)).map(x => ({...x,active:!!registered.get(x.id)?.active}));
  });
  constructor(readonly runtime:NelviRuntimeService, readonly apps:NelviAppRuntimeService,
    readonly manager:NelviWindowManagerService,
    readonly theme:NelviThemeService, readonly locale:NelviLocaleService) {}
  togglePicker():void { this.pickerOpen.update(open => !open); }
  activate(id:string):void {
    if (!this.tabs().some(x=>x.id===id)) return;
    this.pickerOpen.set(false);
    this.manager.focus(id);
  }
  launch(id:string):void {
    // Only use the authenticated, organization-filtered app catalog.
    const app=this.apps.apps().find(x=>x.id===id);
    this.pickerOpen.set(false);
    if (app) this.apps.open(app);
  }
  openSettings():void { this.launch('nelvi.settings'); }
  async closeTab(id:string):Promise<void> {
    if (!this.tabs().some(x=>x.id===id)) return;
    if (this.apps.windows().some(x=>x.id===id)) await this.apps.requestClose(id);

  }
  onTabKey(event:KeyboardEvent):void {
    if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
    const tabs=this.tabs(); if (!tabs.length) return;
    const current=tabs.findIndex(tab=>tab.active);
    const next=event.key==='ArrowRight' ? (current+1)%tabs.length : (current+tabs.length-1)%tabs.length;
    event.preventDefault(); this.activate(tabs[next].id);
    document.getElementById('nelvi-tab-'+tabs[next].id)?.focus();
  }
  async toggleTheme():Promise<void> {
    const value=this.theme.resolved()==='dark'?'light':'dark';
    try {await this.runtime.websocket.request('settings.update',{theme:value});this.theme.apply(value,undefined,undefined,undefined,undefined,this.theme.wallpaperSource());this.error.set('');}
    catch (err) {this.error.set(err instanceof Error?err.message:String(err));}
  }
  async logout():Promise<void> {await this.runtime.logout();}
}
