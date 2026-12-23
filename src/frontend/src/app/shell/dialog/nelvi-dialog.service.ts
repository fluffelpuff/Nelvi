import { Injectable, Injector, TemplateRef, effect, signal } from '@angular/core';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';

export type NelviDialogTone = 'default' | 'danger';
export type NelviDialogKind = 'confirm' | 'choice' | 'message' | 'file-picker' | 'app' | 'language-update';
export type NelviFileSelectionKind = 'file' | 'folder' | 'mixed';
export interface NelviFileDialogOptions {
  kind?: NelviFileSelectionKind;
  multiple?: boolean;
  accept?: readonly string[];
  title?: string;
}
export interface NelviPickedFile {
  id: string;
  storageSourceId?: string;
  name: string;
  kind: 'file' | 'folder';
  scope: string;
  path: string;
  parentPath: string;
  mime?: string;
  size?: number;
  version?: number;
}
export type NelviUploadChoice = {source:'computer';file:File} | {source:'nelvi';file:NelviPickedFile};
export interface NelviFileDialogRequest {
  kind: NelviFileSelectionKind;
  multiple: boolean;
  accept: readonly string[];
  organizationId: string;
  ownerWindowId: string;
  upload: boolean;
}
export interface NelviAppDialogContent {
  ownerWindowId: string;
  dialogId: string;
  template: TemplateRef<unknown>;
  actionsTemplate?: TemplateRef<unknown>;
  onClose: () => void;
}

export interface NelviDialogChoice {
  id: string;
  label: string;
  description?: string;
}

export interface NelviDialogRequest {
  id: number;
  kind: NelviDialogKind;
  title: string;
  message: string;
  confirmLabel: string;
  cancelLabel: string;
  tone: NelviDialogTone;
  choices: readonly NelviDialogChoice[];
  selectedId: string;
  returnFocus: HTMLElement | null;
  resolve: (value: boolean | string | readonly NelviPickedFile[] | NelviUploadChoice | null) => void;
  file?: NelviFileDialogRequest;
  app?: NelviAppDialogContent;
  languageUpdate?: { done:number; total:number; phase:string; error:string };
}

export interface NelviConfirmOptions {
  tone?: NelviDialogTone;
  confirmLabel?: string;
  cancelLabel?: string;
}

export interface NelviChoiceOptions extends NelviConfirmOptions {
  selectedId?: string;
}

@Injectable({ providedIn: 'root' })
export class NelviDialogService {
  readonly current = signal<NelviDialogRequest | null>(null);
  private seq = 0;
  private fileGuardInstalled = false;
  private suspendedApp: NelviDialogRequest | null = null;
  private languageRetry: (() => void) | null = null;

  // The runtime depends on the destructive-action guard, which itself uses this
  // dialog service. Never request the runtime while constructing the dialog
  // service: Angular would encounter a circular DI chain (NG0200).
  constructor(private readonly locale:NelviLocaleService, private readonly injector:Injector) {}

  /** Every file request is hosted by the existing Shell dialog. Apps cannot open browser file inputs. */
  pickFiles(options: NelviFileDialogOptions = {}, ownerWindowId = ''): Promise<readonly NelviPickedFile[] | null> {
    return this.requestFileDialog(options, ownerWindowId, false).then(value => Array.isArray(value) ? value as readonly NelviPickedFile[] : null);
  }

  /** Upload selection begins in the Shell; choosing the local computer is an explicit user action. */
  pickUploadFile(options: NelviFileDialogOptions = {}, ownerWindowId = ''): Promise<NelviUploadChoice | null> {
    return this.requestFileDialog({...options, kind:'file', multiple:false}, ownerWindowId, true).then(value => {
      if (Array.isArray(value)) return value[0] ? {source:'nelvi' as const,file:value[0]} : null;
      return value && typeof value === 'object' && 'source' in value ? value as NelviUploadChoice : null;
    });
  }

