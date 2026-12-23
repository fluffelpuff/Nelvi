import { AfterViewChecked, AfterViewInit, Component, ElementRef, HostListener, Input, OnDestroy, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviCommandService } from '../commands/nelvi-command.service';
import { NelviUiCommandOption, NelviUiCommandView } from '../commands/nelvi-command.models';
import { NelviIconComponent } from '../icon/nelvi-icon.component';
import { NelviRibbonDefinition, NelviRibbonGroup, NelviRibbonTab } from './nelvi-ribbon.models';
import { NelviWindowUiService } from './nelvi-window-ui.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';

@Component({
  selector:'nelvi-ribbon',
  standalone:true,
  imports:[NelviIconComponent],
  templateUrl:'./nelvi-ribbon.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl:'./nelvi-ribbon.component.scss'
})
export class NelviRibbonComponent implements AfterViewInit,AfterViewChecked,OnDestroy {
  @Input({required:true}) windowId='';

  readonly width=signal(1200);
  readonly activeTab=signal('');
  readonly menuCommand=signal('');
  readonly overflowOpen=signal(false);
  readonly overflowGroupIds=signal<ReadonlySet<string>>(new Set<string>());

  private observer?:ResizeObserver;
  private layoutFrame=0;
  private lastLayoutSignature='';
  private readonly measuredWidths=new Map<string,number>();

  constructor(
    readonly ui:NelviWindowUiService,
    readonly commands:NelviCommandService,
    private readonly host:ElementRef<HTMLElement>,
    readonly locale:NelviLocaleService
  ){}

  ngAfterViewInit():void {
    this.observer=new ResizeObserver(entries=>{
      this.width.set(Math.round(entries[0]?.contentRect.width||this.host.nativeElement.clientWidth||1200));
      this.scheduleLayout();
    });
    this.observer.observe(this.host.nativeElement);
    this.scheduleLayout(true);
  }

  ngAfterViewChecked():void {
    const ribbon=this.ribbon();
    const signature=ribbon?`${this.ui.revision()}:${this.commands.revision()}:${ribbon.mode}:${this.selectedTab(ribbon)?.id||''}:${this.groups(ribbon).map(group=>group.id).join('|')}`:'none';
    if(signature!==this.lastLayoutSignature){
      this.lastLayoutSignature=signature;
      this.scheduleLayout(true);
    }
  }

  ngOnDestroy():void {
    this.observer?.disconnect();
    if(this.layoutFrame)cancelAnimationFrame(this.layoutFrame);
  }

  @HostListener('document:pointerdown',['$event'])
  onDocumentPointerDown(event:PointerEvent):void {
    const target=event.target;
    if(target instanceof Node&&!this.host.nativeElement.contains(target))this.closeMenus();
  }

  @HostListener('document:keydown',['$event'])
  onDocumentKeydown(event:KeyboardEvent):void {
    if(event.key==='Escape'&&(this.menuCommand()||this.overflowOpen())){
      event.preventDefault();
      this.closeMenus();
    }
  }

  ribbon():NelviRibbonDefinition|undefined { return this.ui.ribbon(this.windowId); }
  tabs(ribbon:NelviRibbonDefinition):readonly NelviRibbonTab[] { return ribbon.tabs; }

  selectedTab(ribbon:NelviRibbonDefinition):NelviRibbonTab|undefined {
    const tabs=this.tabs(ribbon);
    if(!tabs.length)return undefined;
    return tabs.find(tab=>tab.id===this.activeTab())||tabs[0];
  }

  groups(ribbon:NelviRibbonDefinition):readonly NelviRibbonGroup[] {
    return ribbon.mode==='tabbed'?(this.selectedTab(ribbon)?.groups||[]):ribbon.groups;
  }

  visibleGroups(ribbon:NelviRibbonDefinition):readonly NelviRibbonGroup[] {
    const overflow=this.overflowGroupIds();
    return this.groups(ribbon).filter(group=>!overflow.has(group.id));
  }

  overflowGroups(ribbon:NelviRibbonDefinition):readonly NelviRibbonGroup[] {
    const overflow=this.overflowGroupIds();
    return this.groups(ribbon).filter(group=>overflow.has(group.id));
  }

  command(id:string):NelviUiCommandView|undefined { return this.commands.get(this.windowId,id); }

  execute(id:string,option?:NelviUiCommandOption):void {
    this.closeMenus();
    void this.commands.execute(this.windowId,id,option,'ribbon');
  }

  selectOption(command:NelviUiCommandView,event:Event):void {
    const id=(event.target as HTMLSelectElement).value;
    const option=command.options?.find(item=>item.id===id);
    if(option)this.execute(command.id,option);
  }

  selectedOptionId(command:NelviUiCommandView):string {
    const selected=command.options?.find(option=>option.id===String(command.value)||option.value===command.value);
    return selected?.id||'';
  }

