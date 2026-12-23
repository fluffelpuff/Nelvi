import { Component, effect, HostListener, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviRegisteredApp } from '../../core/nelvi.models';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NELVI_UI_VERSION } from '../../nelvi-version';
import { menuVersionLabel } from './nelvi-version-display';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviLauncherService } from '../launcher/nelvi-launcher.service';
import { NelviShellStateService } from '../nelvi-shell-state.service';
import { NelviDialogService } from '../dialog/nelvi-dialog.service';

type AppCategory = 'system' | 'productivity' | 'media' | 'development' | 'other';
type MenuSection = 'favorites' | 'all' | 'recent' | `category:${AppCategory}`;
interface FavoriteMenu { app:NelviRegisteredApp; x:number; y:number; }

// Categories are inferred from the catalog's declared metadata; do not keep a
// parallel list of special app IDs or show categories with no visible apps.
const CATEGORIES:ReadonlyArray<{ id:AppCategory; icon:string; label:string }> = [
  {id:'system',icon:'settings',label:'start.category.system'},
  {id:'productivity',icon:'folder',label:'start.category.productivity'},
  {id:'media',icon:'music',label:'start.category.media'},
  {id:'development',icon:'app',label:'start.category.development'},
  {id:'other',icon:'grid',label:'start.category.other'}
];

@Component({
  selector:'nelvi-start-menu',
  standalone:true,
  imports:[NelviIconComponent],
  templateUrl:'./nelvi-start-menu.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl:'./nelvi-start-menu.component.scss'
})
export class NelviStartMenuComponent {
  readonly uiVersion=NELVI_UI_VERSION;
  readonly selected=signal<MenuSection>('favorites');
  readonly searchTerm=signal('');
  readonly favoriteMenu=signal<FavoriteMenu|null>(null);

  constructor(
    readonly shell:NelviShellStateService,
    readonly runtime:NelviRuntimeService,
    readonly apps:NelviAppRuntimeService,
    readonly launcher:NelviLauncherService,
    private readonly dialogs:NelviDialogService
  ){
    effect(()=>{if(this.shell.startMenuOpen())void this.launcher.refresh();});
  }

  versionLabel():string{
    const serverVersion=String(this.runtime.websocket.welcome()?.server.version||'').trim();
    return menuVersionLabel(serverVersion)||menuVersionLabel(NELVI_UI_VERSION);
  }
  private collator():Intl.Collator{return new Intl.Collator(this.runtime.locale.resolved(),{sensitivity:'base'});}
  private sorted(list:readonly NelviRegisteredApp[]):NelviRegisteredApp[]{
    const collator=this.collator();
    return [...list].sort((a,b)=>collator.compare(a.name,b.name));
  }
  favorites():NelviRegisteredApp[]{return this.launcher.favoriteApps(this.apps.apps());}
  recent():NelviRegisteredApp[]{return this.launcher.recentApps(this.apps.apps(),20);}
  isSystem(app:NelviRegisteredApp):boolean{return !!app.system||app.sourceKind==='core'||app.id.startsWith('nelvi.');}
  can(p:string):boolean{return this.runtime.can(p);}

