import { AfterViewChecked, Component, ElementRef, HostListener, computed, effect, signal, ChangeDetectionStrategy } from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { NelviWebSocketService } from '../../core/nelvi-websocket.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviDialogService, type NelviPickedFile } from './nelvi-dialog.service';

@Component({
  selector: 'nelvi-dialog-host',
  standalone: true,
  imports: [NelviIconComponent, NgTemplateOutlet],
  templateUrl: './nelvi-dialog.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl: './nelvi-dialog.component.scss'
})
export class NelviDialogComponent implements AfterViewChecked {
  private focusedId = 0;
  readonly location=signal<{scope:'user'|'shared'|'external'|'storage-group';path:string;folderId?:string;sourceId?:string;label:string}>({scope:'user',path:'/',label:'Meine Dateien'});
  readonly history=signal<Array<{scope:'user'|'shared'|'external'|'storage-group';path:string;folderId?:string;sourceId?:string;label:string}>>([]);
  readonly forwardHistory=signal<Array<{scope:'user'|'shared'|'external'|'storage-group';path:string;folderId?:string;sourceId?:string;label:string}>>([]);
  readonly items=signal<readonly NelviPickedFile[]>([]);
  readonly externalRoots=signal<readonly {scope:'external'|'storage-group';sourceId:string;label:string}[]>([]);
  readonly selected=signal<readonly NelviPickedFile[]>([]);
  readonly loading=signal(false);
  readonly error=signal('');
  readonly search=signal('');
  readonly view=signal<'list'|'columns'>('list');
  readonly filtered=computed(()=>this.items().filter(item=>item.name.toLowerCase().includes(this.search().toLowerCase())));
  private sequence=0;
  private lastIndex=-1;
  private previousFileRequestId=0;


  constructor(readonly dialog: NelviDialogService, private readonly host: ElementRef<HTMLElement>, private readonly ws:NelviWebSocketService) {
    effect(()=>{
      const active=this.dialog.current();
      if(active?.kind==='file-picker' && active.id!==this.previousFileRequestId){
        this.previousFileRequestId=active.id;
        queueMicrotask(()=>{
          if(this.dialog.current()?.id===active.id){this.history.set([]);this.forwardHistory.set([]);this.selected.set([]);this.search.set('');void this.loadRoots();void this.navigate({scope:'user',path:'/',label:'Meine Dateien'},false);}
        });
      }
      if(!active){this.sequence++;this.previousFileRequestId=0;}
    });
  }

