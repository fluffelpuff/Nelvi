/**
 * The Angular components behind the tags of Nexa applications (`src/sdk/nexa/nelvi-ui.nxsh`).
 * They are dumb: properties are plain values, behavior lives in the Nexa program. The styles
 * are loaded once by `nelvi-nexa-styles`.
 */
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { ChangeDetectionStrategy, Component, DestroyRef, ElementRef, InjectionToken, type Signal, TemplateRef, ViewEncapsulation, computed, effect, inject, input, output, signal, untracked, viewChild, type Type } from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { NelviComposeVisualComponent } from './nelvi-compose-visual.component';
import { NelviDesktopGlassWallpaperDirective } from './nelvi-glass-wallpaper.directive';
import { NelviTerminalViewComponent, type NelviTerminalInputEvent, type NelviTerminalSessionHost } from './nelvi-terminal-view.component';
import { NelviPdfCanvasComponent } from './nelvi-pdf-canvas.component';
import { renderNelviMarkdown } from './nelvi-markdown';
import { NexaSlotComponent } from '@nexa/angular';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';

const base = { standalone: true, changeDetection: ChangeDetectionStrategy.OnPush, encapsulation: ViewEncapsulation.None } as const;
const clampGap = (value: string): string => { const n = Number(value); return `${Number.isFinite(n) ? Math.min(48, Math.max(0, n)) : 12}px`; };

@Component({ ...base, selector: 'nx-stack', imports: [NexaSlotComponent],
  template: '<div [class]="\'nx-stack nx-surface-auto variant-\' + (variant() || \'standard\')" [class.is-row]="direction() === \'row\'" [style.gap]="gapValue()"><nexa-slot name="content" /></div>' })
export class NelviNexaStackComponent {
  readonly direction = input('column'); readonly gap = input(''); readonly variant = input('');
  protected readonly gapValue = computed(() => clampGap(this.gap()));
}

@Component({ ...base, selector: 'nx-section', imports: [NexaSlotComponent, NelviIconComponent],
  template: `<section [class]="'nx-section nx-surface-' + (variant() === 'statusbar' ? 'frame' : 'auto') + ' variant-' + (variant() || 'standard')">@if (title() || description()) {<header>@if (title()) {<h2>@if (icon()) {<nelvi-icon [name]="icon()" />}{{ title() }}</h2>}@if (description()) {<p>{{ description() }}</p>}</header>}<nexa-slot name="content" /></section>` })
export class NelviNexaSectionComponent {
  readonly title = input(''); readonly description = input(''); readonly icon = input(''); readonly variant = input('');
}

@Component({ ...base, selector: 'nx-toolbar', imports: [NexaSlotComponent],
  template: '<div [class]="\'nx-toolbar nx-surface-\' + (variant() === \'desktop\' ? \'frame\' : \'auto\') + \' align-\' + (align() || \'start\') + \' variant-\' + (variant() || \'standard\')" [attr.data-nelvi-window-drag-handle]="variant() === \'desktop\' ? \'true\' : null" (pointerdown)="drag($event)" (dblclick)="maximize($event)"><nexa-slot name="content" /></div>' })
export class NelviNexaToolbarComponent {
  readonly align = input('start'); readonly variant = input('');
  private readonly frame = inject(NELVI_NEXA_FRAME);
  /** A desktop toolbar moves and maximizes its window like a title bar; its controls keep their own gestures. */
  protected drag(event: PointerEvent): void { if (!this.isFrame(event)) return; event.stopPropagation(); this.frame?.drag(event); }
  protected maximize(event: MouseEvent): void { if (!this.isFrame(event)) return; event.preventDefault(); event.stopPropagation(); this.frame?.maximize(); }
  private isFrame(event: MouseEvent): boolean { return this.variant() === 'desktop' && event.button === 0 && !(event.target as Element | null)?.closest('button,input,select,textarea,a,[role="button"],[contenteditable="true"]'); }
}

@Component({ ...base, selector: 'nx-text', template: '<p [class]="\'nx-text tone-\' + (tone() || \'default\')">{{ value() }}</p>' })
export class NelviNexaTextComponent { readonly value = input(''); readonly tone = input('default'); }

@Component({ ...base, selector: 'nx-heading',
  template: '@switch (level()) { @case (1) { <h1 class="nx-heading">{{ value() }}</h1> } @case (3) { <h3 class="nx-heading">{{ value() }}</h3> } @case (4) { <h4 class="nx-heading">{{ value() }}</h4> } @default { <h2 class="nx-heading">{{ value() }}</h2> } }' })
export class NelviNexaHeadingComponent { readonly value = input(''); readonly level = input(2); }

@Component({ ...base, encapsulation: ViewEncapsulation.None, selector: 'nx-status',
  template: '<div [class]="\'nx-status tone-\' + (tone() || \'default\')">@if (label()) {<span class="nx-status-label">{{ label() }}</span>}<strong class="nx-status-value">{{ value() }}</strong></div>',
  styles: ['nx-status{display:block;min-width:0}.nx-status{display:grid;gap:2px;min-width:0;padding:8px 12px;border:1px solid var(--nelvi-border-subtle);border-radius:10px;background:var(--nelvi-surface-raised)}.nx-status-label{font-size:.72rem;color:var(--nelvi-text-secondary)}.nx-status-value{font-size:.82rem;font-weight:600;overflow-wrap:anywhere}.nx-status.tone-warning,.nx-status.tone-danger{border-color:var(--nelvi-accent)}'] })
export class NelviNexaStatusComponent { readonly label = input(''); readonly value = input(''); readonly tone = input('default'); }

@Component({ ...base, selector: 'nx-button', imports: [NelviIconComponent],
  template: `<button type="button" [class]="'nx-button tone-' + (tone() || 'default') + ' presentation-' + (presentation() || 'normal')" [class.is-active]="active()" [class.is-busy]="busy()" [attr.aria-pressed]="presentation() === 'segment' ? active() : null" [attr.aria-busy]="busy() ? 'true' : null" [attr.title]="presentation() === 'icon' ? label() : null" [disabled]="disabled() || busy()" (click)="click.emit(); $event.stopPropagation()">@if (busy()) {<span class="nelvi-spinner is-small" aria-hidden="true"></span>} @else if (icon()) {<nelvi-icon [name]="icon()" />}@if (presentation() !== 'icon') {<span>{{ label() }}</span>}</button>` })
export class NelviNexaButtonComponent {
  readonly label = input(''); readonly icon = input(''); readonly tone = input('default'); readonly presentation = input('normal');
  readonly active = input(false); readonly disabled = input(false); readonly busy = input(false);
  readonly click = output<void>();
}

@Component({ ...base, selector: 'nx-list', imports: [NexaSlotComponent],
  template: '<div [class]="\'nx-list variant-\' + (variant() || \'standard\')" role="list"><nexa-slot name="content" /></div>' })
export class NelviNexaListComponent { readonly variant = input('records'); }

@Component({ ...base, selector: 'nx-empty', imports: [NelviIconComponent],
  template: '<div class="nx-empty is-inline"><nelvi-icon [name]="icon() || \'inbox\'" /><strong>{{ title() }}</strong>@if (description()) {<span>{{ description() }}</span>}</div>' })