  private requestFileDialog(options: NelviFileDialogOptions, ownerWindowId: string, upload: boolean): Promise<readonly NelviPickedFile[] | NelviUploadChoice | null> {
    // File selection is a post-login action; resolve runtime only when invoked,
    // not during Workspace bootstrap / destructive-action initialization.
    const runtime = this.injector.get(NelviRuntimeService);
    if (!runtime.authenticated() || !runtime.organization()?.id || !runtime.can('nelvi.files.use'))
      return Promise.reject(new Error('Keine Berechtigung zur Dateiauswahl.'));
    const current=this.current();
    if (current && !(current.kind==='app' && current.app?.ownerWindowId===ownerWindowId)) return Promise.reject(new Error('Ein Systemdialog ist bereits geöffnet.'));
    const kind = options.kind ?? 'file';
    if (!['file','folder','mixed'].includes(kind)) return Promise.reject(new Error('Ungültiger Auswahlmodus.'));
    const accept = Array.isArray(options.accept) ? options.accept.slice(0,50).map(x=>String(x).trim().toLowerCase()) : [];
    if (accept.some(value => !/^(?:\.[a-z0-9]{1,16}|[a-z0-9.+-]{1,80}\/(?:[a-z0-9.+-]{1,80}|\*))$/.test(value)))
      return Promise.reject(new Error('Ungültiger Dateitypfilter.'));
    // Install the session/tenant revocation guard only after the runtime is
    // fully constructed. Keep it on the existing root dialog service.
    if (!this.fileGuardInstalled) {
      this.fileGuardInstalled = true;
      effect(() => {
        const request = this.current();
        if (request?.kind === 'file-picker' &&
            (!runtime.authenticated() || runtime.organization()?.id !== request.file?.organizationId)) this.cancel();
      }, { injector: this.injector });
    }
    return new Promise(resolve => this.open({
      kind:'file-picker', title:String(options.title || 'Öffnen').slice(0,100), message:'',
      confirmLabel:this.locale.t('common.select'), cancelLabel:this.locale.t('common.cancel'),
      tone:'default',choices:[],selectedId:'',
      file:{kind,multiple:options.multiple===true,accept,organizationId:runtime.organization()!.id,ownerWindowId,upload},
      resolve:value=>resolve(Array.isArray(value) || (value && typeof value==='object' && 'source' in value) ? value as readonly NelviPickedFile[] | NelviUploadChoice : null)
    }));
  }

  completeFileSelection(items:readonly NelviPickedFile[]):void {
    const request=this.current(); const options=request?.file;
    if (!options || request?.kind!=='file-picker' || !items.length || items.length>100 || (!options.multiple && items.length!==1))return;
    if (new Set(items.map(item=>item.id)).size!==items.length)return;
    if (items.some(item=>!item.id || !['file','folder'].includes(item.kind) || options.kind!=='mixed' && item.kind!==options.kind ||
       item.kind==='file' && options.accept.length && !options.accept.some(filter=>{
         const mime=(item.mime||'').toLowerCase(),name=item.name.toLowerCase();
         return filter.startsWith('.')?name.endsWith(filter):filter.endsWith('/*')?mime.startsWith(filter.slice(0,-1)):mime===filter;
       })))return;
    this.answer(items.map(item=>({...item})));
  }

  completeLocalUpload(file:File):void {
    const active=this.current();const options=active?.file;
    if(active?.kind!=='file-picker' || !options?.upload || !file.name)return;
    const name=file.name.toLowerCase(),mime=file.type.toLowerCase();
    if(options.accept.length && !options.accept.some(filter=>filter.startsWith('.')?name.endsWith(filter):filter.endsWith('/*')?mime.startsWith(filter.slice(0,-1)):mime===filter))return;
    this.answer({source:'computer',file});
  }

  /** Dialogs of apps use the same Shell host as confirmations and file selection. */
  showAppDialog(content:NelviAppDialogContent,title:string,closeLabel:string):void {
    const current=this.current();
    if(current?.kind==='app' && current.app?.ownerWindowId===content.ownerWindowId && current.app.dialogId===content.dialogId){
      if(current.app.template!==content.template || current.app.actionsTemplate!==content.actionsTemplate)this.current.set({...current,app:content});
      return;
    }
    if(current)return; // never cover an active system privilege/confirmation dialog
    this.open({kind:'app',title,message:'',confirmLabel:'',cancelLabel:closeLabel,tone:'default',choices:[],selectedId:'',app:content,resolve:()=>{}});
  }
  closeAppDialog(ownerWindowId:string,dialogId?:string):void {
    const current=this.current();
    if(current?.kind==='app'&&current.app?.ownerWindowId===ownerWindowId && (!dialogId||current.app.dialogId===dialogId))this.answer(null);
    const suspended=this.suspendedApp;
    if(suspended?.app?.ownerWindowId===ownerWindowId && (!dialogId||suspended.app.dialogId===dialogId)){
      this.suspendedApp=null;suspended.app.onClose();suspended.resolve(null);
    }
  }
  cancelForWindow(windowId:string):void {
    const current=this.current();
    if(current?.file?.ownerWindowId===windowId)this.cancel();
    if(current?.app?.ownerWindowId===windowId)this.closeAppDialog(windowId);
  }

  confirm(title: string, message: string, confirmLabel?: string, cancelLabel?: string, tone: NelviDialogTone = 'default'): Promise<boolean> {
    return new Promise(resolve => {
      this.open({
        kind: 'confirm', title, message, confirmLabel:confirmLabel || this.locale.t('common.confirm'), cancelLabel:cancelLabel || this.locale.t('common.cancel'), tone,
        choices: [], selectedId: '',
        resolve: value => resolve(value === true)
      });
    });
  }

  confirmWithOptions(title: string, message: string, options: NelviConfirmOptions = {}): Promise<boolean> {
    return this.confirm(title, message, options.confirmLabel, options.cancelLabel, options.tone || 'default');
  }

