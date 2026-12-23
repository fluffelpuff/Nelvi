import { ChangeDetectionStrategy, Component, Input, OnChanges, OnDestroy, signal } from '@angular/core';

/** Declarative form controls. NOT a Core capability: the caller supplies an
 * authenticated, slot-scoped bridge and Core rechecks schema/IAM/ownership.
 */
export interface ComposeEntityField {
  key: string;
  label: string;
  kind: 'text' | 'number' | 'boolean';
  required?: boolean;
}
export interface ComposeEntityForm {
  entityType: string;
  title: string;
  fields: ComposeEntityField[];
  showList?: boolean;
  allowEdit?: boolean;
  allowDelete?: boolean;
}
export type ComposeEntityRequest = (method: string, params: Record<string, unknown>) => Promise<unknown>;
interface FormRow { id: string; revision: number; data: Record<string, unknown>; }

@Component({
  selector: 'nelvi-compose-entity-form',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (active && valid()) {
      <section class="compose-entity-form" aria-label="Entity-Formular">
        <h3>{{ config?.title }}</h3>
        <form (submit)="submit($event)">
          @if (editing()) { <p class="mode-note">Eintrag bearbeiten</p> }
          @for (field of config?.fields || []; track field.key) {
            <label class="input-row">
              <span>{{ field.label }} @if (field.required) {<span aria-hidden="true">*</span>}</span>
              @switch (field.kind) {
                @case ('boolean') {
                  <select [value]="fieldValue(field.key)" (change)="update(field.key, eventValue($event))" [required]="field.required === true" [disabled]="busy()">
                    <option value="">Bitte wählen</option><option value="true">Ja</option><option value="false">Nein</option>
                  </select>
                }
                @case ('number') {
                  <input type="number" step="any" [value]="fieldValue(field.key)" (input)="update(field.key, eventValue($event))" [required]="field.required === true" [disabled]="busy()" />
                }
                @default {
                  <input type="text" maxlength="1024" [value]="fieldValue(field.key)" (input)="update(field.key, eventValue($event))" [required]="field.required === true" [disabled]="busy()" />
                }
              }
            </label>
          }
          <div class="form-actions">
            <button type="submit" [disabled]="busy()">{{ busy() ? 'Speichern …' : editing() ? 'Änderungen speichern' : 'Eintrag erstellen' }}</button>
            @if (editing()) { <button type="button" class="outline" (click)="cancelEdit()" [disabled]="busy()">Bearbeitung abbrechen</button> }
          </div>
        </form>
        @if (message()) { <p role="status" class="notice">{{ message() }}</p> }
        @if (error()) { <p role="alert" class="error">{{ error() }}</p> }
        @if (config?.showList) {
          <div class="records">
            <div class="records-title"><h4>Meine Einträge</h4><button type="button" class="outline" (click)="reload()" [disabled]="busy()">Aktualisieren</button></div>
            @for (row of records(); track row.id) {
              <article class="record">
                <dl>
                  @for (field of config?.fields || []; track field.key) {
                    <div><dt>{{ field.label }}</dt><dd>{{ displayValue(row.data,field.key) }}</dd></div>
                  }
                </dl>
                <div class="form-actions">
                  @if (config?.allowEdit) {
                    <button type="button" class="outline" (click)="beginEdit(row.id)" [disabled]="busy()">Bearbeiten</button>
                  }
                  @if (config?.allowDelete) {
                    @if (deleteTarget() === row.id) {
                      <button type="button" class="danger" (click)="remove(row.id)" [disabled]="busy()">Löschen bestätigen</button>
                      <button type="button" class="outline" (click)="deleteTarget.set(null)" [disabled]="busy()">Abbrechen</button>
                    } @else {
                      <button type="button" class="outline danger-text" (click)="deleteTarget.set(row.id)" [disabled]="busy()">Löschen</button>
                    }
                  }
                </div>
              </article>
            } @empty { <p>Keine Einträge vorhanden oder Leseberechtigung fehlt.</p> }
          </div>
        }
      </section>
    }
  `,
  styles: [`
    :host{display:block;min-width:0}
    .compose-entity-form{background:var(--compose-surface,#fff);color:var(--compose-text,#1d2639);border:1px solid #d7dfe9;border-radius:14px;padding:20px;margin:14px 0}
    h3,h4{margin:0 0 14px;font-size:18px}.input-row{display:flex;flex-direction:column;gap:5px;margin:12px 0;font-size:14px}
    input,select{font:inherit;color:inherit;background:inherit;border:1px solid #a8b4c6;border-radius:8px;padding:10px;max-width:100%;min-height:40px}
    button{font:inherit;padding:8px 14px;background:var(--compose-accent,#2459b5);color:#fff;border:0;border-radius:9px;cursor:pointer;min-height:38px}button:disabled{opacity:.65;cursor:wait}
    button.outline{background:transparent;color:var(--compose-accent,#2459b5);border:1px solid currentColor}
    button.danger{background:#a92a3b}button.danger-text{color:#a92a3b}
    button:focus-visible,input:focus-visible,select:focus-visible{outline:2px solid var(--compose-accent,#2459b5);outline-offset:2px}
    .form-actions{display:flex;flex-wrap:wrap;gap:8px;margin-top:10px}
    .records{margin-top:22px}.records-title{display:flex;align-items:center;justify-content:space-between;gap:12px}
    .record{border-top:1px solid #dae1eb;padding:12px 0}
    dl{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,125px),1fr));gap:10px;padding:0;margin:0}dt{font-size:12px;opacity:.75}dd{margin:0;overflow-wrap:anywhere}
    p{font-size:14px}.mode-note{font-weight:600}.notice{color:var(--compose-text,#1d2639)}.error{color:#a92a3b}
  `]
})
export class ComposeEntityFormComponent implements OnChanges, OnDestroy {
  @Input() config: ComposeEntityForm | null = null;
  @Input() active = false;
  @Input() coreRequest: ComposeEntityRequest | null = null;

  readonly values = signal<Record<string, string>>({});
  readonly records = signal<FormRow[]>([]);
  readonly editing = signal<FormRow | null>(null);
  readonly deleteTarget = signal<string | null>(null);
  readonly busy = signal(false);
  readonly error = signal('');
  readonly message = signal('');
  private generation = 0;
  private pendingKey = '';
  private pendingFingerprint = '';
  private pendingDeleteKey = '';
  private pendingDeleteFingerprint = '';

  ngOnDestroy(): void { ++this.generation; this.resetTransient(); this.records.set([]); }
  ngOnChanges(): void {
    ++this.generation;
    this.resetTransient();
    this.records.set([]);
    if (this.active && this.valid() && this.config?.showList) void this.reload();
  }
  private resetTransient(): void {
    this.busy.set(false);this.values.set({});this.error.set('');this.message.set('');
    this.editing.set(null);this.deleteTarget.set(null);
    this.pendingKey='';this.pendingFingerprint='';this.pendingDeleteKey='';this.pendingDeleteFingerprint='';
  }
  valid(): boolean {
    const f=this.config;
    if (!f || !/^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$/.test(f.entityType) || f.entityType.length>160 ||
      !f.title || f.title.length>120 || !Array.isArray(f.fields) || f.fields.length<1 || f.fields.length>12 ||
      (f.allowEdit!==undefined && typeof f.allowEdit!=='boolean') || (f.allowDelete!==undefined && typeof f.allowDelete!=='boolean') ||
      ((f.allowEdit || f.allowDelete) && f.showList!==true)) return false;
    const seen=new Set<string>();
    return f.fields.every(field=>{
      if (!/^[a-zA-Z][a-zA-Z0-9_]{0,63}$/.test(field.key) ||
        ['__proto__','constructor','prototype','visitorOwnerId','visitorAppId'].includes(field.key) ||
        seen.has(field.key) || !field.label || field.label.length>80 || !['text','number','boolean'].includes(field.kind)) return false;
      seen.add(field.key);return true;
    });
  }
  fieldValue(key:string):string { return this.values()[key] ?? ''; }
  eventValue(event:Event):string { const target=event.target;return target instanceof HTMLInputElement || target instanceof HTMLSelectElement ? target.value : ''; }
  update(key:string,value:string):void {
    if (!this.config?.fields.some(field=>field.key===key) || this.busy()) return;
    this.values.update(before=>({...before,[key]:value}));
    this.message.set('');this.error.set('');
  }
  displayValue(data:Record<string,unknown>,key:string):string {
    if (!Object.hasOwn(data,key)) return '—';
    const value=data[key];
    return typeof value==='string' || typeof value==='number' || typeof value==='boolean' ? String(value).slice(0,1024) : '—';
  }
  private asRow(item:unknown):FormRow|null {
    if(!item || typeof item!=='object')return null;
    const r=item as {id?:unknown;revision?:unknown;data?:unknown};
    return typeof r.id==='string' && r.id.length>0 && r.id.length<=256 &&
      typeof r.revision==='number' && Number.isSafeInteger(r.revision) && r.revision>0 &&
      !!r.data && typeof r.data==='object' && !Array.isArray(r.data)
      ? {id:r.id,revision:r.revision as number,data:r.data as Record<string,unknown>} : null;
  }
  private putValues(row:FormRow):void {
    const next:Record<string,string>={};
    for(const field of this.config!.fields){
      if (!Object.hasOwn(row.data,field.key)) continue;
      const value=row.data[field.key];
      if ((field.kind==='text' && typeof value==='string') || (field.kind==='number' && typeof value==='number' && Number.isFinite(value)) || (field.kind==='boolean' && typeof value==='boolean')) next[field.key]=String(value);
    }
    this.values.set(next);
  }
  async beginEdit(id:string):Promise<void> {
    if (!this.active || !this.config?.showList || !this.config.allowEdit || !this.valid() || !this.coreRequest || this.busy() ||
        !this.records().some(row=>row.id===id))return;
    const generation=this.generation;
    this.busy.set(true);this.error.set('');this.message.set('');this.deleteTarget.set(null);
    try {
      // Reauthorize the current record; never edit a stale list snapshot.
      const row=this.asRow(await this.coreRequest('entities.get',{type:this.config.entityType,id}));
      if(generation!==this.generation || !this.active)return;
      if(!row || row.id!==id)throw Error('Invalid authorized entity');
      this.editing.set(row);this.putValues(row);
      this.pendingKey='';this.pendingFingerprint='';
    }catch {if(generation===this.generation)this.error.set('Bearbeitung nicht verfügbar. Leseberechtigung und Datensatz prüfen.');}
    finally {if(generation===this.generation)this.busy.set(false);}
  }
  cancelEdit():void {
    if(this.busy())return;
    this.editing.set(null);this.values.set({});this.pendingKey='';this.pendingFingerprint='';this.error.set('');this.message.set('');
  }
  private fieldData():Record<string,unknown>|null {
    const data:Record<string,unknown>=Object.create(null);
    for (const field of this.config!.fields) {
      const raw=this.fieldValue(field.key).trim();
      if (!raw && field.required) {this.error.set('Bitte „'+field.label+'“ ausfüllen.');return null;}
      if (!raw)continue;
      if (field.kind==='number') {
        const numeric=Number(raw);
        if (!Number.isFinite(numeric)) {this.error.set('Ungültiger Zahlenwert.');return null;}
        data[field.key]=numeric;
      } else if(field.kind==='boolean') {
        if (raw!=='true' && raw!=='false') {this.error.set('Ungültige Auswahl.');return null;}
        data[field.key]=raw==='true';
      } else if (raw.length<=1024) data[field.key]=raw;
      else {this.error.set('Text ist zu lang.');return null;}
    }
    return data;
  }
  async submit(event:Event):Promise<void> {
    event.preventDefault();
    if (!this.active || !this.coreRequest || !this.valid() || this.busy()) return;
    const config=this.config!, edited=this.editing();
    if (edited && (!config.allowEdit || !config.showList))return;
    const changed=this.fieldData();
    if(!changed)return;
    // Keep unrelated schema fields when updating, but never propagate protected
    // owner/internal keys into app-controlled data. Core checks the full schema.
    const data:Record<string,unknown>=Object.create(null);
    if(edited){
      for(const [key,value] of Object.entries(edited.data)){
        if(['__proto__','prototype','constructor','visitorOwnerId','visitorAppId'].includes(key))continue;
        data[key]=value;
      }
    }
    Object.assign(data,changed);
    // Clearing an optional field must remove its previous value, not silently
    // retain the stale value from the original record.
    if(edited){
      for(const field of config.fields){
        if(!field.required && !this.fieldValue(field.key).trim())delete data[field.key];
      }
    }
    // Every distinct mutation obtains a new key, but an uncertain failed
    // response reuses the same key so retries cannot duplicate a write.
    const fingerprint=JSON.stringify({type:config.entityType,id:edited?.id,revision:edited?.revision,data});
    if (this.pendingFingerprint!==fingerprint || !this.pendingKey) {
      this.pendingFingerprint=fingerprint;
      this.pendingKey='compose-form:'+crypto.randomUUID();
    }
    const generation=this.generation;
    this.busy.set(true);this.error.set('');this.message.set('');
    try {
      const params:Record<string,unknown>={type:config.entityType,data,idempotencyKey:this.pendingKey};
      if(edited){params['id']=edited.id;params['expectedRevision']=edited.revision;}
      await this.coreRequest(edited?'entities.update':'entities.create',params);
      if (generation!==this.generation || !this.active) return;
      this.pendingKey='';this.pendingFingerprint='';this.values.set({});this.editing.set(null);
      this.message.set(edited?'Änderungen gespeichert.':'Eintrag gespeichert.');
      if(config.showList){
        try{await this.loadRecords(generation);}
        catch{if(generation===this.generation)this.error.set('Gespeichert, aber die Liste ist nicht verfügbar.');}
      }
    }catch{
      if(generation===this.generation)this.error.set('Speichern nicht möglich. Berechtigung, Datensatzrevision und Verbindung prüfen.');
    }finally{if(generation===this.generation)this.busy.set(false);}
  }
  async remove(id:string):Promise<void> {
    if(!this.active || !this.coreRequest || !this.valid() || !this.config?.showList || !this.config.allowDelete ||
      this.deleteTarget()!==id || this.busy())return;
    const row=this.records().find(item=>item.id===id);
    if(!row)return;
    const generation=this.generation;
    const fingerprint=JSON.stringify({type:this.config.entityType,id,revision:row.revision});
    if(this.pendingDeleteFingerprint!==fingerprint || !this.pendingDeleteKey){
      this.pendingDeleteFingerprint=fingerprint;
      this.pendingDeleteKey='compose-form:'+crypto.randomUUID();
    }
    this.busy.set(true);this.error.set('');this.message.set('');
    try{
      // Revision and owner are checked within the Core mutation transaction.
      await this.coreRequest('entities.delete',{type:this.config.entityType,id,expectedRevision:row.revision,idempotencyKey:this.pendingDeleteKey});
      if(generation!==this.generation || !this.active)return;
      this.deleteTarget.set(null);this.pendingDeleteKey='';this.pendingDeleteFingerprint='';
      if(this.editing()?.id===id)this.cancelDeletedEdit();
      this.message.set('Eintrag gelöscht.');
      try{await this.loadRecords(generation);}
      catch{if(generation===this.generation)this.error.set('Gelöscht, aber die Liste ist nicht verfügbar.');}
    }catch{if(generation===this.generation){this.deleteTarget.set(null);this.error.set('Löschen nicht möglich. Berechtigung, Revision und Verbindung prüfen.');}}
    finally{if(generation===this.generation)this.busy.set(false);}
  }
  private cancelDeletedEdit():void {this.editing.set(null);this.values.set({});this.pendingKey='';this.pendingFingerprint='';}
  async reload():Promise<void> {
    if(!this.active || !this.coreRequest || !this.valid() || !this.config?.showList || this.busy())return;
    const generation=this.generation;
    this.busy.set(true);this.error.set('');
    try{await this.loadRecords(generation);}
    catch{if(generation===this.generation)this.error.set('Liste nicht verfügbar oder Leseberechtigung fehlt.');}
    finally{if(generation===this.generation)this.busy.set(false);}
  }
  private async loadRecords(generation:number):Promise<void> {
    const response=await this.coreRequest!('entities.query',{type:this.config!.entityType,limit:25});
    if(generation!==this.generation || !this.active)return;
    const items=(response as {items?:unknown})?.items;
    if(!Array.isArray(items))throw new Error('Invalid Core query response');
    this.records.set(items.slice(0,25).map(item=>this.asRow(item)).filter((item):item is FormRow=>item!==null));
  }
}