export class NelviNexaEmptyComponent { readonly title = input(''); readonly description = input(''); readonly icon = input(''); }

@Component({ ...base, selector: 'nx-record', imports: [NexaSlotComponent, NelviIconComponent],
  template: '<div class="nx-record-row" role="listitem"><div class="nx-record-title">@if (icon()) {<nelvi-icon [name]="icon()" />}<strong>{{ primary() }}</strong></div><dl class="nx-record-properties"><nexa-slot name="content" /></dl><div class="nx-toolbar"><nexa-slot name="actions" /></div></div>' })
export class NelviNexaRecordComponent { readonly primary = input(''); readonly icon = input('file'); }

/** A labelled list of properties, as a group of rows. */
@Component({ ...base, selector: 'nx-property-list', imports: [NexaSlotComponent],
  template: '<dl [class]="\'nx-property-list variant-\' + (variant() || \'standard\')"><nexa-slot name="content" /></dl>' })
export class NelviNexaPropertyListComponent { readonly variant = input('standard'); }

@Component({ ...base, selector: 'nx-property',
  template: '<div [class]="list ? \'nx-property\' : \'\'"><dt>{{ label() }}</dt><dd [class]="\'tone-\' + (tone() || \'default\')">{{ value() }}</dd></div>' })
export class NelviNexaPropertyComponent { protected readonly list = inject(NelviNexaPropertyListComponent, { optional: true }); readonly label = input(''); readonly value = input(''); readonly tone = input('default'); }

/** One measured value: a large number, its detail and, unless compact, a level bar and the recent samples. */
@Component({ ...base, encapsulation: ViewEncapsulation.None, selector: 'nx-metric-card', imports: [NelviIconComponent],
  template: `<article class="nelvi-metric" [class.is-compact]="compact()"><header>@if (icon()) {<nelvi-icon [name]="icon()" />}<span>{{ label() }}</span></header><strong>{{ value() }}</strong>@if (detail()) {<small>{{ detail() }}</small>}@if (!compact()) {@if (points(); as line) {<svg viewBox="0 0 100 32" preserveAspectRatio="none" aria-hidden="true"><polyline [attr.points]="line" /></svg>}<div class="nelvi-metric-bar" role="progressbar" [attr.aria-label]="label()" [attr.aria-valuenow]="level()" aria-valuemin="0" aria-valuemax="100"><i [style.width.%]="level()"></i></div>}</article>`,
  styles: ['nx-metric-card{display:grid;flex:1 1 200px;min-width:0}nx-metric-card:has(.is-compact){flex-basis:160px}.nelvi-metric{display:grid;align-content:start;gap:4px;min-width:0;padding:12px 14px;border:1px solid var(--nelvi-border-subtle);border-radius:11px;background:var(--nelvi-surface-raised)}.nelvi-metric header{display:flex;align-items:center;gap:7px;font-size:.75rem;color:var(--nelvi-text-secondary)}.nelvi-metric strong{font-size:1.45rem;line-height:1.2;font-variant-numeric:tabular-nums}.nelvi-metric.is-compact strong{font-size:1.1rem}.nelvi-metric small{color:var(--nelvi-text-secondary);font-size:.72rem}.nelvi-metric svg{width:100%;height:36px;margin-top:4px}.nelvi-metric polyline{fill:none;stroke:var(--nelvi-accent);stroke-width:1.5;vector-effect:non-scaling-stroke}.nelvi-metric-bar{height:4px;margin-top:4px;overflow:hidden;border-radius:2px;background:var(--nelvi-border-subtle)}.nelvi-metric-bar i{display:block;height:100%;background:var(--nelvi-accent)}'] })
export class NelviNexaMetricCardComponent {
  readonly label = input(''); readonly value = input(''); readonly detail = input(''); readonly icon = input('');
  readonly progress = input(0); /** Recent samples as percent values, separated by commas; a component property cannot be a list. */
  readonly series = input(''); readonly compact = input(false);
  protected readonly level = computed(() => Math.min(100, Math.max(0, Number(this.progress()) || 0)));
  protected readonly points = computed(() => {
    const samples = this.series().split(',').filter(Boolean).map(Number).filter(Number.isFinite);
    return samples.length < 2 ? '' : samples.map((sample, index) => `${(index * 100 / (samples.length - 1)).toFixed(2)},${(31 - Math.min(100, Math.max(0, sample)) * 0.3).toFixed(2)}`).join(' ');
  });
}

const inputValue = (event: Event): string => (event.target as HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement).value;

const HEX_COLOR = /^#[0-9a-f]{6}$/i;

