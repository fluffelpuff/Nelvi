import { ChangeDetectionStrategy, Component, Input, OnChanges, OnDestroy, signal } from '@angular/core';
import { ComposeGuestAppComponent, type ComposeGuestApp } from './compose-guest-app.component';
import { ComposeEntityFormComponent, type ComposeEntityForm } from './compose-entity-form.component';
import { ComposeEntityCollectionComponent, type ComposeEntityCollection } from './compose-entity-collection.component';
import { composeGrantTimeRemaining } from './compose-native-grant-expiry';
import { ComposeVisitorSlotLease } from './compose-visitor-slot-lease';
import { composeProgram } from './compose-program';

interface ComposeAppView {readonly title?:unknown;readonly program?:unknown;readonly mode?:unknown;readonly expiresAt?:unknown}
/** The app in an answer of the Core, or null if the answer is not one. */
function composeApp(view:ComposeAppView,mode:string):ComposeGuestApp|null {
  const program=composeProgram(view.program);
  return view.mode===mode&&program&&typeof view.title==='string'&&view.title.length<=160 ? {program,title:view.title,parameters:{}} : null;
}
// Distinguishes the form fields of several apps on one page; never an authorization token.
let nextComposeAppMountInstance = 0;

/**
 * Place of an app on a published page. No frames, ever. HTTP 401 only proves that the place
 * exists. A guest gets a short-lived answer with the signed program, which runs without any
 * Core method. After a separate sign-in, a visitor's program may use the entities of its app;
 * the Core decides about every call.
 */
