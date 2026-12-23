import { Component, computed, effect, OnDestroy, OnInit, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviWindowManagerService } from '../window-manager/nelvi-window-manager.service';
import { NelviWorkspaceModeService } from './nelvi-workspace-mode.service';
import { NelviRegisteredApp } from '../../core/nelvi.models';

type WidgetId = 'apps'|'active'|'clock'|'account';
const WIDGET_IDS: readonly WidgetId[] = ['apps','active','clock','account'];

@Component({
 selector:'nelvi-dashboard-canvas',standalone:true,imports:[NelviIconComponent],
 template:`
  <section class="nelvi-dashboard-canvas" [attr.aria-label]="locale.t('workspace.dashboard.title')">
   <div class="nelvi-dashboard-heading"><div><span>{{locale.t('start.workspace')}}</span><h1>{{locale.t('workspace.dashboard.title')}}</h1><p>{{locale.t('workspace.dashboard.subtitle')}}</p></div>
    <button type="button" (click)="startEditing()" [attr.aria-label]="locale.t('workspace.dashboard.customize')"><nelvi-icon name="settings"></nelvi-icon>{{locale.t('workspace.dashboard.customize')}}</button>
   </div>
   @if (editing()) {
    <section class="nelvi-dashboard-editor" [attr.aria-label]="locale.t('workspace.dashboard.customize')">
      <strong>{{locale.t('workspace.dashboard.widgets')}}</strong>
      <div class="nelvi-dashboard-editor-choices">
        @for (id of widgetRegistry;track id) {
          <button type="button" [attr.aria-pressed]="draft().includes(id)" (click)="toggleWidget(id)"><nelvi-icon [name]="draft().includes(id)?'check':'plus'"></nelvi-icon>{{label(id)}}</button>
        }
      </div>
      <div class="nelvi-dashboard-editor-order">
        @for (id of draft();track id;let index=$index){
          <div><span>{{label(id)}}</span><button type="button" [disabled]="index===0" (click)="moveWidget(id,-1)" [attr.aria-label]="locale.t('workspace.dashboard.up')"><nelvi-icon name="arrow-up"></nelvi-icon></button><button type="button" [disabled]="index===draft().length-1" (click)="moveWidget(id,1)" [attr.aria-label]="locale.t('workspace.dashboard.down')"><nelvi-icon name="arrow-down"></nelvi-icon></button></div>
        }
      </div>
      <footer><button type="button" (click)="editing.set(false)">{{locale.t('common.cancel')}}</button><button type="button" [disabled]="saving() || !draft().length" (click)="save()">{{locale.t('common.save')}}</button></footer>
    </section>
   }
   @if (error()) {<p role="alert" class="nelvi-dashboard-error-inline">{{error()}}</p>}
   <div class="nelvi-dashboard-grid">
    @for (id of modes.dashboardWidgets();track id) {
     <section class="nelvi-dashboard-widget" [class.nelvi-dashboard-wide]="id==='apps'" [attr.aria-label]="label(id)">
      <header><nelvi-icon [name]="widgetIcon(id)"></nelvi-icon><strong>{{label(id)}}</strong></header>
      @switch (id) {
       @case ('apps') {
        <div class="nelvi-dashboard-app-grid">
         @for (app of apps.apps();track app.id){<button type="button" (click)="openApp(app)"><nelvi-icon [name]="app.icon||'app'" variant="app"></nelvi-icon><span>{{app.name}}</span></button>}
         @empty {<span>{{locale.t('start.noApps')}}</span>}
        </div>
       }
       @case ('active') {
        <div class="nelvi-dashboard-open-list">
         @for (entry of openViews();track entry.id){<button type="button" (click)="modes.openDashboardWindow(entry.id)"><nelvi-icon [name]="entry.icon"></nelvi-icon><span>{{entry.title}}</span></button>}
         @empty {<span>{{locale.t('workspace.noWindows')}}</span>}
        </div>
       }
       @case ('clock') {<time class="nelvi-dashboard-clock" [attr.datetime]="isoTime()">{{displayTime()}}</time><span class="nelvi-dashboard-clock-date">{{displayDate()}}</span>}
       @case ('account') {<div class="nelvi-dashboard-account"><nelvi-icon name="user" size="lg"></nelvi-icon><strong>{{runtime.user()?.username || runtime.user()?.id}}</strong><span>{{runtime.organization()?.name}}</span></div>}
      }
     </section>
    }
   </div>
  </section>
 `,
 changeDetection: ChangeDetectionStrategy.Eager,
 styleUrl:'./nelvi-dashboard-canvas.component.scss'
})
export class NelviDashboardCanvasComponent implements OnInit,OnDestroy {
 readonly widgetRegistry=WIDGET_IDS;
 readonly editing=signal(false);
 readonly saving=signal(false);
 readonly error=signal('');
 readonly draft=signal<WidgetId[]>([]);
 readonly now=signal(new Date());
 private clockTimer: ReturnType<typeof setInterval>|null=null;
 readonly isoTime=computed(()=>this.now().toISOString());
 readonly displayTime=computed(()=>new Intl.DateTimeFormat(this.locale.resolved(),{hour:'2-digit',minute:'2-digit'}).format(this.now()));
 readonly displayDate=computed(()=>new Intl.DateTimeFormat(this.locale.resolved(),{dateStyle:'full'}).format(this.now()));
 readonly openViews=computed(()=>{
  const granted=new Set(this.apps.apps().map(app=>app.id));
  const windows=new Map(this.manager.windows().map(w=>[w.id,w]));
  return this.apps.windows().filter(w=>granted.has(w.app.id)&&windows.has(w.id)).map(w=>({id:w.id,title:w.title||w.app.name,icon:w.icon||w.app.icon||'app'}));
 });
 private readonly onVisibilityChange = () => this.syncClock();
 constructor(readonly modes:NelviWorkspaceModeService, readonly apps:NelviAppRuntimeService, readonly manager:NelviWindowManagerService,readonly runtime:NelviRuntimeService,readonly locale:NelviLocaleService){
   effect(() => { this.modes.dashboardWidgets(); this.syncClock(); });
 }
 ngOnInit():void{
   if (typeof document !== 'undefined') document.addEventListener('visibilitychange', this.onVisibilityChange);
   this.syncClock();
 }
 ngOnDestroy():void{
   if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', this.onVisibilityChange);
   if(this.clockTimer!==null)clearInterval(this.clockTimer);
 }
 private syncClock():void{
   const visible = typeof document === 'undefined' || !document.hidden;
   if (this.modes.dashboardWidgets().includes('clock') && visible) {
     if (this.clockTimer === null) {
       this.now.set(new Date());
       this.clockTimer = setInterval(() => this.now.set(new Date()), 60000);
     }
   } else if (this.clockTimer !== null) {
     clearInterval(this.clockTimer);
     this.clockTimer = null;
   }
 }
 label(id:string):string{const keys:Record<string,string>={apps:'workspace.dashboard.widget.apps',active:'workspace.dashboard.widget.active',clock:'workspace.dashboard.widget.clock',account:'workspace.dashboard.widget.account'};return this.locale.t(keys[id]||'workspace.dashboard.widget.apps');}
 widgetIcon(id:string):string{return ({apps:'app',active:'window',clock:'clock',account:'user'} as Record<string,string>)[id]||'app';}
 startEditing():void{this.draft.set(this.modes.dashboardWidgets().filter((id):id is WidgetId=>WIDGET_IDS.includes(id as WidgetId)));this.editing.set(true);this.error.set('');}
 toggleWidget(id:WidgetId):void{this.draft.update(list=>list.includes(id)?list.filter(value=>value!==id):[...list,id]);}
 moveWidget(id:WidgetId,direction:number):void{this.draft.update(list=>{const index=list.indexOf(id),target=index+direction;if(index<0||target<0||target>=list.length)return list;const copy=[...list];[copy[index],copy[target]]=[copy[target],copy[index]];return copy;});}
 async save():Promise<void>{if(this.saving()||!this.draft().length)return;this.saving.set(true);try{await this.modes.saveDashboardWidgets(this.draft());this.error.set('');this.editing.set(false);}catch(err){this.error.set(err instanceof Error?err.message:String(err));}finally{this.saving.set(false);}}
 openApp(app:NelviRegisteredApp):void{
   // The live catalog is the only acceptable app source; Core checks launch grants as well.
   const available=this.apps.apps().find(item=>item.id===app.id);
   if(!available)return;
   const existing=this.apps.windows().find(w=>w.app.id===app.id&&this.manager.windows().some(win=>win.id===w.id));
   this.modes.dashboardHome.set(false);
   if(existing)this.manager.focus(existing.id);else this.apps.open(available);
 }
}
