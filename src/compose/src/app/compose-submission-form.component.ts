import { ChangeDetectionStrategy, Component, Input, signal } from '@angular/core';
export interface ComposeSubmissionForm {kind:'contact'|'feedback'|'survey';title:string;submitLabel?:string;fields:Array<{key:string;label:string;kind:'text'|'number'|'boolean'|'email'|'textarea';required?:boolean}>;}
@Component({selector:'nelvi-compose-submission-form',standalone:true,changeDetection:ChangeDetectionStrategy.OnPush,template:`
<section class="submission-panel" aria-label="Formular">
 <h2>{{config.title}}</h2>
 @if(sent()){<p class="success" role="status">Vielen Dank! Deine Nachricht wurde übermittelt.</p>}
 @else {
 <form (submit)="submit($event)">
 @for(field of config.fields;track field.key){
 <label class="form-field"><span>{{field.label}} @if(field.required){<span aria-hidden="true">*</span>}</span>
 @if(field.kind==='textarea') {<textarea [name]="field.key" [required]="!!field.required" maxlength="2048" rows="4"></textarea>}
 @else if(field.kind==='boolean'){<input type="checkbox" [name]="field.key" value="true"/>}
 @else {<input [type]="field.kind==='number'?'number':field.kind==='email'?'email':'text'" [name]="field.key" [required]="!!field.required" maxlength="2048" [attr.step]="field.kind==='number'?'any':null"/>}
 </label>
 }
 <label class="trap" aria-hidden="true">Website <input type="text" name="website" tabindex="-1" autocomplete="off"/></label>
 @if(error()){<p class="error" role="alert">{{error()}}</p>}
 <button type="submit" [disabled]="busy()">{{busy()?'Wird gesendet …':(config.submitLabel||'Absenden')}}</button>
 </form>
 }
</section>`,styles:[`
.submission-panel{max-width:680px;padding:clamp(18px,3vw,32px);margin:24px 0;border-radius:16px;background:var(--compose-surface,#fff);box-shadow:0 8px 28px #0a1b370b;border:1px solid #dfe5ee}
h2{font-size:clamp(20px,3vw,26px);margin:0 0 22px}form{display:grid;gap:18px}.form-field{display:grid;gap:7px;font-weight:550;font-size:14px}.form-field input:not([type=checkbox]),textarea{box-sizing:border-box;width:100%;border:1px solid #afbcd0;border-radius:9px;padding:11px 13px;font:inherit;color:inherit;background:var(--compose-surface,#fff)}textarea{resize:vertical}.form-field input:focus-visible,textarea:focus-visible{outline:3px solid var(--compose-accent,#2459b5);outline-offset:2px}.form-field input[type=checkbox]{width:20px;height:20px}button{justify-self:start;background:var(--compose-accent,#2459b5);color:#fff;border:0;border-radius:10px;padding:12px 22px;font:inherit;font-weight:650;cursor:pointer}button:disabled{opacity:.6;cursor:wait}.error{color:#a11e2f}.success{color:#167049}.trap{position:absolute!important;width:1px;height:1px;overflow:hidden;clip-path:inset(100%)}
` ]})
export class ComposeSubmissionFormComponent {
 @Input({required:true})config!:ComposeSubmissionForm;
 @Input({required:true})path='';@Input({required:true})slot='';
 readonly sent=signal(false);readonly busy=signal(false);readonly error=signal('');
 async submit(event:Event):Promise<void>{
  event.preventDefault();if(this.busy())return;
  const form=event.target as HTMLFormElement;if(!form.reportValidity())return;
  const data=new FormData(form);const values:Record<string,string>={};
  for(const field of this.config.fields){const value=data.get(field.key);if(value!==null)values[field.key]=String(value);else if(field.kind==='boolean')values[field.key]='false';}
  this.busy.set(true);this.error.set('');
  try{const response=await fetch('/_nelvi/compose/submission',{method:'POST',credentials:'omit',cache:'no-store',redirect:'error',headers:{'Content-Type':'application/json','X-Nelvi-Compose-Form':'1'},body:JSON.stringify({path:this.path,slot:this.slot,values,website:String(data.get('website')||'')})});if(!response.ok)throw new Error('rejected');this.sent.set(true);form.reset();}
  catch{this.error.set('Die Übermittlung ist fehlgeschlagen. Bitte versuche es später erneut.');}
  finally{this.busy.set(false)}
 }
}