  toggleMenu(id:string,event:Event):void {
    event.stopPropagation();
    this.overflowOpen.set(false);
    this.menuCommand.set(this.menuCommand()===id?'':id);
  }

  toggleOverflow(event:Event):void {
    event.stopPropagation();
    this.menuCommand.set('');
    this.overflowOpen.update(value=>!value);
  }

  setActiveTab(ribbon:NelviRibbonDefinition,id:string,focus=false):void {
    if(this.activeTab()===id)return;
    this.activeTab.set(id);
    this.closeMenus();
    this.scheduleLayout(true);
    if(focus)requestAnimationFrame(()=>this.host.nativeElement.querySelector<HTMLElement>(`[data-ribbon-tab="${CSS.escape(id)}"]`)?.focus());
  }

  tabKeydown(event:KeyboardEvent,ribbon:NelviRibbonDefinition,tab:NelviRibbonTab):void {
    const tabs=this.tabs(ribbon);
    if(!tabs.length)return;
    const index=Math.max(0,tabs.findIndex(item=>item.id===tab.id));
    let next=index;
    if(event.key==='ArrowRight')next=(index+1)%tabs.length;
    else if(event.key==='ArrowLeft')next=(index-1+tabs.length)%tabs.length;
    else if(event.key==='Home')next=0;
    else if(event.key==='End')next=tabs.length-1;
    else return;
    event.preventDefault();
    this.setActiveTab(ribbon,tabs[next].id,true);
  }

  presentationClass(raw:string|undefined,mode:string):string {
    if(mode==='compact')return'is-compact';
    return raw==='large'?'is-large':raw==='compact'?'is-compact':'is-normal';
  }

  groupMeasureKey(ribbon:NelviRibbonDefinition,group:NelviRibbonGroup):string {
    return `${ribbon.mode==='tabbed'?(this.selectedTab(ribbon)?.id||'tab'):'root'}:${group.id}`;
  }

  private closeMenus():void {
    this.menuCommand.set('');
    this.overflowOpen.set(false);
  }

  private scheduleLayout(reset=false):void {
    if(reset)this.overflowGroupIds.set(new Set<string>());
    if(this.layoutFrame)cancelAnimationFrame(this.layoutFrame);
    this.layoutFrame=requestAnimationFrame(()=>{
      this.layoutFrame=0;
      this.measureAndCollapse();
    });
  }

  private measureAndCollapse():void {
    const ribbon=this.ribbon();
    if(!ribbon)return;
    const groups=[...this.groups(ribbon)];
    if(!groups.length){this.setOverflow(new Set<string>());return;}

    for(const element of Array.from(this.host.nativeElement.querySelectorAll<HTMLElement>('[data-ribbon-group-key]'))){
      const key=element.dataset['ribbonGroupKey'];
      const measured=Math.ceil(element.getBoundingClientRect().width);
      if(key&&measured>0)this.measuredWidths.set(key,measured);
    }

    const gap=4;
    const widthOf=(group:NelviRibbonGroup):number=>this.measuredWidths.get(this.groupMeasureKey(ribbon,group))||this.estimateGroupWidth(ribbon,group);
    const available=Math.max(0,this.host.nativeElement.clientWidth-14);
    let required=groups.reduce((sum,group)=>sum+widthOf(group),0)+Math.max(0,groups.length-1)*gap;
    if(required<=available){this.setOverflow(new Set<string>());return;}

    const budget=Math.max(0,available-42);
    const indexed=groups.map((group,index)=>({group,index,width:widthOf(group)}));
    const collapseOrder=[...indexed].sort((a,b)=>b.group.priority-a.group.priority||b.index-a.index);
    const overflow=new Set<string>();
    let visibleCount=groups.length;
    for(const item of collapseOrder){
      if(required<=budget)break;
      overflow.add(item.group.id);
      required-=item.width;
      visibleCount--;
      if(visibleCount>0)required-=gap;
    }
    this.setOverflow(overflow);
  }

  private estimateGroupWidth(ribbon:NelviRibbonDefinition,group:NelviRibbonGroup):number {
    const commandWidths=group.commands.map(ref=>{
      const command=this.command(ref.command);
      if(!command?.visible)return 0;
      if(command.kind==='select')return 154;
      const presentation=this.presentationClass(ref.presentation,ribbon.mode);
      if(presentation==='is-large')return 78;
      if(presentation==='is-compact')return 38;
      return Math.max(62,34+(command.label?.length||0)*6);
    });
    return Math.max(54,commandWidths.reduce((sum,width)=>sum+width,0)+Math.max(0,commandWidths.length-1)*3+14);
  }

  private setOverflow(next:Set<string>):void {
    const current=this.overflowGroupIds();
    if(current.size===next.size&&[...next].every(id=>current.has(id)))return;
    this.overflowGroupIds.set(next);
  }
}