@Component({
  selector: 'nelvi-compose-app-mount',
  standalone: true,
  imports: [ComposeGuestAppComponent, ComposeEntityFormComponent, ComposeEntityCollectionComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: {'[class.full-page]': "display === 'page'"},
  template: `@if (state() === 'guest-view' && guestView(); as guest) {
    @defer (on immediate) {
      <nelvi-compose-guest-app [app]="guest" [request]="visitorActive() ? visitorRequest : null" />
    } @placeholder {
      <div class="app-slot" role="status">App wird geladen …</div>
    }
    @if (entityCollection && visitorActive()) {
      <nelvi-compose-entity-collection [config]="entityCollection" [active]="visitorActive()" [coreRequest]="visitorRequest" />
    }
    @if (entityForm && visitorActive()) {
      <nelvi-compose-entity-form [config]="entityForm" [active]="visitorActive()" [coreRequest]="visitorRequest" />
    }
    @if (newRecoveryCode()) { <p class="recovery-notice" role="status">Wiederherstellungscode (nur jetzt sichtbar): <strong>{{ newRecoveryCode() }}</strong> Bitte sicher aufbewahren.</p> }
    @if (visitorPermitted()) {
      <div class="visitor-session-controls">
        @if (visitorActive()) { <button class="visitor-button visitor-button-subtle" type="button" (click)="logout()">Abmelden</button> }
        @else { <button class="visitor-button visitor-button-subtle" type="button" (click)="showLogin()">Anmelden oder registrieren</button> }
      </div>
    }
  } @else {
    <section class="app-slot" [class.full-page]="display === 'page'" [class.auth-slot]="state() === 'native-pending'" aria-live="polite">
      @if (state() === 'checking') {
        <div class="slot-feedback" role="status"><strong>Nelvi App</strong><p>App-Freigabe wird geprüft …</p></div>
      } @else if (state() === 'expired') {
        <div class="slot-feedback"><strong>Sitzung abgelaufen</strong><p>Bitte lade die App erneut, um eine neue Freigabe anzufordern.</p><button class="visitor-button visitor-button-primary" type="button" (click)="retry()">Erneut laden</button></div>
      } @else if (state() === 'native-pending' && visitorPermitted()) {
        <div class="visitor-auth">
          <header class="visitor-auth-header">
            <span class="visitor-eyebrow">Nelvi · Besucherzugang</span>
            <h2>{{ registrationMode() ? 'Konto erstellen' : 'Willkommen zurück' }}</h2>
            <p>{{ registrationMode() ? 'Registriere dich für diese Anwendung.' : 'Melde dich an, um diese Anwendung zu verwenden.' }}</p>
          </header>
          <form class="visitor-login" (submit)="$event.preventDefault(); submitCredentials(username.value, password.value)">
            <label [attr.for]="'compose-visitor-username-'+mountInstanceId">Benutzername</label>
            <input #username type="text" autocomplete="username" required maxlength="256" [id]="'compose-visitor-username-'+mountInstanceId" placeholder="Dein Benutzername" />
            <label [attr.for]="'compose-visitor-password-'+mountInstanceId">Passwort</label>
            <input #password type="password" [autocomplete]="registrationMode() ? 'new-password' : 'current-password'" required maxlength="4096" [id]="'compose-visitor-password-'+mountInstanceId" placeholder="Dein Passwort" />
            <button class="visitor-button visitor-button-primary" type="submit" [disabled]="loginBusy()">{{ registrationMode() ? 'Besucherkonto registrieren' : 'Anmelden' }}</button>
          </form>
          <div class="visitor-auth-links">
            @if (registrationMode()) {
              <button class="visitor-button visitor-button-link" type="button" (click)="registrationMode.set(false); recoveryMode.set(false)">Bereits registriert? Anmelden</button>
            } @else {
              <button class="visitor-button visitor-button-link" type="button" (click)="registrationMode.set(true); recoveryMode.set(false)">Neues Besucherkonto erstellen</button>
            }
            <button class="visitor-button visitor-button-link" type="button" (click)="recoveryMode.set(!recoveryMode())" [attr.aria-expanded]="recoveryMode()">{{ recoveryMode() ? 'Wiederherstellung schließen' : 'Passwort vergessen?' }}</button>
          </div>
          @if (guestConfigured()) { <button class="visitor-button visitor-button-secondary" type="button" (click)="retry()">Als Gast fortfahren</button> }
          @if (recoveryMode()) {
            <div class="recovery-panel" aria-label="Passwortwiederherstellung">
              <p>Benutzername und neues Passwort oben eingeben, anschließend den Wiederherstellungscode ergänzen.</p>
              <label [attr.for]="'compose-visitor-recovery-'+mountInstanceId">Wiederherstellungscode</label>
              <input #recoveryCode type="text" autocomplete="off" maxlength="128" [id]="'compose-visitor-recovery-'+mountInstanceId" placeholder="Wiederherstellungscode" />
              <button class="visitor-button visitor-button-secondary" type="button" [disabled]="loginBusy()" (click)="recover(username.value, password.value, recoveryCode.value)">Passwort mit Code zurücksetzen</button>
            </div>
          }
          @if (loginError()) { <p class="visitor-error" role="alert">{{ loginError() }}</p> }
          @if (newRecoveryCode()) { <p class="recovery-notice" role="status">Dein neuer Wiederherstellungscode (nur jetzt sichtbar): <strong>{{ newRecoveryCode() }}</strong> Bitte offline aufbewahren.</p> }
        </div>
      } @else {
        <div class="slot-feedback" role="status">
          <strong>App nicht verfügbar</strong>
          <p>{{ deniedMessage() }}</p>
          <button class="visitor-button visitor-button-secondary" type="button" (click)="retry()">Erneut prüfen</button>
        </div>
      }
    </section>
  }`,
  styles: [`
    :host{display:block;min-width:0;font-family:var(--compose-font,inherit);color:var(--compose-text,#1d2639)}
    :host(.full-page){display:flex;flex-direction:column;flex:1;min-height:70vh}
    .app-slot{box-sizing:border-box;display:flex;justify-content:center;align-items:center;min-height:155px;border:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 13%,transparent);border-radius:16px;padding:clamp(20px,4vw,36px);margin:24px 0;background:var(--compose-surface,#fff);color:var(--compose-text,#1d2639)}
    .app-slot.full-page{flex:1;min-height:70vh;border-radius:0;margin:0}
    .app-slot p{margin:0;font-size:14px;line-height:1.6;overflow-wrap:anywhere}
    .slot-feedback{display:grid;gap:12px;justify-items:start;max-width:54ch;width:100%}
    .slot-feedback strong{font-size:16px}
    .visitor-auth{width:min(100%,420px);margin:0 auto;display:grid;gap:20px}
    .visitor-auth-header{display:grid;gap:8px}
    .visitor-eyebrow{font-size:11px;font-weight:700;letter-spacing:.09em;text-transform:uppercase;color:var(--compose-accent,#2459b5)}
    .visitor-auth h2{margin:0;font-size:clamp(22px,3vw,28px);font-weight:700;letter-spacing:-.025em;line-height:1.2}
    .visitor-auth-header p{opacity:.75}
    .visitor-login,.recovery-panel{display:grid;gap:10px;min-width:0}
    .visitor-login label,.recovery-panel label{font-size:13px;font-weight:600;margin-top:5px}
    .visitor-login input,.recovery-panel input{box-sizing:border-box;display:block;width:100%;min-width:0;min-height:44px;border:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 22%,transparent);border-radius:10px;padding:10px 13px;color:var(--compose-text,#1d2639);background:var(--compose-surface,#fff);font:inherit;font-size:14px;transition:border-color .15s,box-shadow .15s}
    .visitor-login input:focus,.recovery-panel input:focus{outline:2px solid var(--compose-accent,#2459b5);outline-offset:2px;border-color:var(--compose-accent,#2459b5)}
    .visitor-button{box-sizing:border-box;appearance:none;display:inline-flex;justify-content:center;align-items:center;gap:8px;border-radius:10px;border:1px solid transparent;padding:10px 15px;min-height:40px;cursor:pointer;font:inherit;font-size:13px;font-weight:600;line-height:1.25;text-align:center;transition:background-color .15s,border-color .15s}
    .visitor-button:focus-visible{outline:2px solid var(--compose-accent,#2459b5);outline-offset:3px}
    .visitor-button:disabled{opacity:.55;cursor:wait}
    .visitor-button-primary{background:var(--compose-accent,#2459b5);color:white}
    .visitor-button-primary:hover:not(:disabled){filter:brightness(.92)}
    .visitor-button-secondary,.visitor-button-subtle{background:transparent;color:var(--compose-accent,#2459b5);border-color:color-mix(in srgb,var(--compose-accent,#2459b5) 35%,transparent)}
    .visitor-button-secondary:hover,.visitor-button-subtle:hover{background:color-mix(in srgb,var(--compose-accent,#2459b5) 8%,transparent)}
    .visitor-button-link{background:transparent;color:var(--compose-accent,#2459b5);padding:5px 4px;min-height:32px}
    .visitor-button-link:hover{text-decoration:underline}
    .visitor-login .visitor-button-primary{width:100%;margin-top:8px;min-height:44px}
    .visitor-auth-links{display:flex;flex-wrap:wrap;justify-content:space-between;gap:4px 12px}
    .recovery-panel{padding:16px;border:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 13%,transparent);border-radius:12px}
    .visitor-error{color:#b42335;font-weight:600}
    .recovery-notice{padding:12px;border-radius:10px;background:color-mix(in srgb,var(--compose-accent,#2459b5) 8%,transparent);overflow-wrap:anywhere}
    .visitor-session-controls{display:flex;justify-content:flex-end;gap:8px;margin:10px 0}
    @media(max-width:520px){.app-slot{padding:20px 16px;margin:12px 0}.visitor-auth-links{flex-direction:column;align-items:flex-start}}
    @media(prefers-reduced-motion:reduce){.visitor-button,.visitor-login input,.recovery-panel input{transition:none}}
  `]
})
export class ComposeAppMountComponent implements OnChanges, OnDestroy {
  @Input({required:true}) path = '';
  @Input({required:true}) slot = '';
  @Input() display: 'inline' | 'page' = 'inline';
  @Input() visitorEntry: 'login' | 'register' = 'login';
  @Input() entityForm: ComposeEntityForm | null = null;
  @Input() entityCollection: ComposeEntityCollection | null = null;
  readonly state=signal<'checking'|'native-pending'|'denied'|'expired'|'guest-view'>('checking');
  readonly visitorActive=signal(false);
  readonly registrationMode=signal(false);
  readonly recoveryMode=signal(false);
  readonly loginBusy=signal(false);
  readonly deniedMessage=signal('Diese App ist hier nicht zur Ausführung freigegeben.');
  readonly guestConfigured=signal(false);
  readonly visitorConfigured=signal(false);
  readonly loginError=signal('');
  readonly newRecoveryCode=signal('');
  readonly visitorRequest=(method:string,params:Record<string,unknown>):Promise<unknown>=>this.callVisitor(method,params);
  readonly guestView=signal<ComposeGuestApp|null>(null);
  readonly mountInstanceId = ++nextComposeAppMountInstance;
  private readonly visitorSlot = new ComposeVisitorSlotLease();
  private controller:AbortController|null=null;
  private expiryTimer: ReturnType<typeof setTimeout>|null=null;

  async ngOnChanges():Promise<void> {
    this.controller?.abort();
    this.revoke();
    const controller=new AbortController();this.controller=controller;
    this.state.set('checking');
    this.registrationMode.set(this.visitorEntry === 'register');
    this.recoveryMode.set(false);
    this.loginBusy.set(false);
    this.deniedMessage.set('Diese App ist hier nicht zur Ausführung freigegeben.');
    this.guestConfigured.set(false);
    this.visitorConfigured.set(false);
    this.loginError.set('');
    this.newRecoveryCode.set('');
    if (!this.path.startsWith('/')||!/^(?:0|[1-9][0-9]*)(?:\/(?:children|columns|0|[1-9][0-9]*))*$/.test(this.slot)) {
      this.state.set('denied');return;
    }
    try {
      const response=await fetch('/_nelvi/compose/app-mount.json?path='+encodeURIComponent(this.path)+'&slot='+encodeURIComponent(this.slot),{
        method:'GET',credentials:'omit',cache:'no-store',redirect:'error',signal:controller.signal,
        headers:{Accept:'application/json'}
      });
      if(controller.signal.aborted||this.controller!==controller)return;
      if(response.status!==401){this.state.set('denied');return;}
      // The public publication redacts app IDs and admission bits. These two
      // metadata hints come from the ACTIVE publication's exact slot, and are
      // never treated as Core execution grants.
      const admission=await response.json() as {guestConfigured?:unknown;visitorConfigured?:unknown};
      if(controller.signal.aborted||this.controller!==controller)return;
      if(typeof admission.guestConfigured!=='boolean'||typeof admission.visitorConfigured!=='boolean'){
        this.state.set('denied');return;
      }
      this.guestConfigured.set(admission.guestConfigured);
      this.visitorConfigured.set(admission.visitorConfigured);
      // Publication status is never a grant: only the Core's answer below contains a program.
      if(!this.guestConfigured()){
        this.state.set(this.visitorPermitted() ? 'native-pending' : 'denied');
        return;
      }
      const guestResponse=await fetch('/_nelvi/compose/guest-view.json?path='+encodeURIComponent(this.path)+'&slot='+encodeURIComponent(this.slot),{
        credentials:'omit',cache:'no-store',redirect:'error',signal:controller.signal,headers:{Accept:'application/json'}
      });
      if(controller.signal.aborted||this.controller!==controller)return;
      if(!guestResponse.ok){
        // Do not silently turn a failed anonymous grant into a login requirement.
        this.deniedMessage.set('Die Gastansicht wurde vom Nelvi Core nicht freigegeben. Prüfe die Gastfreigabe im veröffentlichten App-Block, die signierte App-Freigabe und die Organisationsberechtigung.');
        this.state.set('denied');
        return;
      }
      const view=await guestResponse.json() as ComposeAppView;
      if(controller.signal.aborted||this.controller!==controller)return;
      const guest=composeApp(view,'guest'),remaining=composeGrantTimeRemaining(view.expiresAt as string,Date.now());
      if(!guest||!remaining){this.state.set('denied');return;}
      this.show(guest,remaining,controller);
    } catch {
      if(!controller.signal.aborted&&this.controller===controller)this.state.set('denied');
    }
  }
  private show(app:ComposeGuestApp,remaining:number,controller:AbortController):void {
    this.guestView.set(app);
    this.state.set('guest-view');
    this.expiryTimer=setTimeout(()=>{
      if(this.controller!==controller)return;
      this.controller?.abort();this.revoke();this.state.set('expired');
    },remaining);
  }
  visitorPermitted():boolean {return this.visitorConfigured();}
  retry():void {void this.ngOnChanges();}
  submitCredentials(username:string,password:string):void {
    if(this.loginBusy())return;
    this.loginBusy.set(true);
    const controller=this.controller;
    void this.login(username,password,this.registrationMode()?'register':'login').finally(()=>{
      if(this.controller===controller && !controller?.signal.aborted)this.loginBusy.set(false);
    });
  }
  showLogin():void { if(this.state()==='guest-view' && !this.visitorActive() && this.visitorPermitted()){this.guestView.set(null);this.state.set('native-pending');} }
  logout():void { if(!this.visitorActive())return;this.revoke();void this.ngOnChanges(); }
  async register(username:string,password:string):Promise<void> {await this.login(username,password,'register');}
  async recover(username:string,password:string,recoveryCode:string):Promise<void> {
    const controller=this.controller;
    if(!controller||controller.signal.aborted||this.state()!=='native-pending')return;
    this.loginError.set('');this.newRecoveryCode.set('');
    try {
      const response=await fetch('/_nelvi/compose/visitor/recover',{
        method:'POST',credentials:'same-origin',cache:'no-store',redirect:'error',signal:controller.signal,
        headers:{'Content-Type':'application/json','X-Nelvi-Compose-Visitor':'1'},
        body:JSON.stringify({path:this.path,slot:this.slot,username,password,recoveryCode})
      });
      if(controller.signal.aborted||this.controller!==controller)return;
      if(!response.ok){this.loginError.set('Wiederherstellung fehlgeschlagen.');return;}
      const result=await response.json() as {recoveryCode?:unknown};
      if(controller.signal.aborted || this.controller!==controller || this.state()!=='native-pending')return;
      if(typeof result.recoveryCode!=='string'||!(/^[a-f0-9]{64}$/).test(result.recoveryCode))throw new Error('Invalid recovery response');
      this.newRecoveryCode.set(result.recoveryCode);
      this.loginError.set('Passwort zurückgesetzt. Bitte erneut anmelden.');
    }catch {if(!controller.signal.aborted&&this.controller===controller)this.loginError.set('Wiederherstellung fehlgeschlagen.');}
  }
  async login(username:string,password:string,action:'login'|'register'='login'):Promise<void> {
    const controller=this.controller;
    if(!controller||controller.signal.aborted||this.state()!=='native-pending')return;
    this.loginError.set('');this.newRecoveryCode.set('');
    try {
      const response=await fetch(action==='register'? '/_nelvi/compose/visitor/register' : '/_nelvi/compose/visitor/login',{
        method:'POST',credentials:'same-origin',cache:'no-store',redirect:'error',signal:controller.signal,
        headers:{'Content-Type':'application/json','X-Nelvi-Compose-Visitor':'1'},
        body:JSON.stringify({path:this.path,slot:this.slot,username,password,...(action==='register'?{displayName:username}:{})})
      });
      if(controller.signal.aborted||this.controller!==controller)return;
      if(!response.ok){this.loginError.set('Anmeldung oder App-Berechtigung fehlgeschlagen.');return;}
      const view=await response.json() as ComposeAppView&{recoveryCode?:unknown};
      if(controller.signal.aborted || this.controller!==controller || this.state()!=='native-pending')return;
      const app=composeApp(view,'authenticated-visitor'),remaining=composeGrantTimeRemaining(view.expiresAt as string,Date.now());
      if(!app||!remaining){this.loginError.set('Ungültige Antwort des Core.');return;}
      if(action==='register') {
        if(typeof view.recoveryCode!=='string'||!(/^[a-f0-9]{64}$/).test(view.recoveryCode)){this.loginError.set('Registrierungsantwort ungültig.');return;}
        this.newRecoveryCode.set(view.recoveryCode);
      }
      this.visitorSlot.activate(this.path,this.slot);
      this.visitorActive.set(true);
      this.show(app,remaining,controller);
    }catch{
      if(!controller.signal.aborted&&this.controller===controller)this.loginError.set('Verbindung zum Core fehlgeschlagen.');
    }
  }
  private async callVisitor(method:string,params:Record<string,unknown>):Promise<unknown>{
    const writes=['entities.create','entities.update','entities.delete'];
    const allowed=['entities.get','entities.query',...writes];
    const controller=this.controller;
    const path=this.path, slot=this.slot;
    if(!this.visitorActive()||!this.visitorSlot.matches(path,slot)||!controller||controller.signal.aborted||!allowed.includes(method))
      throw new Error('Compose visitor capability denied');
    const response=await fetch('/_nelvi/compose/visitor/call',{
      method:'POST',credentials:'same-origin',cache:'no-store',redirect:'error',signal:controller.signal,
      headers:{'Content-Type':'application/json','X-Nelvi-Compose-Visitor':'1'},
      body:JSON.stringify({path,slot,method,params,...(writes.includes(method)?{idempotencyKey:crypto.randomUUID()}:{})})
    });
    if(controller.signal.aborted || this.controller!==controller || this.path!==path || this.slot!==slot)throw new Error('Compose visitor session expired');
    if(!response.ok)throw new Error('Compose Core request denied ('+response.status+')');
    const result:unknown=await response.json();
    if(controller.signal.aborted || this.controller!==controller || this.path!==path || this.slot!==slot)throw new Error('Compose visitor session expired');
    return result;
  }
  ngOnDestroy():void{this.controller?.abort();this.revoke();}
  private revoke():void {
    const previousVisitor=this.visitorSlot.release();
    if(this.visitorActive()){
      this.visitorActive.set(false);
      void fetch('/_nelvi/compose/visitor/logout',{
        method:'POST',credentials:'same-origin',cache:'no-store',redirect:'error',keepalive:true,
        headers:{'Content-Type':'application/json','X-Nelvi-Compose-Visitor':'1'},
        body:JSON.stringify(previousVisitor)
      }).catch(()=>{});
    }
    if(this.expiryTimer!==null){clearTimeout(this.expiryTimer);this.expiryTimer=null;}
    this.guestView.set(null);
  }
}