/** The address, normalized, if it is https on exactly this host; otherwise nothing. */
function onlyHost(raw: string, host: string): string {
  try {
    const url = new URL(raw);
    return url.protocol === 'https:' && url.hostname === host ? url.href.replace(/"/g, '%22') : '';
  } catch { return ''; }
}

/**
 * One labeled input: text, password, number, email, search, url, textarea, select, color and range.
 * The program keeps the value (`bind:value`). A color field with `options` is a palette of those colors.
 */
@Component({ ...base, selector: 'nx-field',
  template: `<ng-template #control>@switch (kind()) {
@case ('textarea') {<textarea [rows]="rows() || 4" [placeholder]="placeholder()" [required]="required()" [disabled]="disabled()" [value]="value()" (input)="change.emit(text($event))"></textarea>}
@case ('select') {<select [required]="required()" [disabled]="disabled()" (change)="change.emit(text($event))"><option value="">{{ placeholder() }}</option>@for (option of choices(); track option.value) {<option [value]="option.value" [selected]="value() === option.value">{{ option.label }}</option>}</select>}
@case ('range') {<span class="nx-range-field"><input type="range" [attr.min]="min() || '0'" [attr.max]="max() || '100'" [attr.step]="step() || '1'" [disabled]="disabled()" [value]="value()" (input)="change.emit(text($event))"><output>{{ value() }} %</output></span>}
@default {<input [type]="kind() || 'text'" [placeholder]="placeholder()" [required]="required()" [disabled]="disabled()" [attr.min]="min() || null" [attr.max]="max() || null" [attr.step]="step() || null" [value]="value()" (input)="change.emit(text($event))">}
}</ng-template>@if (kind() === 'color' && colors().length) {<div [class]="'nx-field layout-' + (layout() || 'standard')"><span class="nx-field-label">{{ label() }}@if (required()) {<em>*</em>}</span><div class="nx-color-palette" role="radiogroup" [attr.aria-label]="label()">@for (color of colors(); track color.value) {<button type="button" class="nx-color-choice" role="radio" [attr.aria-label]="color.label" [attr.aria-checked]="value().toLowerCase() === color.value" [class.is-selected]="value().toLowerCase() === color.value" [disabled]="disabled()" (click)="change.emit(color.value)"><span class="nx-color-swatch" [style.background-color]="color.value"><span class="nx-color-check" aria-hidden="true">✓</span></span><span class="nx-color-name">{{ color.label }}</span></button>}@if (otherColor()) {<span class="nx-color-legacy"><span class="nx-color-swatch" [style.background-color]="otherColor()"></span>{{ locale.t('nexa.colorExisting') }}</span>}</div>@if (help()) {<small>{{ help() }}</small>}</div>} @else {<label [class]="'nx-field layout-' + (layout() || 'standard')"><span class="nx-field-label">{{ label() }}@if (required()) {<em>*</em>}</span><ng-container *ngTemplateOutlet="control" />@if (help()) {<small>{{ help() }}</small>}</label>}`,
  imports: [NgTemplateOutlet],
})
export class NelviNexaFieldComponent {
  readonly label = input(''); readonly value = input(''); readonly kind = input('text'); readonly placeholder = input('');
  readonly required = input(false); readonly disabled = input(false); readonly layout = input(''); readonly rows = input(4);
  readonly min = input(''); readonly max = input(''); readonly step = input('');
  /** For `select`: the values, one per line, and the labels shown at the same positions, one per line. */
  readonly options = input(''); readonly optionLabels = input('');
  readonly help = input('');
  readonly change = output<string>();
  protected readonly locale = inject(NelviLocaleService);
  protected readonly text = inputValue;
  protected readonly choices = computed(() => {
    const labels = this.optionLabels().split('\n');
    return this.options() === '' ? [] : this.options().split('\n').slice(0, 500).map((value, index) => ({ value, label: labels[index] || value }));
  });
  /** Palette entries: only plain #RRGGBB values may reach a style. */
  protected readonly colors = computed(() => this.kind() !== 'color' ? [] : this.choices()
    .filter(option => HEX_COLOR.test(option.value)).map(option => ({ ...option, value: option.value.toLowerCase() })).slice(0, 24));
  /** A saved color the palette does not offer stays visible. */
  protected readonly otherColor = computed(() => {
    const value = this.value().toLowerCase();
    return HEX_COLOR.test(value) && !this.colors().some(color => color.value === value) ? value : '';
  });
}

/** A settings surface: fields as rows, with the buttons of the `actions` slot below. */
@Component({ ...base, selector: 'nx-form', imports: [NexaSlotComponent],
  template: `<div [class]="'nx-form variant-' + (variant() || 'standard')"><nexa-slot name="content" /><div class="nx-form-actions"><nexa-slot name="actions" /></div></div>` })
export class NelviNexaFormComponent { readonly variant = input(''); }

/** The wallpapers Nelvi ships. Provided by the Workspace; previews are drawn by the theme. */
export interface NelviNexaWallpapers {
  title(): string;
  ownLibraryLabel(): string;
  groups(): readonly { label: string; items: readonly { id: string; label: string; image: string; artwork: boolean }[] }[];
}
/** Tells the Shell what the pointer is on, so that its context menu fits. */
export const NELVI_NEXA_SELECTION = new InjectionToken<((kind: string) => void) | null>('NELVI_NEXA_SELECTION', { providedIn: 'root', factory: () => null });

export const NELVI_NEXA_WALLPAPERS = new InjectionToken<NelviNexaWallpapers | null>('NELVI_NEXA_WALLPAPERS', { providedIn: 'root', factory: () => null });

/** The window of the app, for surfaces that act as its title bar. */
export interface NelviNexaFrame { drag(event: PointerEvent): void; maximize(): void; }
export const NELVI_NEXA_FRAME = new InjectionToken<NelviNexaFrame | null>('NELVI_NEXA_FRAME', { providedIn: 'root', factory: () => null });

/** Chooses a wallpaper: the Nelvi catalogue, or with `library` "unsplash" the content the program puts in. */
@Component({ ...base, selector: 'nx-wallpaper-picker', imports: [NexaSlotComponent],
  template: `<div class="nx-field layout-stack"><div class="nx-wallpaper-library"><div class="nx-wallpaper-tabs"><button type="button" [class.is-selected]="library() !== 'unsplash'" (click)="libraryChange.emit('nelvi')">{{ catalogue?.ownLibraryLabel() }}</button><button type="button" [disabled]="!unsplashEnabled()" [class.is-selected]="library() === 'unsplash'" (click)="libraryChange.emit('unsplash')">Unsplash</button></div>@if (library() !== 'unsplash') {@for (group of groups(); track group.label) {<div class="nx-wallpaper-group-label">{{ group.label }}</div><div class="nx-wallpaper-grid" role="radiogroup" [attr.aria-label]="catalogue?.title()">@for (wallpaper of group.items; track wallpaper.id) {<button type="button" class="nx-wallpaper-card" role="radio" [class.is-selected]="selected() === wallpaper.id" [attr.aria-checked]="selected() === wallpaper.id" [disabled]="disabled()" (click)="select.emit(wallpaper.id)"><span class="nx-wallpaper-preview" [class.is-artwork]="wallpaper.artwork" [style.background-image]="wallpaper.image"></span><span>{{ wallpaper.label }}</span></button>}</div>}}<nexa-slot name="content" /></div></div>` })
export class NelviNexaWallpaperPickerComponent {
  readonly library = input('nelvi'); readonly selected = input(''); readonly unsplashEnabled = input(false); readonly disabled = input(false);
  readonly libraryChange = output<string>(); readonly select = output<string>();
  protected readonly catalogue = inject(NELVI_NEXA_WALLPAPERS);
  protected readonly groups = computed(() => this.catalogue?.groups() ?? []);
}

/** Search field and result grid of an online photo library. Photos are `photoCard` children. */
@Component({ ...base, selector: 'nx-photo-search', imports: [NexaSlotComponent],
  template: `<div class="nx-unsplash-search"><input type="search" [value]="query()" [placeholder]="placeholder()" [attr.aria-label]="placeholder()" (input)="queryChange.emit(text($event))" (keydown.enter)="search.emit()"><button type="button" class="nelvi-button" [disabled]="busy()" (click)="search.emit()">{{ searchLabel() }}</button></div><div class="nx-wallpaper-grid is-unsplash"><nexa-slot name="content" />@if (emptyText()) {<div class="nx-wallpaper-unavailable">{{ emptyText() }}</div>}</div>` })
export class NelviNexaPhotoSearchComponent {
  readonly query = input(''); readonly placeholder = input(''); readonly searchLabel = input(''); readonly busy = input(false); readonly emptyText = input('');
  readonly queryChange = output<string>(); readonly search = output<void>();
  protected readonly text = inputValue;
}

/**
 * One Unsplash photo with the credit its licence requires. A program supplies the addresses, so the
 * card only loads and links Unsplash; anything else would let a program reach other servers.
 */
@Component({ ...base, selector: 'nx-photo-card',
  template: `<div class="nx-wallpaper-card is-unsplash-card"><button type="button" class="nx-unsplash-select" [disabled]="disabled()" [attr.aria-label]="label() || author()" (click)="select.emit()"><span class="nx-wallpaper-preview" [style.background-image]="image()"></span></button><span class="nx-unsplash-credit">@if (authorLink()) {<a [href]="authorLink()" target="_blank" rel="noopener noreferrer">{{ author() }}</a>}@if (sourceLink()) {<a [href]="sourceLink()" target="_blank" rel="noopener noreferrer">Unsplash</a>}</span></div>` })
export class NelviNexaPhotoCardComponent {
  readonly thumbUrl = input(''); readonly label = input(''); readonly author = input(''); readonly authorUrl = input(''); readonly sourceUrl = input(''); readonly disabled = input(false);
  readonly select = output<void>();
  protected readonly image = computed(() => {
    const url = onlyHost(this.thumbUrl(), 'images.unsplash.com');
    return url ? `url("${url}")` : '';
  });
  protected readonly authorLink = computed(() => onlyHost(this.authorUrl(), 'unsplash.com'));
  protected readonly sourceLink = computed(() => onlyHost(this.sourceUrl(), 'unsplash.com'));
}

@Component({ ...base, selector: 'nx-checkbox',
  template: `<label class="nx-field is-checkbox"><input type="checkbox" [checked]="checked()" [disabled]="disabled()" (change)="change.emit($any($event.target).checked)"><span class="nx-check-label">{{ label() }}@if (required()) {<em>*</em>}</span></label>` })
export class NelviNexaCheckboxComponent {
  readonly label = input(''); readonly checked = input(false); readonly required = input(false); readonly disabled = input(false);
  readonly change = output<boolean>();
}

/** Shows a dialog outside the program's own view. The Workspace provides one that uses the Shell's dialog host. */
export interface NelviNexaDialogPresenter {
  show(dialogId: string, title: string, closeLabel: string, body: TemplateRef<unknown>, actions: TemplateRef<unknown>, onClose: () => void): void;
  close(dialogId: string): void;
}
/** Without a presenter (Compose, tests) a dialog is drawn in place. */
export const NELVI_NEXA_DIALOG_PRESENTER = new InjectionToken<NelviNexaDialogPresenter | null>('NELVI_NEXA_DIALOG_PRESENTER', { providedIn: 'root', factory: () => null });
let dialogCounter = 0;

/** A modal dialog. `open` is the program's state; `close` asks the program to close it (header button, Escape, backdrop). Put buttons in the `actions` slot. */
@Component({ ...base, selector: 'nx-dialog', imports: [NexaSlotComponent, NelviIconComponent, NgTemplateOutlet],
  template: `<ng-template #bodyTemplate><div class="nx-dialog-body nx-shell-dialog-body"><nexa-slot name="content" /></div></ng-template>
<ng-template #actionsTemplate><nexa-slot name="actions" /></ng-template>
@if (open() && !presenter) {<dialog [class]="'nx-dialog size-' + (size() || 'medium')" open><div class="nx-dialog-card"><header><h2>{{ title() }}</h2><button type="button" (click)="close.emit()"><nelvi-icon name="close" /></button></header><div class="nx-dialog-body"><ng-container *ngTemplateOutlet="bodyTemplate" /></div><footer><ng-container *ngTemplateOutlet="actionsTemplate" /></footer></div></dialog>}` })
export class NelviNexaDialogComponent {
  readonly open = input(false); readonly title = input(''); readonly size = input('medium'); readonly closeLabel = input('');
  readonly close = output<void>();
  protected readonly presenter = inject(NELVI_NEXA_DIALOG_PRESENTER);
  private readonly body = viewChild<TemplateRef<unknown>>('bodyTemplate');
  private readonly actions = viewChild<TemplateRef<unknown>>('actionsTemplate');
  private readonly id = `nexa-dialog-${++dialogCounter}`;
  constructor() {
    const presenter = this.presenter;
    if (!presenter) return;
    effect(() => {
      const body = this.body(); const actions = this.actions();
      if (!this.open() || !body || !actions) { presenter.close(this.id); return; }
      presenter.show(this.id, this.title(), this.closeLabel(), body, actions, () => this.close.emit());
    });
    inject(DestroyRef).onDestroy(() => presenter.close(this.id));
  }
}

/** On a phone the Shell shows one app at a time and its sidebar opens as a drawer. */
export interface NelviNexaLauncher {
  readonly presentation: Signal<boolean>;
  /** Whether this window is the one on screen. */
  readonly active: Signal<boolean>;
  /** A Shell dialog is open and owns the keyboard. */
  dialogOpen(): boolean;
}
export const NELVI_NEXA_LAUNCHER = new InjectionToken<NelviNexaLauncher | null>('NELVI_NEXA_LAUNCHER', { providedIn: 'root', factory: () => null });

const FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

/** Sidebar and content side by side; on a phone the sidebar is a drawer. */
@Component({ ...base, selector: 'nx-split-view', imports: [NexaSlotComponent, NelviIconComponent],
  template: `<div [class]="'nx-split-view nx-surface-auto variant-' + (variant() || 'standard')" [class.has-launcher-sidebar]="drawer()" [class.is-launcher-sidebar-open]="open()" [style.--nx-sidebar-width]="sidebarWidth() || '220px'">@if (drawer()) {<nav class="nx-launcher-navigation" [attr.aria-label]="locale.t('workspace.sidebar.navigation')"><button #toggle type="button" class="nx-launcher-menu-toggle" [attr.aria-expanded]="open()" (click)="setOpen(!open())"><nelvi-icon name="menu" /><span>{{ locale.t('workspace.sidebar.menu') }}</span></button></nav>@if (open()) {<button type="button" class="nx-launcher-sidebar-backdrop" tabindex="-1" aria-hidden="true" (click)="setOpen(false)"></button>}}<nexa-slot name="content" /></div>`,
  host: { '(document:keydown)': 'keydown($event)' } })
export class NelviNexaSplitViewComponent {
  readonly variant = input(''); readonly sidebarWidth = input('');
  protected readonly locale = inject(NelviLocaleService);
  private readonly launcher = inject(NELVI_NEXA_LAUNCHER);
  private readonly toggle = viewChild<ElementRef<HTMLElement>>('toggle');
  private readonly sidebar = signal<HTMLElement | null>(null);
  readonly drawer = computed(() => !!this.launcher?.presentation() && !!this.sidebar());
  private readonly opened = signal(false);
  readonly open = computed(() => this.drawer() && !!this.launcher?.active() && this.opened());

  constructor() { effect(() => { if (!this.launcher?.presentation() || !this.launcher.active()) this.opened.set(false); }); }

  register(sidebar: HTMLElement): () => void {
    this.sidebar.set(sidebar);
    return () => { if (this.sidebar() === sidebar) this.sidebar.set(null); };
  }

  setOpen(open: boolean): void {
    if (open === this.open() || open && this.launcher?.dialogOpen()) return;
    const inside = !!this.sidebar()?.contains(document.activeElement);
    this.opened.set(open);
    // The focus follows once the drawer is drawn.
    if (open) requestAnimationFrame(() => { if (this.open()) (this.controls()[0] ?? this.sidebar())?.focus({ preventScroll: true }); });
    else if (inside) this.toggle()?.nativeElement.focus({ preventScroll: true });
  }

  private controls(): HTMLElement[] {
    return Array.from(this.sidebar()?.querySelectorAll<HTMLElement>(FOCUSABLE) ?? []).filter(item => item.getClientRects().length > 0);
  }

  /** Escape closes the drawer, Tab stays in it. A Shell dialog keeps its own keys. */
  protected keydown(event: KeyboardEvent): void {
    if (!this.open() || this.launcher?.dialogOpen()) return;
    if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); this.setOpen(false); return; }
    if (event.key !== 'Tab') return;
    const controls = this.controls(), active = document.activeElement;
    const edge = event.shiftKey ? controls[0] : controls.at(-1);
    if (controls.length && active !== edge && this.sidebar()?.contains(active)) return;
    event.preventDefault();
    (event.shiftKey ? controls.at(-1) : controls[0])?.focus({ preventScroll: true });
  }
}