  private categoryFor(app:NelviRegisteredApp):AppCategory{
    const declared=[app.icon||'',...(app.keywords||[]),app.name,app.description||''].join(' ').toLocaleLowerCase();
    if(/\b(musik|music|video|audio|media|medien|player|film|stream)\b/u.test(declared))return'media';
    if(/\b(compose|entwicklung|entwickler|developer|code|programmieren|website|websites)\b/u.test(declared))return'development';
    if(/\b(datei|dateien|files|folder|dokument|document|preview|vorschau|office|kalender|calendar|note)\b/u.test(declared))return'productivity';
    return this.isSystem(app)?'system':'other';
  }
  availableCategories():ReadonlyArray<{id:AppCategory;icon:string;label:string}>{
    const used=new Set(this.apps.apps().map(app=>this.categoryFor(app)));
    return CATEGORIES.filter(item=>used.has(item.id));
  }
  selectSection(section:MenuSection,event:Event):void{
    event.stopPropagation();
    this.favoriteMenu.set(null);
    this.selected.set(section);
    this.searchTerm.set('');
  }
  selectCategory(category:AppCategory,event:Event):void{
    this.selectSection(`category:${category}`,event);
  }
  search(event:Event):void{
    const target=event.target as HTMLInputElement;
    this.searchTerm.set(target.value.slice(0,120));
    this.favoriteMenu.set(null);
  }
  selectedTitle():string{
    if(this.searchTerm().trim())return this.runtime.locale.t('start.searchResults');
    const section=this.selected();
    if(section==='favorites')return this.runtime.locale.t('start.favorites');
    if(section==='all')return this.runtime.locale.t('start.allApps');
    if(section==='recent')return this.runtime.locale.t('start.recent');
    const category=CATEGORIES.find(item=>`category:${item.id}`===section);
    return this.runtime.locale.t(category?.label||'start.allApps');
  }
  visibleApps():NelviRegisteredApp[]{
    const query=this.searchTerm().trim().toLocaleLowerCase();
    if(query){
      return this.sorted(this.apps.apps().filter(app=>
        [app.name,app.description||'',...(app.keywords||[])].some(value=>value.toLocaleLowerCase().includes(query))
      ));
    }
    const section=this.selected();
    if(section==='favorites')return this.favorites();
    if(section==='recent')return this.recent();
    if(section==='all')return this.sorted(this.apps.apps());
    const category=section.slice('category:'.length) as AppCategory;
    return this.sorted(this.apps.apps().filter(app=>this.categoryFor(app)===category));
  }
  listDescription(app:NelviRegisteredApp):string{
    return app.description|| (this.isSystem(app)?this.runtime.locale.t('palette.systemApp'):this.runtime.locale.t('common.app'));
  }

  openTerminal(event:Event):void{this.prepare(event);const app=this.apps.apps().find(app=>app.id==='nelvi.terminal');if(app)this.apps.open(app);}
  openApp(app:NelviRegisteredApp,event:Event):void{this.launcher.markUsed(app.id);this.prepare(event);this.apps.open(app);}
  toggleFavorite(app:NelviRegisteredApp,event:Event):void{
    event.stopPropagation();
    this.favoriteMenu.set(null);
    if(this.launcher.isFavorite(app.id))this.launcher.removeFavorite(app.id);
    else this.launcher.addFavorite(app.id);
  }
  openFavoriteMenu(app:NelviRegisteredApp,event:MouseEvent):void{
    event.preventDefault();event.stopPropagation();
    const root=(event.currentTarget as HTMLElement|null)?.closest('.start-menu') as HTMLElement|null;
    const rect=root?.getBoundingClientRect();
    const width=224,height=94,padding=8;
    const x=rect?event.clientX-rect.left:event.clientX;
    const y=rect?event.clientY-rect.top:event.clientY;
    this.favoriteMenu.set({
      app,
      x:Math.max(padding,Math.min(x,Math.max(padding,(rect?.width||width+padding*2)-width-padding))),
      y:Math.max(padding,Math.min(y,Math.max(padding,(rect?.height||height+padding*2)-height-padding)))
    });
  }
  openFavoriteFromMenu(app:NelviRegisteredApp,event:Event):void{this.favoriteMenu.set(null);this.openApp(app,event);}
  retryApps(event:Event):void{event.stopPropagation();void this.apps.refresh();}
  async logout(event:Event):Promise<void>{this.prepare(event);await this.runtime.logout();}
  stop(event:Event):void{
    event.stopPropagation();
    if(!(event.target as Element|null)?.closest('.launcher-context-menu'))this.favoriteMenu.set(null);
  }
  async switchOrganization(event:Event):Promise<void>{
    this.prepare(event);
    const current=this.runtime.organization()?.id||'';
    const selected=await this.dialogs.choose(
      this.runtime.locale.t('start.orgSwitchTitle'),
      this.runtime.locale.t('start.orgSwitchMessage'),
      this.runtime.organizations().map(org=>({id:org.id,label:org.name,description:org.slug})),
      {selectedId:current,confirmLabel:this.runtime.locale.t('start.switch'),cancelLabel:this.runtime.locale.t('common.cancel')}
    );
    if(selected&&selected!==current){await this.runtime.switchOrganization(selected);await this.apps.refresh();if(this.runtime.workspacePresentationReady())await this.apps.restoreRecoveredWorkspace();}
  }
  @HostListener('document:keydown.escape')
  closeContextMenu():void{this.favoriteMenu.set(null);}
  private prepare(event:Event):void{
    event.stopPropagation();
    this.favoriteMenu.set(null);
    this.shell.closeStartMenu();
    this.selected.set('favorites');
    this.searchTerm.set('');
  }
}
