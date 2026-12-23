import { Component, HostListener, effect, ChangeDetectionStrategy } from '@angular/core';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviRegisteredApp } from '../../core/nelvi.models';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviLauncherService } from '../../shell/launcher/nelvi-launcher.service';
import { NelviIconComponent } from '../icon/nelvi-icon.component';
import { NelviUiCommandView } from './nelvi-command.models';
import { NelviCommandService } from './nelvi-command.service';
import { NelviCommandOverlayService } from './nelvi-command-overlay.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';

type PaletteEntry=
  | {key:string;kind:'app';label:string;description:string;icon:string;category:string;score:number;app:NelviRegisteredApp}
  | {key:string;kind:'command';label:string;description:string;icon:string;category:string;score:number;command:NelviUiCommandView}
  | {key:string;kind:'terminal';label:string;description:string;icon:string;category:string;score:number};

@Component({
  selector:'nelvi-command-overlay',
  standalone:true,
  imports:[NelviIconComponent],
  styleUrl:'./nelvi-command-overlay.component.scss',
  changeDetection: ChangeDetectionStrategy.Eager,
  template:`
    @if(overlay.paletteOpen()){
      <div class="nelvi-command-palette-backdrop" (pointerdown)="backdrop($event)">
        <section class="nelvi-command-palette" role="dialog" aria-modal="true" [attr.aria-label]="locale.t('palette.aria')" (pointerdown)="$event.stopPropagation()">
          <div class="nelvi-command-palette-search"><nelvi-icon name="search"></nelvi-icon><input id="nelvi-command-palette-input" role="combobox" aria-autocomplete="list" aria-controls="nelvi-command-palette-results" [attr.aria-expanded]="overlay.paletteOpen()" [attr.aria-activedescendant]="results().length ? 'nelvi-palette-result-'+selected : null" autocomplete="off" spellcheck="false" [attr.aria-label]="locale.t('palette.searchAria')" [placeholder]="locale.t('palette.placeholder')" [value]="overlay.query()" (input)="setQuery($event)" (keydown)="paletteKeydown($event)"><kbd>Esc</kbd></div>
          <div class="nelvi-command-palette-hint"><span>{{locale.t('palette.title')}}</span><span>{{locale.t('palette.hint')}}</span></div>
          <div id="nelvi-command-palette-results" class="nelvi-command-palette-results" role="listbox">
            @for(item of results();track item.key){
              <button type="button" role="option" [id]="'nelvi-palette-result-'+$index" [class.is-selected]="$index===selected" [attr.aria-selected]="$index===selected" [disabled]="item.kind==='command'&&!item.command.enabled" [attr.aria-busy]="item.kind==='command'&&item.command.busy ? 'true' : null" (mouseenter)="selected=$index" (click)="executePalette(item)">
                <span class="nelvi-command-palette-icon" [class.is-app]="item.kind==='app'"><nelvi-icon [name]="item.icon"></nelvi-icon></span>
                <span class="nelvi-command-palette-copy"><strong>{{item.label}}</strong>@if(item.description){<small>{{item.description}}</small>}<em>{{item.category}}</em></span>
                @if(item.kind==='command'&&item.command.checked){<nelvi-icon name="check"></nelvi-icon>}@if(item.kind==='command'&&item.command.shortcut){<kbd>{{item.command.shortcut}}</kbd>}@else if(item.kind==='app'&&launcher.isFavorite(item.app.id)){<span class="nelvi-result-badge">{{locale.t('palette.pinned')}}</span>}
              </button>
            }@empty{<div class="nelvi-command-empty"><nelvi-icon name="search"></nelvi-icon><strong>{{locale.t('palette.empty')}}</strong><span>{{locale.t('palette.emptyDescription')}}</span></div>}
          </div>
        </section>
      </div>
    }
    @if(overlay.contextMenu();as menu){
      <div class="nelvi-command-context-menu" role="menu" [style.left.px]="menuX(menu.x)" [style.top.px]="menuY(menu.y)" (pointerdown)="$event.stopPropagation()">
        @for(command of contextCommands(menu.windowId);track command.id){
          <button type="button" role="menuitem" [disabled]="!command.enabled" [attr.aria-busy]="command.busy ? 'true' : null" (click)="executeContext(command,menu.windowId)"><nelvi-icon [name]="command.icon||'command'"></nelvi-icon><span>{{command.label}}</span>@if(command.checked){<nelvi-icon name="check"></nelvi-icon>}@if(command.shortcut){<kbd>{{command.shortcut}}</kbd>}</button>
        }@empty{<div class="nelvi-command-empty is-menu">{{locale.t('palette.noActions')}}</div>}
      </div>
    }
  `
})
export class NelviCommandOverlayComponent {
  selected=0;
  constructor(
    readonly overlay:NelviCommandOverlayService,
    private readonly commands:NelviCommandService,
    private readonly apps:NelviAppRuntimeService,
    private readonly runtime:NelviRuntimeService,
    readonly launcher:NelviLauncherService,
    readonly locale:NelviLocaleService
  ){
    effect(()=>{if(this.overlay.paletteOpen()){this.selected=0;setTimeout(()=>document.getElementById('nelvi-command-palette-input')?.focus(),0);}});
  }