/** A column of a split view or window: `role` is `sidebar` or `content`. */
@Component({ ...base, selector: 'nx-pane', imports: [NexaSlotComponent, NelviIconComponent, NelviDesktopGlassWallpaperDirective],
  template: `<section #pane [class]="'nx-pane nx-surface-' + (role() === 'sidebar' ? 'frame' : 'content') + ' role-' + (role() || 'content') + ' variant-' + (variant() || 'standard')" [class.is-sidebar-continuous]="role() === 'sidebar' && material() === 'continuous'" [class.is-sidebar-neutral]="role() === 'sidebar' && selectionTone() === 'neutral'" [class.is-sidebar-fixed-footer]="role() === 'sidebar' && sidebarLayout() === 'fixed-footer'" [attr.role]="shownAsDrawer() ? 'dialog' : null" [attr.aria-modal]="shownAsDrawer() || null" [attr.aria-label]="shownAsDrawer() ? locale.t('workspace.sidebar.navigation') : null" [attr.tabindex]="shownAsDrawer() ? -1 : null" [attr.inert]="covered() ? '' : null">@if (navigation() && !split?.drawer()) {<span class="nelvi-sidebar-desktop-wallpaper" nelviDesktopGlassWallpaper aria-hidden="true"></span>}@if (title()) {<header class="nx-pane-title">@if (icon()) {<nelvi-icon [name]="icon()" />}<strong>{{ title() }}</strong></header>}<div class="nx-pane-body"><nexa-slot name="content" /></div></section>` })
