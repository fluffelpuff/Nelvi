import { Component, OnDestroy, OnInit, ChangeDetectionStrategy } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';

@Component({
  selector:'nelvi-boot-screen',
  standalone:true,
  imports:[FormsModule,NelviIconComponent],
  templateUrl:'./nelvi-boot-screen.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl:'./nelvi-boot-screen.component.scss'
})
export class NelviBootScreenComponent implements OnInit, OnDestroy{
  readonly unencryptedConnection = globalThis.location?.protocol === 'http:';
  username='';
  password='';
  setupUsername='admin';
  setupDisplayName='Administrator';
  setupPassword='';
  setupPasswordConfirm='';
  submitting=false;
  formError='';
  reconnecting=false;
  refreshingSessions=false;
  private restoreRefreshTimer: ReturnType<typeof setInterval> | null = null;

  constructor(readonly runtime:NelviRuntimeService){}

  ngOnInit():void{
    // A locked session becomes available after its server lease expires;
    // poll only while the restore picker is visible, not on the desktop.
    this.restoreRefreshTimer=setInterval(()=>{
      if(!this.submitting && !this.refreshingSessions && this.runtime.workspaceRestoreSelectionRequired() && this.runtime.websocket.state()==='connected'){
        void this.refreshWorkspaceSessions(true);
      }
    },30_000);
  }

  ngOnDestroy():void{
    if(this.restoreRefreshTimer!==null)clearInterval(this.restoreRefreshTimer);
    this.restoreRefreshTimer=null;
  }

  loginWithProvider(providerId:string):void {
    if (!/^[a-z0-9_-]{1,48}$/.test(providerId)) return;
    // Always use a same-origin relative OAuth entry point. No tokens or
    // arbitrary callback URLs originate in the browser.
    window.location.assign('/_nelvi/oauth/start?provider=' + encodeURIComponent(providerId));
  }

  async refreshWorkspaceSessions(silent=false):Promise<void>{
    if(this.refreshingSessions || this.submitting || !this.runtime.workspaceRestoreSelectionRequired())return;
    this.refreshingSessions=true;
    if(!silent)this.formError='';
    try{await this.runtime.refreshWorkspaceRestoreOptions()}
    catch(e){if(!silent)this.formError=this.message(e,this.runtime.locale.t('errors.sessionRefresh'))}
    finally{this.refreshingSessions=false}
  }


  passwordLongEnough():boolean{return this.setupPassword.length>=10}
  passwordsMatch():boolean{return !!this.setupPassword&&this.setupPassword===this.setupPasswordConfirm}

  async login():Promise<void>{
    if(!this.username.trim()||!this.password||this.submitting)return;
    this.submitting=true;this.formError='';
    try{await this.runtime.login(this.username.trim(),this.password)}
    catch(e){this.formError=this.message(e,this.runtime.locale.t('errors.loginFailed'))}
    finally{this.submitting=false}
  }

  setupOrganizationName = "";
  setupToken = "";

  async completeSetup():Promise<void>{
    if(this.submitting)return;
    const u=this.setupUsername.trim(),d=this.setupDisplayName.trim();
    if(!u){this.formError=this.runtime.locale.t('boot.usernameRequired');return}
    if(this.setupPassword.length<10){this.formError=this.runtime.locale.t('errors.passwordMin');return}
    if(this.runtime.setupOrganizationRequired() && !this.setupOrganizationName.trim()){this.formError=this.runtime.locale.t('errors.primaryOrganizationRequired');return}
    if(this.runtime.setupTokenRequired() && !this.setupToken.trim()){this.formError=this.runtime.locale.t('errors.setupTokenRequired');return}
    if(this.setupPassword!==this.setupPasswordConfirm){this.formError=this.runtime.locale.t('errors.passwordMismatch');return}
    this.submitting=true;this.formError='';
    try{await this.runtime.completeSetup(u,d,this.setupPassword,this.setupOrganizationName.trim(),this.setupToken.trim())}
    catch(e){this.formError=this.message(e,this.runtime.locale.t('errors.setupFailed'))}
    finally{this.submitting=false}
  }

  async selectOrganization(id:string):Promise<void>{
    if(!id||this.submitting)return;
    this.submitting=true;this.formError='';
    try{await this.runtime.selectOrganization(id)}
    catch(e){this.formError=this.message(e,this.runtime.locale.t('errors.organizationOpen'))}
    finally{this.submitting=false}
  }


  async continueWorkspace(id:string):Promise<void>{
    if(!id||this.submitting)return;
    this.submitting=true;this.formError='';
    try{await this.runtime.continueWorkspaceSession(id)}
    catch(e){this.formError=this.message(e,this.runtime.locale.t('errors.sessionRestore'))}
    finally{this.submitting=false}
  }

  async takeoverWorkspace(id:string):Promise<void>{
    if(!id||this.submitting)return;
    this.submitting=true;this.formError='';
    try{await this.runtime.takeoverWorkspaceSession(id)}
    catch(e){this.formError=this.message(e,this.runtime.locale.t('errors.sessionRestore'))}
    finally{this.submitting=false}
  }

  async startNewWorkspace():Promise<void>{
    if(this.submitting)return;
    this.submitting=true;this.formError='';
    try{await this.runtime.startNewWorkspaceSession()}
    catch(e){this.formError=this.message(e,this.runtime.locale.t('errors.newSession'))}
    finally{this.submitting=false}
  }

  workspaceUpdatedLabel(value:string):string{
    const date=new Date(value);
    if(Number.isNaN(date.getTime()))return this.runtime.locale.t('boot.unknownTime');
    return this.runtime.locale.formatDateTime(date);
  }

  async reconnect():Promise<void>{
    if(this.reconnecting)return;
    this.reconnecting=true;this.formError='';
    try{await this.runtime.retryWorkspaceConnection()}
    catch(e){this.formError=this.message(e,this.runtime.locale.t('errors.stillUnavailable'))}
    finally{this.reconnecting=false}
  }

  private message(error:unknown,fallback:string):string{
    const value=error instanceof Error?error.message:String(error||'');
    return value.trim()||fallback;
  }
}