  results():PaletteEntry[]{
    const query=this.overlay.query().trim().toLocaleLowerCase();
    const entries:PaletteEntry[]=[];
    const favoriteIds=new Set(this.launcher.favoriteApps(this.apps.apps()).map(app=>app.id));
    const recentIds=new Set(this.launcher.recentApps(this.apps.apps(),12).map(app=>app.id));
    for(const app of this.apps.apps()){
      if(app.id==='nelvi.background')continue;
      const score=this.scoreApp(app,query)+(query?0:(favoriteIds.has(app.id)?70:recentIds.has(app.id)?40:10));
      if(score>=0)entries.push({key:`app:${app.id}`,kind:'app',label:app.name,description:app.description||this.locale.t('palette.openApp'),icon:app.icon||'app',category:this.isSystem(app)?this.locale.t('palette.systemApp'):this.locale.t('common.app'),score,app});
    }
    if(this.canTerminal() && !this.apps.apps().some(app=>app.id==='nelvi.terminal')){
      const score=this.scoreText([this.locale.t('terminal.title'),this.locale.t('palette.terminalDescription'),...this.locale.keywords('palette.terminalKeywords')],query)+(query?0:20);
      if(score>=0)entries.push({key:'terminal',kind:'terminal',label:this.locale.t('terminal.title'),description:this.locale.t('palette.terminalDescription'),icon:'terminal',category:this.locale.t('common.app'),score});
    }
    for(const command of this.commands.list(this.overlay.paletteWindowId(),'palette')){
      const score=this.scoreCommand(command,query)+(query?0:5);
      if(score>=0)entries.push({key:`command:${command.scope}:${command.id}`,kind:'command',label:command.label,description:command.description||'',icon:command.icon||'command',category:command.category||this.locale.t('palette.command'),score,command});
    }
    return entries.sort((a,b)=>b.score-a.score||a.label.localeCompare(b.label)).slice(0,60);
  }
  contextCommands(windowId?:string):NelviUiCommandView[]{return this.commands.list(windowId,'context-menu');}
  setQuery(event:Event):void{this.overlay.query.set((event.target as HTMLInputElement).value);this.selected=0;}
  async executePalette(item:PaletteEntry):Promise<void>{
    if(item.kind==='app'){this.launcher.markUsed(item.app.id);this.apps.open(item.app);this.overlay.closePalette();return;}
    if(item.kind==='terminal'){const app=this.apps.apps().find(app=>app.id==='nelvi.terminal');if(app)this.apps.open(app);this.overlay.closePalette();return;}
    if(!item.command.enabled||item.command.busy)return;
    await this.commands.execute(this.overlay.paletteWindowId(),item.command.id,undefined,'palette');this.overlay.closePalette();
  }
  async executeContext(command:NelviUiCommandView,windowId?:string):Promise<void>{if(!command.enabled||command.busy)return;await this.commands.execute(windowId,command.id,undefined,'context-menu');this.overlay.closeContextMenu();}
  paletteKeydown(event:KeyboardEvent):void{
    const items=this.results();
    if(event.key==='ArrowDown'){event.preventDefault();this.selected=items.length?Math.min(items.length-1,this.selected+1):0;this.revealSelection();}
    else if(event.key==='ArrowUp'){event.preventDefault();this.selected=Math.max(0,this.selected-1);this.revealSelection();}
    else if(event.key==='Enter'&&items[this.selected]){event.preventDefault();void this.executePalette(items[this.selected]);}
    else if(event.key==='Escape'){event.preventDefault();this.overlay.closePalette();}
  }
  private revealSelection():void{requestAnimationFrame(()=>document.getElementById(`nelvi-palette-result-${this.selected}`)?.scrollIntoView({block:'nearest'}));}
  backdrop(event:PointerEvent):void{if(event.target===event.currentTarget)this.overlay.closePalette();}
  menuX(x:number):number{return Math.max(8,Math.min(x,window.innerWidth-300));}
  menuY(y:number):number{return Math.max(8,Math.min(y,window.innerHeight-360));}

  @HostListener('document:pointerdown',['$event']) outside(event:PointerEvent):void{if(this.overlay.contextMenu()&&!(event.target as Element|null)?.closest('.nelvi-command-context-menu'))this.overlay.closeContextMenu();}
  @HostListener('document:keydown.escape') escape():void{this.overlay.closeAll();}

  private canTerminal():boolean{return this.runtime.can('nelvi.terminal.execute');}
  private isSystem(app:NelviRegisteredApp):boolean{return !!app.system||app.sourceKind==='core'||app.id.startsWith('nelvi.');}
  private scoreApp(app:NelviRegisteredApp,query:string):number{return this.scoreText([app.name,app.id,app.description||'',...(app.keywords||[]),...(this.isSystem(app)?this.locale.keywords('palette.systemKeywords'):[this.locale.t('common.app')])],query);}
  private scoreCommand(command:NelviUiCommandView,query:string):number{return this.scoreText([command.label,command.id,command.category||'',command.description||'',(command.keywords||[]).join(' ')],query);}
  private scoreText(values:string[],query:string):number{
    if(!query)return 1;
    const [primary,...rest]=values.map(value=>value.toLocaleLowerCase());
    if(primary===query)return 100;if(primary.startsWith(query))return 85;if(primary.includes(query))return 65;
    const joined=rest.join(' ');if(joined.includes(query))return 40;
    const tokens=query.split(/\s+/).filter(Boolean);return tokens.length&&tokens.every(token=>(`${primary} ${joined}`).includes(token))?30:-1;
  }
}