export class NelviNexaPaneComponent {
  readonly role = input('content'); readonly variant = input(''); readonly title = input(''); readonly icon = input('');
  readonly material = input(''); readonly selectionTone = input(''); readonly sidebarLayout = input('');
  protected readonly locale = inject(NelviLocaleService);
  protected readonly split = inject(NelviNexaSplitViewComponent, { optional: true });
  private readonly pane = viewChild.required<ElementRef<HTMLElement>>('pane');
  protected readonly navigation = computed(() => this.role() === 'sidebar' || this.variant() === 'navigation');
  protected readonly shownAsDrawer = computed(() => this.navigation() && !!this.split?.open());
  protected readonly covered = computed(() => !!this.split?.drawer() && this.navigation() !== this.split.open());

  constructor() {
    effect(onCleanup => {
      const pane = this.pane().nativeElement, split = this.split;
      if (!split || !this.navigation()) return;
      const unregister = untracked(() => split.register(pane));
      // Captured on the way in: a button keeps its click to itself.
      const choose = (event: Event) => this.choose(event);
      pane.addEventListener('click', choose, true);
      onCleanup(() => { unregister(); pane.removeEventListener('click', choose, true); });
    });
  }

  /** Choosing something in the drawer closes it. */
  private choose(event: Event): void {
    if (this.shownAsDrawer() && (event.target as Element | null)?.closest('button,a,[role="button"]')) this.split?.setOpen(false);
  }
}

/** Only https images without credentials or fragments are drawn. */
const safeImageUrl = (value: string): string => {
  if (!value || value.length > 2048) return '';
  try { const uri = new URL(value); return uri.protocol === 'https:' && !!uri.hostname && !uri.username && !uri.password && !uri.hash ? uri.href : ''; } catch { return ''; }
};

/** The frame of a window: `layout` `desktop`, `fill`, `viewer` or `workspace`, or a titled page without one. */
@Component({ ...base, selector: 'nx-page', imports: [NexaSlotComponent, NelviIconComponent],
  template: `<section [class]="classes()">@if (title()) {<header class="nx-page-header"><div class="nx-page-title">@if (icon()) {<span class="nx-page-icon"><nelvi-icon [name]="icon()" /></span>}<div><h1>{{ title() }}</h1>@if (description()) {<p>{{ description() }}</p>}</div></div></header>}<nexa-slot name="content" /></section>` })
export class NelviNexaPageComponent {
  readonly layout = input(''); readonly chrome = input(''); readonly title = input(''); readonly description = input(''); readonly icon = input('');
  protected readonly classes = computed(() => {
    const layout = this.layout();
    const chrome = this.chrome();
    const frame = ['desktop', 'viewer', 'workspace'].includes(layout);
    return ['nx-page', frame ? 'nx-surface-frame is-window-frame' : 'nx-surface-auto', ['desktop', 'fill', 'viewer', 'workspace'].includes(layout) ? `is-${layout}` : '',
      chrome === 'sidebar' ? 'is-sidebar-chrome' : '', chrome === 'unified' || chrome === 'seamless' ? 'is-unified-chrome' : '', chrome === 'seamless' ? 'is-seamless-chrome' : ''].filter(Boolean).join(' ');
  });
}

/** A grid of tiles (icons, files, apps). */
@Component({ ...base, selector: 'nx-tile-grid', imports: [NexaSlotComponent],
  template: '<div [class]="\'nx-tile-grid nx-surface-auto variant-\' + (variant() || \'standard\')" [class.is-compact]="compact()"><nexa-slot name="content" /></div>' })
export class NelviNexaTileGridComponent { readonly variant = input(''); readonly compact = input(false); }

@Component({ ...base, selector: 'nx-tile', imports: [NelviIconComponent],
  template: `<button type="button" class="nx-tile" [class.is-selected]="selected()" [class.is-drop-target]="dropTarget() || hovered()" [attr.draggable]="draggable() ? 'true' : null" [attr.data-nelvi-item-context]="contextKind() ? 'true' : null" (pointerdown)="select.emit()" (contextmenu)="openContext()" (click)="click.emit()" (dblclick)="doubleClick.emit()" (dragstart)="dragStart.emit(); $event.dataTransfer?.setData('text/plain', primary())" (dragend)="dragEnd.emit()" (dragover)="over($event)" (dragleave)="hovered.set(false); dragLeave.emit()" (drop)="hovered.set(false); drop.emit(); $event.preventDefault()"><span class="nx-tile-icon">@if (image(); as src) {<img [src]="src" [alt]="primary()" referrerpolicy="no-referrer" loading="lazy" decoding="async">} @else {<nelvi-icon [name]="icon() || 'file'" [variant]="variant().startsWith('store') ? 'app' : 'system'" />}</span><span class="nx-tile-copy"><strong [attr.title]="primary() || null">{{ primary() }}</strong>@if (secondary()) {<small [attr.title]="secondary()">{{ secondary() }}</small>}@if (description()) {<span class="nx-tile-description" [attr.title]="description()">{{ description() }}</span>}</span>@if (badge()) {<em [attr.title]="badge()">{{ badge() }}</em>}</button>` })
