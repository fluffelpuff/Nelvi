import { ChangeDetectionStrategy, Component, Input, OnChanges, OnDestroy, signal } from '@angular/core';
import type { ComposeEntityRequest } from './compose-entity-form.component';

/** Read-only structured content bound to the authenticated, signed Compose app
 * slot. This component cannot request a new capability or fetch arbitrary URLs.
 * Core enforces visitor ownership and app grants for every entities.query call.
 */
export interface ComposeEntityCollection {
  entityType: string;
  title: string;
  titleField: string;
  summaryField?: string;
  layout: 'cards' | 'list';
  limit: number;
  filterField?: string;
  filterValue?: string;
  sortField?: string;
  sortDirection?: 'asc' | 'desc';
  relationType?: string;
  relationField?: string;
  relationTitleField?: string;
  detailAction?: {label:string;field:string;value:string};
  allowDelete?: boolean;
}
interface CollectionRow { id: string; revision: number; data: Record<string, unknown>; }

@Component({
  selector: 'nelvi-compose-entity-collection',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (active && valid()) {
      <section class="entity-collection" aria-label="Dynamische Inhalte">
        <header class="collection-header"><h2>{{ config?.title }}</h2><button type="button" (click)="reload()" [disabled]="loading()">Aktualisieren</button></header>
        @if (error()) { <p role="alert">{{ error() }}</p> }
        @if (loading()) { <p role="status">Inhalte werden geladen …</p> }
        @if (selected(); as detail) {
          <article class="collection-detail">
            <button type="button" (click)="backToList()">Zurück zur Übersicht</button>
            <h3>{{ textValue(detail.data, config!.titleField) }}</h3>
            @if (config?.summaryField) { <p>{{ textValue(detail.data, config!.summaryField!) }}</p> }
            @if (config?.detailAction) {
              <button type="button" (click)="performAction()" [disabled]="loading()">{{ config!.detailAction!.label }}</button>
            }
            @if (config?.allowDelete) {
              @if (deleteArmed()) {
                <button type="button" class="danger" (click)="deleteSelected()" [disabled]="loading()">Endgültig löschen bestätigen</button>
                <button type="button" (click)="deleteArmed.set(false)" [disabled]="loading()">Abbrechen</button>
              } @else {
                <button type="button" class="danger" (click)="deleteArmed.set(true)" [disabled]="loading()">Eintrag löschen</button>
              }
            }
            @if (config?.relationType && config?.relationField) {
              @if (related(); as relation) {
                <div class="related-record"><strong>Verknüpfter Datensatz</strong><p>{{ textValue(relation.data, config!.relationTitleField!) }}</p></div>
              } @else if (relationError()) { <p role="status">{{ relationError() }}</p> }
            }
          </article>
        } @else {
          <form class="collection-search" (submit)="$event.preventDefault(); setSearch(searchInput.value)">
            <label>Inhalte durchsuchen <input #searchInput [value]="search()" maxlength="120" placeholder="Suchbegriff" /></label>
            <button type="submit" [disabled]="loading()">Suchen</button>
            @if (search()) { <button type="button" (click)="clearSearch(searchInput)" [disabled]="loading()">Zurücksetzen</button> }
          </form>
          @if (!loading()) {
            <div class="collection-items" [class.cards]="config?.layout === 'cards'">
              @for (item of items(); track item.id) {
                <article class="collection-item">
                  <h3>{{ textValue(item.data, config!.titleField) }}</h3>
                  @if (config?.summaryField) { <p>{{ textValue(item.data, config!.summaryField!) }}</p> }
                  <button type="button" (click)="openDetail(item.id)" [attr.aria-label]="'Details anzeigen: ' + textValue(item.data, config!.titleField)">Details</button>
                </article>
              } @empty { <p>Noch keine zugänglichen Inhalte vorhanden.</p> }
            </div>
            <nav class="collection-pagination" aria-label="Seitennavigation">
              <button type="button" (click)="goToPage(-1)" [disabled]="offset() === 0">Zurück</button>
              <span>{{ offset() + (items().length ? 1 : 0) }}–{{ offset() + items().length }} von {{ total() }}</span>
              <button type="button" (click)="goToPage(1)" [disabled]="offset() + items().length >= total() || items().length === 0">Weiter</button>
            </nav>
          }
        }
      </section>
    }
  `,
  styles: [`
    :host{display:block;min-width:0}
    .entity-collection{margin:16px 0;padding:20px;border:1px solid #d7dfe9;border-radius:14px;background:var(--compose-surface,#fff);color:var(--compose-text,#1d2639)}
    .collection-header{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap}
    h2{font-size:clamp(22px,3vw,30px);margin:0 0 16px}h3{font-size:19px;margin:0 0 8px;overflow-wrap:anywhere}
    .collection-items{display:grid;grid-template-columns:minmax(0,1fr);gap:12px}.collection-items.cards{grid-template-columns:repeat(auto-fit,minmax(min(100%,230px),1fr))}
    .collection-item{border:1px solid #d7dfe9;border-radius:12px;padding:18px;min-width:0}
    p{white-space:pre-line;overflow-wrap:anywhere;margin:6px 0 14px}
    button{border:1px solid var(--compose-accent,#2459b5);color:var(--compose-accent,#2459b5);background:transparent;border-radius:8px;padding:7px 12px;cursor:pointer}
    button:disabled{opacity:.5;cursor:wait}.collection-detail{padding:16px 0}
    .collection-search{display:flex;flex-wrap:wrap;align-items:center;gap:8px;margin:6px 0 18px}
    .collection-search label{font-size:13px}.collection-search input{flex:1;min-width:120px;max-width:340px;border:1px solid #ccd6e5;border-radius:8px;padding:8px}
    .collection-pagination{display:flex;gap:12px;align-items:center;justify-content:center;margin:16px 0 0;font-size:13px}
    button.danger{border-color:#aa3444;color:#aa3444;margin-left:8px}.related-record{border-top:1px solid #d7dfe9;margin-top:20px;padding-top:14px}
  `]
})
export class ComposeEntityCollectionComponent implements OnChanges, OnDestroy {
  @Input() config: ComposeEntityCollection | null = null;
  @Input() active = false;
  @Input() coreRequest: ComposeEntityRequest | null = null;

  readonly items = signal<CollectionRow[]>([]);
  readonly selected = signal<CollectionRow | null>(null);
  readonly loading = signal(false);
  readonly error = signal('');
  readonly relationError = signal('');
  readonly related = signal<CollectionRow | null>(null);
  readonly offset = signal(0);
  readonly total = signal(0);
  readonly search = signal('');
  readonly deleteArmed = signal(false);
  private generation = 0;
  private requestNumber = 0;

  ngOnDestroy(): void { ++this.generation; ++this.requestNumber; this.items.set([]); this.selected.set(null); this.related.set(null); this.deleteArmed.set(false); }

  ngOnChanges(): void {
    ++this.generation;
    ++this.requestNumber;
    this.offset.set(0);
    this.total.set(0);
    this.search.set('');
    this.related.set(null);
    this.relationError.set('');
    this.items.set([]);
    this.selected.set(null);
    this.deleteArmed.set(false);
    this.error.set('');
    this.loading.set(false);
    if (this.active && this.valid() && this.coreRequest) void this.reload();
  }

  valid(): boolean {
    const c = this.config;
    const keyOk = (key: string): boolean => /^[a-zA-Z][a-zA-Z0-9_]{0,63}$/.test(key) &&
      !['__proto__', 'constructor', 'prototype', 'visitorOwnerId', 'visitorAppId'].includes(key);
    return !!c && /^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$/.test(c.entityType) && c.entityType.length <= 160 &&
      !!c.title && c.title.length <= 120 && !/[\x00-\x1f\x7f]/.test(c.title) && keyOk(c.titleField) &&
      (!c.summaryField || (keyOk(c.summaryField) && c.summaryField !== c.titleField)) &&
      (c.layout === 'cards' || c.layout === 'list') && Number.isInteger(c.limit) && c.limit >= 1 && c.limit <= 25 &&
      ((c.filterField === undefined && c.filterValue === undefined) || (keyOk(c.filterField || '') && typeof c.filterValue === 'string' && c.filterValue.length > 0 && c.filterValue.length <= 160 && !/[\x00-\x1f\x7f]/.test(c.filterValue))) &&
      (!c.sortField || (keyOk(c.sortField) && (!c.sortDirection || ['asc', 'desc'].includes(c.sortDirection)))) && (!c.sortDirection || !!c.sortField) &&
      (c.allowDelete === undefined || typeof c.allowDelete === 'boolean') &&
      (!c.detailAction || (typeof c.detailAction.label === 'string' && c.detailAction.label.length > 0 && c.detailAction.label.length <= 80 && !/[\x00-\x1f\x7f]/.test(c.detailAction.label) && keyOk(c.detailAction.field) && typeof c.detailAction.value === 'string' && c.detailAction.value.length > 0 && c.detailAction.value.length <= 160 && !/[\x00-\x1f\x7f]/.test(c.detailAction.value))) &&
      ((!c.relationType && !c.relationField && !c.relationTitleField) || (!!c.relationType && c.relationType.length <= 160 && /^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$/.test(c.relationType) && keyOk(c.relationField || '') && keyOk(c.relationTitleField || '')));
  }

  textValue(data: Record<string, unknown>, key: string): string {
    // Never interpolate markup, nested objects or untrusted HTML as HTML.
    if (!Object.hasOwn(data, key)) return '—';
    const value = data[key];
    return typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean'
      ? String(value).slice(0, 4096) : '—';
  }

  setSearch(input: string): void {
    const value = input.trim().slice(0, 120);
    if (value === this.search()) return;
    this.search.set(value);
    this.offset.set(0);
    void this.reload();
  }

  clearSearch(input: HTMLInputElement): void { input.value = ''; this.setSearch(''); }

  goToPage(direction: -1 | 1): void {
    if (this.loading() || !this.valid()) return;
    const next = this.offset() + direction * this.config!.limit;
    if (next < 0 || (direction > 0 && next >= this.total())) return;
    this.offset.set(next);
    void this.reload();
  }

  backToList(): void {
    ++this.requestNumber;
    this.selected.set(null);
    this.related.set(null);
    this.deleteArmed.set(false);
    this.relationError.set('');
    this.loading.set(false);
  }

  async openDetail(id: string): Promise<void> {
    if (!this.active || !this.valid() || !this.coreRequest || this.loading()) return;
    const generation = this.generation;
    const request = ++this.requestNumber;
    const c = this.config!;
    this.selected.set(null);
    this.related.set(null);
    this.deleteArmed.set(false);
    this.relationError.set('');
    this.loading.set(true);
    try {
      // Detail is re-authorized by Core; never trust a stale list snapshot.
      const fresh = await this.coreRequest('entities.get', {type:c.entityType,id});
      if (generation !== this.generation || request !== this.requestNumber || !this.active) return;
      const detail = this.asRow(fresh);
      if (!detail || detail.id !== id) throw new Error('Invalid detail');
      this.selected.set(detail);
      if (c.relationType && c.relationField && c.relationTitleField) {
        const linkedId = Object.hasOwn(detail.data, c.relationField) ? detail.data[c.relationField] : null;
        if (typeof linkedId === 'string' && linkedId.length > 0 && linkedId.length <= 256) {
          try {
            // This is a separate authenticated entities.get. Core must grant
            // the related type and verify its visitor/app ownership too.
            const relatedResponse = await this.coreRequest('entities.get', {type:c.relationType,id:linkedId});
            if (generation !== this.generation || request !== this.requestNumber || !this.active) return;
            const relation = this.asRow(relatedResponse);
            if (relation && relation.id === linkedId) this.related.set(relation);
            else this.relationError.set('Verknüpfung nicht verfügbar.');
          } catch {
            if (generation === this.generation && request === this.requestNumber) this.relationError.set('Verknüpfung nicht verfügbar oder nicht berechtigt.');
          }
        }
      }
    } catch {
      if (generation === this.generation && request === this.requestNumber) {
        this.error.set('Detail nicht verfügbar oder nicht mehr berechtigt.');
        this.selected.set(null);
      }
    } finally {
      if (generation === this.generation && request === this.requestNumber) this.loading.set(false);
    }
  }

  private async mutateSelected(method: 'entities.update' | 'entities.delete'): Promise<void> {
    const row = this.selected(), c = this.config;
    if (!this.active || !this.valid() || !row || !c || !this.coreRequest || this.loading() ||
        (method === 'entities.update' && !c.detailAction) || (method === 'entities.delete' && (!c.allowDelete || !this.deleteArmed()))) return;
    const generation = this.generation, request = ++this.requestNumber;
    this.loading.set(true); this.error.set('');
    try {
      // No arbitrary method, owner field or entity type is configurable here.
      // Every mutation is checked AGAIN by Core for signed app capability,
      // visitor ownership, revision and live publication.
      const params: Record<string,unknown> = {type:c.entityType,id:row.id,expectedRevision:row.revision,
        idempotencyKey:'compose-collection:'+crypto.randomUUID()};
      if (method === 'entities.update') {
        // Preserve unrelated schema fields; Core still validates the full entity.
        params['data'] = {...row.data,[c.detailAction!.field]:c.detailAction!.value};
      }
      await this.coreRequest(method, params);
      if (generation !== this.generation || request !== this.requestNumber || !this.active) return;
      this.deleteArmed.set(false);
      this.selected.set(null);
      this.offset.set(0);
      await this.reload();
    } catch {
      if (generation === this.generation && request === this.requestNumber) {
        this.deleteArmed.set(false);
        this.error.set('Aktion fehlgeschlagen. Berechtigungen, Datensatzrevision und Verbindung prüfen.');
      }
    } finally { if (generation === this.generation && request === this.requestNumber) this.loading.set(false); }
  }

  performAction(): Promise<void> { return this.mutateSelected('entities.update'); }
  deleteSelected(): Promise<void> { return this.mutateSelected('entities.delete'); }

  private asRow(value: unknown): CollectionRow | null {
    if (!value || typeof value !== 'object') return null;
    const record = value as {id?:unknown;revision?:unknown;data?:unknown};
    return typeof record.id === 'string' && record.id.length > 0 && record.id.length <= 256 &&
      typeof record.revision === 'number' && Number.isSafeInteger(record.revision) && record.revision > 0 &&
      !!record.data && typeof record.data === 'object' && !Array.isArray(record.data)
      ? {id:record.id,revision:record.revision,data:record.data as Record<string,unknown>} : null;
  }

  async reload(): Promise<void> {
    if (!this.active || !this.valid() || !this.coreRequest) return;
    const generation = this.generation;
    const request = ++this.requestNumber;
    const config = this.config!;
    this.loading.set(true);
    this.error.set('');
    this.related.set(null);
    this.selected.set(null);
    try {
      const params: Record<string,unknown> = {type:config.entityType,limit:config.limit,offset:this.offset()};
      if (this.search()) params['query'] = this.search();
      if (config.filterField && config.filterValue !== undefined) params['filter'] = {[config.filterField]:config.filterValue};
      if (config.sortField) {params['sort'] = config.sortField; params['direction'] = config.sortDirection || 'asc';}
      const response = await this.coreRequest('entities.query', params);
      if (generation !== this.generation || request !== this.requestNumber || !this.active) return;
      const page = response as {items?:unknown;total?:unknown;offset?:unknown};
      if (!Array.isArray(page?.items) || !Number.isSafeInteger(page.total) || (page.total as number) < 0 || page.offset !== this.offset()) throw new Error('Invalid Core query response');
      this.items.set(page.items.slice(0,config.limit).map(value=>this.asRow(value)).filter((value):value is CollectionRow=>value!==null));
      this.total.set(page.total as number);
    } catch {
      if (generation === this.generation && request === this.requestNumber) {
        this.items.set([]);
        this.total.set(0);
        this.error.set('Inhalte nicht verfügbar. Anmeldung, Schema-Filter und Leseberechtigung prüfen.');
      }
    } finally {
      if (generation === this.generation && request === this.requestNumber) this.loading.set(false);
    }
  }
}
