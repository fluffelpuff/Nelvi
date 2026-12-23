import { Injectable } from '@angular/core';
import { NelviAppRuntimeService } from '../apps/runtime/nelvi-app-runtime.service';
import { NelviDialogService } from '../shell/dialog/nelvi-dialog.service';
import { NelviAppResourceManagerService, type NelviPreparedLocale } from './nelvi-app-resource-manager.service';
import { NelviLocaleService } from './nelvi-locale.service';
import { NelviRuntimeService } from './nelvi-runtime.service';

/** Coordinates a language change using the existing catalogue, resource cache,
 * modal host and app instances. No new transport, loader or UI runtime. */
@Injectable({ providedIn: 'root' })
export class NelviLanguageTransitionService {
  private readonly windows = new Map<string, () => Promise<void>>();
  private pending: Promise<void> | null = null;
  private updating = false;

  constructor(
    private readonly runtime: NelviRuntimeService,
    private readonly apps: NelviAppRuntimeService,
    private readonly resources: NelviAppResourceManagerService,
    private readonly dialogs: NelviDialogService,
    private readonly locale: NelviLocaleService
  ) {}

  get inProgress():boolean { return this.updating; }

  /** Register only mounted workspace windows; no hidden or closed apps are run. */
  registerWindow(windowId:string, relocalize:()=>Promise<void>):()=>void {
    this.windows.set(windowId,relocalize);
    return ()=>{ if(this.windows.get(windowId)===relocalize)this.windows.delete(windowId); };
  }

  async apply(preference:string, resolved:string, available?:readonly string[]):Promise<void> {
    if(!this.runtime.authenticated()){
      this.locale.apply(preference,resolved,available);
      return;
    }
    if(this.pending) return this.pending;
    // A preference update which resolves to the same effective language must
    // not fetch any package, reinitialize apps, or display the progress dialog.
    if(this.locale.canonical(resolved)===this.locale.resolved()){
      this.locale.apply(preference,resolved,available);
      return;
    }
    const operation = this.perform(preference,resolved,available);
    this.pending=operation;
    try{await operation;}finally{if(this.pending===operation)this.pending=null;}
  }

  private async perform(preference:string,resolved:string,available?:readonly string[]):Promise<void> {
    const identity=[this.runtime.user()?.id,this.runtime.organization()?.id];
    const target=this.locale.canonical(resolved);
    // Snapshot the already authorized app catalog; no additional catalog RPC.
    const apps=this.apps.apps().filter(app=>app.sourceKind==='nar');
    const dialogId=this.dialogs.beginLanguageUpdate(apps.length);
    this.updating=true;
    let committed=false;
    try{
      for(;;){
        try{
          this.assertIdentity(identity);
          if(!committed){
            const staged:NelviPreparedLocale[]=[];
            for(const app of apps){
              staged.push(await this.resources.prepareLocale(app.id,target));
              this.assertIdentity(identity);
              this.dialogs.updateLanguageProgress(dialogId,staged.length,apps.length,this.locale.t('language.loading'));
            }
            this.resources.commitPreparedLocales(staged);
            committed=true;
            this.locale.apply(preference,target,available);
          }
          this.dialogs.updateLanguageProgress(dialogId,apps.length,apps.length,this.locale.t('language.applying'));
          // Wait for mounted windows' existing relocalization routines (including
          // the locale event of the program) to finish before dismissing the modal.
          await Promise.all([...this.windows.values()].map(update=>update()));
          this.assertIdentity(identity);
          await this.apps.refresh();
          this.assertIdentity(identity);
          this.dialogs.completeLanguageUpdate(dialogId);
          return;
        }catch(error){
          this.assertIdentity(identity);
          const message=error instanceof Error?error.message:String(error);
          await this.dialogs.awaitLanguageRetry(dialogId,message);
          // On a transient download error, prepare every app again; after a
          // committed change, only retry rendering and catalogue refresh.
        }
      }
    }finally{
      this.updating=false;
      // A revoked session must not leave a modal pinned over the next login.
      if (!this.runtime.authenticated() || this.runtime.user()?.id!==identity[0] || this.runtime.organization()?.id!==identity[1]) {
        this.dialogs.completeLanguageUpdate(dialogId);
      }
    }
  }

  private assertIdentity(identity:readonly (string|undefined)[]):void {
    if(!this.runtime.authenticated()||this.runtime.user()?.id!==identity[0]||this.runtime.organization()?.id!==identity[1]) {
      throw new Error('Workspace identity changed during language update');
    }
  }
}
