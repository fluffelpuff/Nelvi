import { DatePipe } from '@angular/common';
import { Component, computed, effect, HostListener, OnDestroy, OnInit, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService, NelviNotification } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviThemeService } from '../../core/nelvi-theme.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviShellStateService } from '../nelvi-shell-state.service';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { NelviCommandOverlayService } from '../../ui/commands/nelvi-command-overlay.service';
import { NelviCommandService } from '../../ui/commands/nelvi-command.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviWorkspaceModeService } from '../workspace/nelvi-workspace-mode.service';

@Component({
  selector: 'nelvi-topbar',
  standalone: true,
  imports: [NelviIconComponent, DatePipe],
  templateUrl: './nelvi-topbar.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrls: ['./nelvi-topbar.component.scss', './nelvi-topbar-notification-center.component.scss']
})
export class NelviTopbarComponent implements OnInit, OnDestroy {
  readonly notificationsOpen = signal(false);
  readonly notificationTab = signal<'all'|'unread'|'settings'>('all');
  readonly notificationSource = signal('');
  readonly notificationGroups = computed(()=>{
    const groups=new Map<string, {source:string;label:string;items:NelviNotification[]}>();
    for(const item of this.apps.notifications()){
      if(this.notificationTab()==='unread'&&item.readAt)continue;
      const source=item.bundleId||'@system';
      if(this.notificationSource()&&this.notificationSource()!==source)continue;
      const current=groups.get(source);
      if(current)current.items.push(item);
      else groups.set(source,{source,label:this.notificationSourceName(source),items:[item]});
    }
    return [...groups.values()];
  });
  readonly notificationSources = computed(()=>{
    const keys=new Set<string>(['@system']);
    for(const item of this.apps.notifications())keys.add(item.bundleId||'@system');
    for(const item of this.apps.notificationPreferences())keys.add(item.bundleId);
    for(const app of this.apps.apps())keys.add(app.bundleId||app.id);
    return [...keys].sort((a,b)=>this.notificationSourceName(a).localeCompare(this.notificationSourceName(b)));
  });
  notificationSourceName(source:string):string{
    if(source==='@system')return this.locale.t('topbar.notifications.system');
    return this.apps.apps().find(app=>(app.bundleId||app.id)===source)?.name||source;
  }
  chooseNotificationTab(tab:'all'|'unread'|'settings'):void{this.notificationTab.set(tab);this.notificationSource.set('');}
  selectNotificationSource(source:string):void{this.notificationSource.set(source);}
  setNotificationSource(event:Event):void{this.selectNotificationSource((event.target as HTMLSelectElement).value);}

  readonly fullscreen = signal(false);
  readonly fullscreenSupported = signal(false);
  readonly tasks = computed(() => {
    const snapshots = new Map(this.windows.windows().map(item => [item.id, item]));
    const values:Array<{id:string;title:string;icon:string;active:boolean;minimized:boolean;launching:boolean}> = [];
    const seen = new Set<string>();
    for (const item of this.apps.windows()) {
      const state = snapshots.get(item.id);
      values.push({id:item.id,title:item.title||item.app.name,icon:item.icon||item.app.icon||'app',active:!!state?.active,minimized:!!state?.minimized,launching:item.lifecycle==='created'||item.lifecycle==='starting'});
      seen.add(item.id);
    }
    for (const item of snapshots.values()) if (!seen.has(item.id)) values.push({id:item.id,title:item.title,icon:item.icon||'window',active:item.active,minimized:item.minimized,launching:false});
    return values;
  });
  private readonly commandCleanup:Array<()=>void>=[];
  private commandsInitialized=false;

  constructor(
    readonly shell: NelviShellStateService,
    readonly windows: NelviWindowManagerService,
    readonly runtime: NelviRuntimeService,
    readonly theme: NelviThemeService,
    readonly apps: NelviAppRuntimeService,
    readonly commandOverlay: NelviCommandOverlayService,
    private readonly commands:NelviCommandService,
    readonly locale:NelviLocaleService,
    readonly modes:NelviWorkspaceModeService
  ) { effect(()=>{this.locale.revision();if(this.commandsInitialized)this.registerShellCommands();}); }