  /** Show a system-level message with an explicit primary action (for example Retry) and a secondary close action. */
  message(title: string, message: string, primaryLabel: string, secondaryLabel: string, tone: NelviDialogTone = 'danger'): Promise<boolean> {
    return new Promise(resolve => {
      this.open({
        kind: 'message', title, message,
        confirmLabel: primaryLabel || this.locale.t('common.confirm'),
        cancelLabel: secondaryLabel || this.locale.t('common.close'),
        tone, choices: [], selectedId: '',
        resolve: value => resolve(value === true)
      });
    });
  }

  choose(title: string, message: string, choices: readonly NelviDialogChoice[], options: NelviChoiceOptions = {}): Promise<string | null> {
    return new Promise(resolve => {
      const selectedId = options.selectedId && choices.some(choice => choice.id === options.selectedId)
        ? options.selectedId
        : (choices[0]?.id || '');
      this.open({
        kind: 'choice', title, message,
        confirmLabel: options.confirmLabel || this.locale.t('common.select'),
        cancelLabel: options.cancelLabel || this.locale.t('common.cancel'),
        tone: options.tone || 'default', choices, selectedId,
        resolve: value => resolve(typeof value === 'string' ? value : null)
      });
    });
  }

  /** A non-dismissible system operation hosted by the existing modal, never by
   * a new browser window or a second overlay implementation. */
  beginLanguageUpdate(total:number):number {
    if (this.current()?.kind === 'language-update') throw new Error('Language update already active');
    this.open({ kind:'language-update', title:this.locale.t('language.updateTitle'),
      message:this.locale.t('language.updateMessage'),confirmLabel:'',cancelLabel:'',tone:'default',
      choices:[],selectedId:'', languageUpdate:{done:0,total,phase:this.locale.t('language.loading'),error:''},
      resolve:()=>{} });
    return this.current()!.id;
  }

  updateLanguageProgress(id:number,done:number,total:number,phase:string):void {
    const current=this.current();
    if (current?.kind !== 'language-update' || current.id !== id) return;
    this.current.set({...current,languageUpdate:{done,total,phase,error:''}});
  }

  /** The only action on failure is Retry; there is deliberately no close. */
  awaitLanguageRetry(id:number,error:string):Promise<void> {
    const current=this.current();
    if (current?.kind !== 'language-update' || current.id !== id) return Promise.reject(new Error('Language update interrupted'));
    this.current.set({...current, languageUpdate:{...(current.languageUpdate!),error}});
    return new Promise(resolve=>{this.languageRetry=resolve;});
  }

  retryLabel():string { return this.locale.t('language.retry'); }

  retryLanguageUpdate():void {
    const current=this.current();
    if (current?.kind !== 'language-update' || !current.languageUpdate?.error) return;
    const retry=this.languageRetry;
    this.languageRetry=null;
    if (retry) retry();
  }

  completeLanguageUpdate(id:number):void {
    if (this.current()?.kind !== 'language-update' || this.current()?.id !== id) return;
    this.languageRetry=null;
    this.answerInternal(true);
  }

  selectChoice(id: string): void {
    const item = this.current();
    if (!item || item.kind !== 'choice' || !item.choices.some(choice => choice.id === id)) return;
    this.current.set({ ...item, selectedId: id });
  }

  confirmCurrent(): void {
    const item = this.current();
    if (!item) return;
    if (item.kind === 'choice') {
      if (!item.selectedId) return;
      this.answer(item.selectedId);
      return;
    }
    if(item.kind==='file-picker'||item.kind==='app'||item.kind==='language-update')return;
    this.answer(true);
  }

  cancel(): void { if(this.current()?.kind!=='language-update')this.answer(null); }

  answer(value: boolean | string | readonly NelviPickedFile[] | NelviUploadChoice | null): void {
    if(this.current()?.kind==='language-update')return;
    this.answerInternal(value);
  }

  private answerInternal(value: boolean | string | readonly NelviPickedFile[] | NelviUploadChoice | null): void {
    const item = this.current();
    if (!item) return;
    const restore=item.kind==='file-picker'?this.suspendedApp:null;
    if(item.kind==='file-picker')this.suspendedApp=null;
    this.current.set(restore);
    if(item.kind==='app')item.app?.onClose();
    item.resolve(value);
    const target = item.returnFocus;
    window.setTimeout(() => {
      if (target?.isConnected) target.focus({ preventScroll: true });
    }, 0);
  }

  private open(request: Omit<NelviDialogRequest, 'id' | 'returnFocus'>): void {
    const previous = this.current();
    if (previous) {
      if(previous.kind==='language-update')throw new Error('Language update in progress');
      if(previous.kind==='app' && request.kind==='file-picker' && request.file?.ownerWindowId===previous.app?.ownerWindowId){
        this.suspendedApp=previous;
      }else{if(previous.kind==='app')previous.app?.onClose();previous.resolve(null);}
    }
    const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    this.current.set({ ...request, id: ++this.seq, returnFocus: active });
  }
}