  async navigate(location:{scope:'user'|'shared'|'external'|'storage-group';path:string;folderId?:string;sourceId?:string;label:string},remember=true):Promise<void>{
    if(remember){this.history.update(values=>[...values.slice(-40),this.location()]);this.forwardHistory.set([]);}
    this.location.set(location);this.selected.set([]);this.lastIndex=-1;this.search.set('');
    const sequence=++this.sequence;
    this.loading.set(true);this.error.set('');this.items.set([]);
    try{
      const response=location.folderId
        ? await this.ws.request<{items?:NelviPickedFile[]}>('files.shared.children',{folderId:location.folderId})
        : await this.ws.request<{items?:NelviPickedFile[]}>('files.list',{
            scope:location.scope,
            path:location.path,
            ...(location.scope==='shared'?{view:'with-me'}:{}),
            ...(location.scope==='external'||location.scope==='storage-group'?{sourceId:location.sourceId}:{})
          });
      if(sequence!==this.sequence || this.dialog.current()?.kind!=='file-picker')return;
      this.items.set((response.items||[]).filter(item=>!!item.id&&(item.kind==='file'||item.kind==='folder'))
        .sort((a,b)=>Number(b.kind==='folder')-Number(a.kind==='folder')||a.name.localeCompare(b.name)));
    }catch(error){if(sequence===this.sequence)this.error.set(error instanceof Error?error.message:String(error));}
    finally{if(sequence===this.sequence)this.loading.set(false);}
  }
  private async loadRoots():Promise<void>{
    try{
      const response=await this.ws.request<{items?:Array<{scope:string;sourceId?:string;label:string}>}>('files.roots',{});
      if(this.dialog.current()?.kind==='file-picker')this.externalRoots.set((response.items||[]).filter(item=>(item.scope==='external'||item.scope==='storage-group')&&!!item.sourceId).map(item=>({scope:item.scope as 'external'|'storage-group',sourceId:item.sourceId!,label:item.label})));
    }catch{this.externalRoots.set([]);}
  }
  openExternalRoot(root:{scope:'external'|'storage-group';sourceId:string;label:string}):void{void this.navigate({scope:root.scope,sourceId:root.sourceId,path:'/',label:root.label});}
  async back():Promise<void>{const values=this.history();if(!values.length)return;const previous=values.at(-1)!;this.history.set(values.slice(0,-1));this.forwardHistory.update(items=>[...items.slice(-40),this.location()]);await this.navigate(previous,false);}
  async forward():Promise<void>{const values=this.forwardHistory();if(!values.length)return;const next=values.at(-1)!;this.forwardHistory.set(values.slice(0,-1));this.history.update(items=>[...items.slice(-40),this.location()]);await this.navigate(next,false);}
  root(scope:'user'|'shared'):void{void this.navigate({scope,path:'/',label:scope==='user'?'Meine Dateien':'Mit mir geteilt'});}
  parent():void{
    const place=this.location();
    if(place.scope==='external'&&place.path==='/'){void this.back();return;}
    if(place.folderId){void this.back();return;}
    const path=place.path.slice(0,place.path.lastIndexOf('/'))||'/';
    void this.navigate({...place,path,label:path==='/'?(place.scope==='user'?'Meine Dateien':place.scope==='shared'?'Mit mir geteilt':place.label):path.split('/').at(-1)!});
  }
  canSelect(item:NelviPickedFile):boolean{
    const options=this.dialog.current()?.file;
    if(!options || options.kind!=='mixed'&&options.kind!==item.kind)return false;
    if(item.kind==='folder'||!options.accept.length)return true;
    const name=item.name.toLowerCase(),mime=String(item.mime||'').toLowerCase();
    return options.accept.some(filter=>filter.startsWith('.')?name.endsWith(filter):filter.endsWith('/*')?mime.startsWith(filter.slice(0,-1)):mime===filter);
  }
  selectFile(item:NelviPickedFile,event:MouseEvent,index:number):void{
    if(!this.canSelect(item))return;
    const multiple=this.dialog.current()?.file?.multiple;
    if(multiple&&event.shiftKey&&this.lastIndex>=0){
      const range=this.filtered().slice(Math.min(this.lastIndex,index),Math.max(this.lastIndex,index)+1).filter(entry=>this.canSelect(entry));
      this.selected.set([...new Map([...this.selected(),...range].map(entry=>[entry.id,entry])).values()].slice(0,100));
    }else if(multiple&&(event.metaKey||event.ctrlKey))this.selected.update(items=>items.some(entry=>entry.id===item.id)?items.filter(entry=>entry.id!==item.id):[...items,item].slice(0,100));
    else this.selected.set([item]);
    this.lastIndex=index;
  }
  activateFile(item:NelviPickedFile):void{
    if(item.kind==='folder'){
      const old=this.location();
      if(old.scope==='storage-group' && 'storageSourceId' in item && typeof item.storageSourceId==='string'){void this.navigate({scope:'external',sourceId:item.storageSourceId,path:'/',label:item.name});return;}
      const path=old.path==='/'?'/'+item.name:old.path+'/'+item.name;
      void this.navigate({scope:old.scope,path,folderId:old.scope==='shared'?item.id:undefined,sourceId:old.sourceId,label:item.name});
    }else if(this.canSelect(item)){this.selected.set([item]);this.confirmFiles();}
  }
  confirmFiles():void{const items=this.selected();if(items.length&&items.every(item=>this.canSelect(item)))this.dialog.completeFileSelection(items);}
  chooseComputerFile(event:Event):void{
    const input=event.target as HTMLInputElement;
    const file=input.files?.[0];input.value='';
    if(!file)return;
    const options=this.dialog.current()?.file;
    if(options?.accept.length){
      const name=file.name.toLowerCase(),mime=file.type.toLowerCase();
      const accepted=options.accept.some(filter=>filter.startsWith('.')?name.endsWith(filter):filter.endsWith('/*')?mime.startsWith(filter.slice(0,-1)):mime===filter);
      if(!accepted){this.error.set('Dieser Dateityp ist nicht zulässig.');return;}
    }
    this.dialog.completeLocalUpload(file);
  }
  searchFiles(event:Event):void{this.search.set((event.target as HTMLInputElement).value);}
  filePath():string{return this.location().path||'/';}