export class NelviNexaTileComponent {
  readonly primary = input(''); readonly secondary = input(''); readonly description = input(''); readonly badge = input('');
  readonly icon = input(''); readonly imageUrl = input(''); readonly selected = input(false);
  /** The variant of the grid this tile sits in (`store-tiles` draws app icons). */
  readonly variant = input('');
  readonly draggable = input(false); readonly dropTarget = input(false); readonly acceptsDrop = input(false);
  /** The kind of thing the tile stands for; a command with this context kind appears in its context menu. */
  readonly contextKind = input('');
  readonly select = output<void>(); readonly click = output<void>(); readonly doubleClick = output<void>();
  readonly dragStart = output<void>(); readonly dragEnd = output<void>(); readonly dragLeave = output<void>(); readonly drop = output<void>();
  protected readonly hovered = signal(false);
  private readonly selection = inject(NELVI_NEXA_SELECTION);
  protected openContext(): void { if (this.contextKind()) this.selection?.(this.contextKind()); this.select.emit(); }
  protected over(event: DragEvent): void { if (!this.acceptsDrop()) return; event.preventDefault(); event.stopPropagation(); this.hovered.set(true); if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'; }
  protected readonly image = computed(() => safeImageUrl(this.imageUrl()));
}

/** One row of a list: title, second line, status on the right; `grouped` adds an icon and a chevron. */
@Component({ ...base, selector: 'nx-list-row', imports: [NelviIconComponent],
  template: `@if (variant() === 'grouped') {<button type="button" class="nx-list-row is-grouped" [disabled]="!clickable()" (click)="click.emit()" (dblclick)="doubleClick.emit()"><nelvi-icon class="nx-list-icon" [name]="icon() || 'folder'" /><span class="nx-list-copy"><strong>{{ primary() }}</strong>@if (secondary()) {<small>{{ secondary() }}</small>}</span>@if (status()) {<span class="nx-list-status">{{ status() }}</span>}@if (clickable()) {<nelvi-icon class="nx-list-chevron" name="chevronRight" />}</button>} @else {<div class="nx-list-row" (dblclick)="doubleClick.emit()"><div><strong>{{ primary() }}</strong>@if (secondary()) {<span>{{ secondary() }}</span>}</div>@if (status()) {<em>{{ status() }}</em>}</div>}` })
export class NelviNexaListRowComponent {
  readonly primary = input(''); readonly secondary = input(''); readonly status = input(''); readonly icon = input('');
  readonly variant = input(''); readonly clickable = input(false);
  readonly click = output<void>(); readonly doubleClick = output<void>();
}

/** Reads a file of the user for previews. The Workspace provides the Core download; there is none in Compose. */
export interface NelviNexaFiles { download(fileId: string): Promise<{ blob: Blob; name: string; mime: string }>; }
export const NELVI_NEXA_FILES = new InjectionToken<NelviNexaFiles | null>('NELVI_NEXA_FILES', { providedIn: 'root', factory: () => null });

const previewKind = (name: string, mime: string): 'image' | 'pdf' | 'markdown' | 'audio' | 'video' | 'unsupported' => {
  const ext = name.includes('.') ? name.split('.').pop()!.toLowerCase() : '';
  if (mime.startsWith('image/')) return 'image';
  if (mime === 'application/pdf' || ext === 'pdf') return 'pdf';
  if (mime.startsWith('audio/') || ['mp3', 'wav', 'ogg', 'oga', 'opus', 'm4a', 'aac', 'flac', 'wma'].includes(ext)) return 'audio';
  if (mime.startsWith('video/') || ['mp4', 'webm', 'ogv', 'mov', 'm4v', 'mkv', 'avi'].includes(ext)) return 'video';
  if (mime === 'text/markdown' || ext === 'md' || ext === 'markdown') return 'markdown';
  return 'unsupported';
};

/** Tabs: the program shows the content of the selected tab itself (with `<if>`). `items` has one `id|label|icon` per line. */
@Component({ ...base, selector: 'nx-tabs', imports: [NelviIconComponent],
  template: `<div [class]="'nx-stack is-row variant-segmented layout-' + (layout() || 'bar')" role="tablist">@for (item of entries(); track item.id) {<button type="button" role="tab" [class]="'nx-button tone-default presentation-segment'" [class.is-active]="item.id === selected()" [attr.aria-selected]="item.id === selected()" (click)="change.emit(item.id)">@if (item.icon) {<nelvi-icon [name]="item.icon" />}<span>{{ item.label }}</span></button>}</div>` })
export class NelviNexaTabsComponent {
  readonly items = input(''); readonly selected = input(''); readonly layout = input('bar');
  readonly change = output<string>();
  protected readonly entries = computed(() => this.items().split('\n').filter(Boolean).map(line => { const [id, label, icon] = line.split('|'); return { id, label: label || id, icon: icon || '' }; }));
}

/** A search box. `bind:value` keeps the text in the program. */
@Component({ ...base, selector: 'nx-search-field', imports: [NelviIconComponent],
  template: `<label [class]="'nx-search-field variant-' + (variant() || 'standard')"><nelvi-icon name="search" /><input type="search" [attr.aria-label]="placeholder()" [placeholder]="placeholder()" [value]="value()" (input)="change.emit($any($event.target).value)"></label>` })
export class NelviNexaSearchFieldComponent {
  readonly value = input(''); readonly placeholder = input(''); readonly variant = input('');
  readonly change = output<string>();
}

/** Shows a file of the user: image, PDF, Markdown, audio or video. `revision` makes it reload after the file changed. */
@Component({ ...base, selector: 'nx-file-preview', imports: [NelviIconComponent, NelviPdfCanvasComponent],
  template: `<div class="nx-image-viewer nx-file-preview nx-surface-auto" [class.is-loading]="loading()" tabindex="0" role="region" [attr.aria-label]="name()">@if (loading()) {<div class="nx-image-viewer-state"><span class="nelvi-spinner"></span></div>} @else if (error()) {<div class="nx-image-viewer-state is-error"><nelvi-icon name="warning" /><span>{{ error() }}</span></div>} @else if (kind() === 'image' && url()) {<div class="nx-image-stage"><img [src]="url()" [alt]="name()" [style.transform]="transform()" draggable="false"></div>} @else if (kind() === 'audio' && url()) {<div class="nx-image-stage"><audio [src]="url()" controls style="width:min(560px,100%)"></audio></div>} @else if (kind() === 'video' && url()) {<div class="nx-image-stage"><video [src]="url()" controls style="max-width:100%;max-height:100%"></video></div>} @else if (kind() === 'pdf' && pdf()) {<nelvi-pdf-canvas [data]="pdf()" [zoom]="zoom() / 100" />} @else if (kind() === 'markdown') {<article class="nx-markdown-preview" [innerHTML]="html()"></article>} @else {<div class="nx-image-viewer-state"><nelvi-icon name="file" /><strong>{{ emptyTitle() }}</strong>@if (emptyDescription()) {<span>{{ emptyDescription() }}</span>}</div>}</div>` })
export class NelviNexaFilePreviewComponent {
  readonly rotation = input(0); readonly emptyDescription = input('');
  protected readonly transform = computed(() => `rotate(${this.rotation()}deg) scale(${Math.max(.1, Math.min(8, this.zoom() / 100))})`);
  readonly file = input(''); readonly revision = input(0); readonly name = input(''); readonly mime = input('');
  /** In percent. */ readonly zoom = input(100); readonly emptyTitle = input('');
  protected readonly loading = signal(false); protected readonly error = signal('');
  protected readonly kind = signal<'image' | 'pdf' | 'markdown' | 'audio' | 'video' | 'unsupported'>('unsupported');
  protected readonly url = signal(''); protected readonly pdf = signal<Uint8Array | null>(null); protected readonly html = signal('');
  private readonly files = inject(NELVI_NEXA_FILES);
  private sequence = 0;
  constructor() {
    // Only the inputs start a load; load() itself reads and writes the object URL.
    effect(() => {
      const file = this.file(), revision = this.revision(), name = this.name(), mime = this.mime();
      untracked(() => { void this.load(file, revision, name, mime); });
    });
    inject(DestroyRef).onDestroy(() => { this.sequence++; this.release(); });
  }
  private release(): void { const url = this.url(); if (url) URL.revokeObjectURL(url); this.url.set(''); }
  private async load(file: string, _revision: number, name: string, mime: string): Promise<void> {
    const sequence = ++this.sequence;
    this.release(); this.pdf.set(null); this.html.set(''); this.error.set('');
    if (!file || !this.files) { this.loading.set(false); this.kind.set('unsupported'); return; }
    this.loading.set(true);
    try {
      const result = await this.files.download(file);
      if (sequence !== this.sequence) return;
      const kind = previewKind(result.name || name, (result.mime || mime || result.blob.type).toLowerCase());
      this.kind.set(kind);
      if (kind === 'pdf') this.pdf.set(new Uint8Array(await result.blob.arrayBuffer()));
      else if (kind === 'markdown') this.html.set(renderNelviMarkdown(await result.blob.text()));
      else if (kind !== 'unsupported') this.url.set(URL.createObjectURL(result.blob));
    } catch (error) {
      if (sequence === this.sequence) this.error.set(error instanceof Error ? error.message : String(error));
    } finally { if (sequence === this.sequence) this.loading.set(false); }
  }
}

/** The managed terminal of the window: the Workspace runs the shell session; there is none in Compose. */
export interface NelviNexaTerminal { allowed(): boolean; readonly host: NelviTerminalSessionHost; }
export const NELVI_NEXA_TERMINAL = new InjectionToken<NelviNexaTerminal | null>('NELVI_NEXA_TERMINAL', { providedIn: 'root', factory: () => null });

/**
 * A terminal. `managed` is the Nelvi shell: the program only places it, the Workspace runs the session.
 * Otherwise it shows `output`, and typed text arrives as `input` when `inputEnabled` is set.
 */
@Component({ ...base, selector: 'nx-terminal-view', imports: [NelviTerminalViewComponent],
  template: `@if (!managed()) {<nelvi-terminal-view [output]="output()" [scrollback]="scrollback()" [inputEnabled]="inputEnabled()" [lineMode]="lineMode()" [prompt]="prompt()" [completions]="completions()" (inputData)="onInput($event)" />} @else if (terminal) {<nelvi-terminal-view [managed]="true" [sessionHost]="terminal.allowed() ? terminal.host : undefined" [inputEnabled]="terminal.allowed()" [scrollback]="scrollback()" />}` })
export class NelviNexaTerminalViewComponent {
  readonly managed = input(false);
  readonly output = input(''); readonly scrollback = input(4000); readonly inputEnabled = input(false); readonly lineMode = input(false);
  readonly prompt = input('nelvi ~ % '); readonly completions = input('');
  readonly input = output<string>();
  protected readonly terminal = inject(NELVI_NEXA_TERMINAL);
  protected onInput(event: NelviTerminalInputEvent): void { this.input.emit(event.data); event.complete(true); }
}

/** A file list. Variants: `file-details` and `file-archive` (columns), `file-column`, `file-gallery`. `columns` has one `label|width` per line; the first column is the name. Put `fileRow` in the content slot. */
@Component({ ...base, selector: 'nx-file-list', imports: [NexaSlotComponent, NelviIconComponent],
  template: `<div [class]="'nx-file-list variant-' + (variant() || 'file-details')" role="list" [class.nx-selectable]="selectable()">@if (headers().length) {<div class="nx-file-list-head" [style.grid-template-columns]="grid()">@for (head of headers(); track $index) {<span>{{ head.label }}</span>}</div>}<nexa-slot name="content" />@if (empty() && emptyTitle()) {<div class="nx-empty is-inline"><nelvi-icon [name]="emptyIcon() || 'folder'" /><strong>{{ emptyTitle() }}</strong></div>}</div>` })
export class NelviNexaFileListComponent {
  readonly variant = input('file-details'); readonly columns = input(''); readonly selectable = input(true);
  readonly empty = input(false); readonly emptyTitle = input(''); readonly emptyIcon = input('');
  protected readonly headers = computed(() => this.columns().split('\n').filter(Boolean).map(line => { const [label, width] = line.split('|'); return { label, width: width || '' }; }));
  protected readonly grid = computed(() => this.headers().map((head, index) => index === 0 ? 'minmax(180px,1fr)' : (head.width || 'minmax(95px,auto)')).join(' '));
}

/** A row of a file list. `cells` has one text per column per line; for `file-column` and `file-gallery` the first line is the title and the second the detail. Drag events let the program implement moving by drag and drop. */
@Component({ ...base, selector: 'nx-file-row', imports: [NelviIconComponent],
  template: `<button type="button" class="nx-file-list-row" role="listitem" [style.grid-template-columns]="grid()" [class.is-selected]="selected()" [class.is-dragging]="dragging()" [class.is-drop-target]="dropTarget() || hovered()" [attr.draggable]="draggable() ? 'true' : null" data-nelvi-item-context="true" (pointerdown)="select.emit()" (contextmenu)="openContext()" (click)="click.emit()" (dblclick)="doubleClick.emit()" (keydown.enter)="doubleClick.emit()" (dragstart)="dragStart.emit(); $event.dataTransfer?.setData('text/plain', title())" (dragend)="dragEnd.emit()" (dragover)="over($event)" (dragleave)="hovered.set(false); dragLeave.emit()" (drop)="hovered.set(false); drop.emit(); $event.preventDefault()">@if (variant() === 'file-column' || variant() === 'file-gallery') {<nelvi-icon class="nx-file-list-icon" [name]="icon() || 'file'" /><span class="nx-file-list-copy"><strong>{{ title() }}</strong>@if (detail()) {<small>{{ detail() }}</small>}</span>@if (variant() === 'file-column' && folder()) {<nelvi-icon class="nx-file-list-chevron" name="chevronRight" />}} @else {@for (cell of cellList(); track $index; let first = $first) {<span class="nx-file-list-cell" [class.is-name]="first">@if (first) {<nelvi-icon class="nx-file-list-icon" [name]="icon() || 'file'" />}<span class="nx-file-list-cell-text">{{ cell }}</span></span>}}</button>` })
export class NelviNexaFileRowComponent {
  readonly cells = input(''); readonly icon = input(''); readonly variant = input('file-details'); readonly widths = input('');
  readonly selected = input(false); readonly folder = input(false); readonly draggable = input(false);
  readonly dragging = input(false); readonly dropTarget = input(false); readonly acceptsDrop = input(false);
  readonly contextKind = input('');
  readonly select = output<void>(); readonly click = output<void>(); readonly doubleClick = output<void>();
  readonly dragStart = output<void>(); readonly dragEnd = output<void>(); readonly dragLeave = output<void>(); readonly drop = output<void>();
  protected readonly hovered = signal(false);
  private readonly selection = inject(NELVI_NEXA_SELECTION);
  protected openContext(): void { if (this.contextKind()) this.selection?.(this.contextKind()); this.select.emit(); }
  protected readonly cellList = computed(() => this.cells().split('\n'));
  protected readonly title = computed(() => this.cellList()[0] ?? '');
  protected readonly detail = computed(() => this.cellList()[1] ?? '');
  protected readonly grid = computed(() => this.widths() || this.cellList().map((_, index) => index === 0 ? 'minmax(180px,1fr)' : 'minmax(95px,auto)').join(' '));
  protected over(event: DragEvent): void { if (!this.acceptsDrop()) return; event.preventDefault(); event.stopPropagation(); this.hovered.set(true); if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'; }
}

/** A place files or entries can be dropped on, for example a sidebar entry. */
@Component({ selector: 'nx-drop-zone', imports: [NexaSlotComponent], changeDetection: ChangeDetectionStrategy.OnPush, encapsulation: ViewEncapsulation.None,
  template: '<div class="nx-drop-zone" [class.is-over]="hover() && acceptsDrop()" (dragenter)="over($event)" (dragover)="over($event)" (dragleave)="leave($event)" (drop)="dropped($event)"><nexa-slot name="content" /></div>',
  styles: ['.nx-drop-zone{display:grid;min-width:0}.nx-drop-zone.is-over .nx-button.presentation-sidebar{background:color-mix(in srgb,var(--nelvi-accent) 24%,transparent);box-shadow:inset 0 0 0 2px color-mix(in srgb,var(--nelvi-accent) 54%,transparent)}'] })
export class NelviNexaDropZoneComponent {
  readonly acceptsDrop = input(false);
  readonly drop = output<void>();
  protected readonly hover = signal(false);
  protected over(event: DragEvent): void { if (!this.acceptsDrop()) return; event.preventDefault(); this.hover.set(true); if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'; }
  protected leave(event: DragEvent): void { if (!(event.currentTarget as Node).contains(event.relatedTarget as Node | null)) this.hover.set(false); }
  protected dropped(event: DragEvent): void { event.preventDefault(); this.hover.set(false); if (this.acceptsDrop()) this.drop.emit(); }
}

/** Pictures side by side, for example the screenshots of a catalog entry. `urls` and `captions` have one line each. */
@Component({ selector: 'nx-media-strip', changeDetection: ChangeDetectionStrategy.OnPush, encapsulation: ViewEncapsulation.None,
  template: '<div class="nx-media-strip">@for (item of items(); track $index) {<figure><img [src]="item.url" [alt]="item.caption" referrerpolicy="no-referrer" loading="lazy" decoding="async"><figcaption>{{ item.caption }}</figcaption></figure>}</div>',
  styles: ['.nx-media-strip{display:flex;gap:12px;overflow-x:auto;padding-bottom:6px}.nx-media-strip figure{display:grid;flex:0 0 auto;gap:4px;margin:0}.nx-media-strip img{height:200px;max-width:420px;object-fit:contain;border:1px solid var(--nelvi-border-subtle);border-radius:10px;background:var(--nelvi-surface)}.nx-media-strip figcaption{color:var(--nelvi-muted);font-size:11px}'] })
export class NelviNexaMediaStripComponent {
  readonly urls = input(''); readonly captions = input('');
  protected readonly items = computed(() => {
    const captions = this.captions().split('\n');
    return this.urls().split('\n').map((value, index) => ({ url: safeImageUrl(value), caption: captions[index] ?? '' })).filter(item => !!item.url);
  });
}

/** The Core events and commands that reach the window, by the name `nelvi.nxsh` declares; returns the unsubscribe function. */
export const NELVI_NEXA_HOST_EVENTS = new InjectionToken<((name: string, deliver: (value: string) => void) => () => void) | null>('NELVI_NEXA_HOST_EVENTS', { providedIn: 'root', factory: () => null });

/**
 * Hears a host event while it is on the page and draws nothing, for example `nelvi::CommandInvoked`. A program with
 * a large view uses it instead of `subscribeHost`: with an open subscription the VM traces all its values for every
 * expression of the view.
 */
@Component({ selector: 'nx-host-event', changeDetection: ChangeDetectionStrategy.OnPush, encapsulation: ViewEncapsulation.None, template: '' })
export class NelviNexaHostEventComponent {
  readonly name = input('');
  readonly raised = output<string>();
  private readonly source = inject(NELVI_NEXA_HOST_EVENTS);
  constructor() {
    effect(cleanup => { const stop = this.source?.(this.name(), value => this.raised.emit(value)); if (stop) cleanup(stop); });
  }
}

/** By the name `nelvi-ui.nxsh` registers them. */
export const NELVI_NEXA_UI_COMPONENTS: Readonly<Record<string, Type<unknown>>> = {
  stack: NelviNexaStackComponent, section: NelviNexaSectionComponent, toolbar: NelviNexaToolbarComponent,
  text: NelviNexaTextComponent, heading: NelviNexaHeadingComponent, status: NelviNexaStatusComponent,
  button: NelviNexaButtonComponent, list: NelviNexaListComponent, empty: NelviNexaEmptyComponent,
  record: NelviNexaRecordComponent, property: NelviNexaPropertyComponent,
  field: NelviNexaFieldComponent, checkbox: NelviNexaCheckboxComponent,
  form: NelviNexaFormComponent, wallpaperPicker: NelviNexaWallpaperPickerComponent, photoSearch: NelviNexaPhotoSearchComponent, photoCard: NelviNexaPhotoCardComponent,
  metricCard: NelviNexaMetricCardComponent, page: NelviNexaPageComponent, propertyList: NelviNexaPropertyListComponent, tileGrid: NelviNexaTileGridComponent, tile: NelviNexaTileComponent, listRow: NelviNexaListRowComponent,
  fileList: NelviNexaFileListComponent, fileRow: NelviNexaFileRowComponent,
  dropZone: NelviNexaDropZoneComponent, mediaStrip: NelviNexaMediaStripComponent,
  tabs: NelviNexaTabsComponent, searchField: NelviNexaSearchFieldComponent, filePreview: NelviNexaFilePreviewComponent,
  terminalView: NelviNexaTerminalViewComponent, composeVisual: NelviComposeVisualComponent, hostEvent: NelviNexaHostEventComponent,
  dialog: NelviNexaDialogComponent, splitView: NelviNexaSplitViewComponent, pane: NelviNexaPaneComponent,
};