  ngOnInit():void {
    this.syncFullscreenState();
    this.fullscreenSupported.set(typeof document !== 'undefined' && !!document.fullscreenEnabled && typeof document.documentElement?.requestFullscreen === 'function');
    this.commandsInitialized=true;
    this.registerShellCommands();
  }
  ngOnDestroy():void { this.commandsInitialized=false; for(const dispose of this.commandCleanup.splice(0))dispose(); }
  private registerShellCommands():void {
    for(const dispose of this.commandCleanup.splice(0))dispose();
    this.commandCleanup.push(this.commands.registerGlobal({id:'shell.fullscreen.toggle',label:this.locale.t('commands.fullscreen.label'),description:this.locale.t('commands.fullscreen.description',{product:this.runtime.branding().productName}),icon:'expand',category:this.runtime.branding().productName,keywords:this.locale.keywords('commands.fullscreen.keywords'),execute:()=>this.performToggleFullscreen()}));
    this.commandCleanup.push(this.commands.registerGlobal({id:'shell.theme.toggle',label:this.locale.t('commands.theme.label'),description:this.locale.t('commands.theme.description',{product:this.runtime.branding().productName}),icon:'theme',category:this.runtime.branding().productName,keywords:this.locale.keywords('commands.theme.keywords'),execute:()=>this.performToggleTheme()}));
  }

  toggleMenu(event: Event): void { event.stopPropagation(); this.closePanels(); this.shell.toggleStartMenu(); }
  activateTask(id: string): void { this.closePanels(); const appWindow=this.apps.windows().find(item=>item.id===id); if(appWindow && (appWindow.lifecycle==='created'||appWindow.lifecycle==='starting'))return; if(this.modes.singlePresentation())this.modes.activateWindow(id);else this.windows.toggleFromTaskbar(id); }
  toggleNotifications(event: Event): void { event.stopPropagation(); const opening=!this.notificationsOpen(); this.notificationsOpen.set(opening); if(opening){this.notificationTab.set('all');this.notificationSource.set('');void this.apps.refreshNotifications();void this.apps.refreshNotificationPreferences();} }
  openCommands(): void { this.closePanels(); this.commandOverlay.openPalette(this.windows.activeWindowId()||undefined); }
  toggleFullscreen(): void { void this.commands.execute(undefined,'shell.fullscreen.toggle',undefined,'button'); }
  toggleTheme(): void { void this.commands.execute(undefined,'shell.theme.toggle',undefined,'button'); }
  private async performToggleFullscreen():Promise<void> {
    if(!this.fullscreenSupported()){ this.apps.notify(this.locale.t('commands.fullscreen.unsupported'),'warning'); return; }
    try {
      if(document.fullscreenElement) await document.exitFullscreen();
      else await document.documentElement.requestFullscreen();
      this.syncFullscreenState();
    } catch {
      this.apps.notify(this.locale.t('commands.fullscreen.failed'),'error');
      this.syncFullscreenState();
    }
  }
  private performToggleTheme():Promise<void> { return this.setTheme(this.theme.resolved() === 'dark' ? 'light' : 'dark'); }
  private syncFullscreenState():void { this.fullscreen.set(typeof document !== 'undefined' && !!document.fullscreenElement); }


  @HostListener('document:keydown.escape')
  onEscape():void { this.closePanels(); }

  @HostListener('document:fullscreenchange')
  onFullscreenChange():void { this.syncFullscreenState(); }

  @HostListener('document:click', ['$event'])
  outside(event: MouseEvent): void { if (!(event.target as Element | null)?.closest('.topbar-popover-host')) this.closePanels(); }

  private closePanels(): void { this.notificationsOpen.set(false); }
  private async setTheme(theme: 'light' | 'dark'): Promise<void> {
    this.theme.apply(theme);
    try { await this.runtime.websocket.request('settings.update', { theme }); } catch { /* visual switch remains local */ }
  }
}