  ngAfterViewChecked(): void {
    const item = this.dialog.current();
    if (!item || item.id === this.focusedId) return;
    this.focusedId = item.id;
    queueMicrotask(() => {
      const root = this.host.nativeElement;
      const preferred = item.kind === 'language-update' ? root.querySelector<HTMLElement>('.nelvi-modal') : item.kind === 'file-picker' ? root.querySelector<HTMLElement>('[data-dialog-file-search]') : item.tone === 'danger'
        ? root.querySelector<HTMLElement>('[data-dialog-cancel]')
        : root.querySelector<HTMLElement>('[data-dialog-primary-focus]');
      (preferred || root.querySelector<HTMLElement>('[data-dialog-focusable]'))?.focus({ preventScroll: true });
    });
  }

  cancelFromBackdrop(event: MouseEvent): void {
    if (event.target === event.currentTarget && this.dialog.current()?.kind !== 'message' && this.dialog.current()?.kind !== 'language-update') this.dialog.cancel();
  }

  choose(id: string): void { this.dialog.selectChoice(id); }

  @HostListener('document:keydown', ['$event'])
  keydown(event: KeyboardEvent): void {
    const item = this.dialog.current();
    if (!item) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      if(item.kind!=='language-update')this.dialog.cancel();
      else event.stopImmediatePropagation();
      return;
    }
    if (event.key === 'Tab') {
      this.trapTab(event);
      return;
    }
    if (item.kind==='file-picker' && event.key.toLowerCase()==='a' && (event.ctrlKey||event.metaKey) && item.file?.multiple && !(event.target instanceof HTMLInputElement)){event.preventDefault();this.selected.set(this.filtered().filter(row=>this.canSelect(row)).slice(0,100));return;}
    if (item.kind === 'choice' && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
      const choices = item.choices;
      if (!choices.length) return;
      event.preventDefault();
      const current = Math.max(0, choices.findIndex(choice => choice.id === item.selectedId));
      const delta = event.key === 'ArrowDown' ? 1 : -1;
      const next = (current + delta + choices.length) % choices.length;
      const id = choices[next].id;
      this.dialog.selectChoice(id);
      queueMicrotask(() => this.host.nativeElement.querySelector<HTMLElement>(`[data-dialog-choice="${CSS.escape(id)}"]`)?.focus({ preventScroll: true }));
    }
  }

  private trapTab(event: KeyboardEvent): void {
    const root = this.host.nativeElement.querySelector<HTMLElement>('.nelvi-modal');
    if (!root) return;
    const focusable = [...root.querySelectorAll<HTMLElement>('button:not(:disabled), [href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])')]
      .filter(element => !element.hasAttribute('hidden'));
    if (!focusable.length) {
      event.preventDefault();
      root.focus();
      return;
    }
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    const active = document.activeElement;
    if (event.shiftKey && active === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && active === last) {
      event.preventDefault();
      first.focus();
    }
  }
}
