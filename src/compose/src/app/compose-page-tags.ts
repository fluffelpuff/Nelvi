/**
 * The components behind the tags of published pages (backend/internal/composepage/page.nxsh).
 * They are dumb: the Nexa program of the page holds the values and actions. The Core has
 * validated all content; addresses are checked once more before they reach a link or image.
 */
import { ChangeDetectionStrategy, Component, InjectionToken, computed, inject, input, output, type Signal, type Type } from '@angular/core';
import { NexaSlotComponent } from '@nexa/angular';
import { composeMetrics, composeSafeImage } from '../../../frontend/src/app/apps/nexa/nelvi-compose-visual-policy';
import { ComposeAppMountComponent } from './compose-app-mount.component';
import type { ComposeEntityCollection } from './compose-entity-collection.component';
import type { ComposeEntityForm } from './compose-entity-form.component';
import { ComposeInteractiveComponent, type ComposeInteraction } from './compose-interactive.component';
import { ComposeSubmissionFormComponent, type ComposeSubmissionForm } from './compose-submission-form.component';

/** What the tags need to know about the page around the program. */
export interface ComposePageContext {
  readonly path: string;
  readonly navigation: readonly { path: string; title: string }[];
  readonly tokens: unknown;
}
export const COMPOSE_PAGE = new InjectionToken<Signal<ComposePageContext>>('COMPOSE_PAGE');

interface ButtonLook { background: string; foreground: string; radius: number; paddingX: number; paddingY: number; fontWeight: number; hover: string }

const base = { standalone: true, changeDetection: ChangeDetectionStrategy.OnPush } as const;
const SITE_PATH = /^\/(?:[a-z0-9-]+(?:\/[a-z0-9-]+)*)?$/;
const parsed = <T>(json: string): T | null => json && json !== 'null' ? JSON.parse(json) as T : null;
const external = (value: string): boolean => value.startsWith('https://');
const safeHref = (value: string): string => {
  if (SITE_PATH.test(value)) return value;
  try { const url = new URL(value); return url.protocol === 'https:' && !url.username && !url.password && !url.hash ? value : '/'; }
  catch { return '/'; }
};

@Component({ ...base, selector: 'page-root', imports: [NexaSlotComponent],
  template: `<div class="page-root" [class.page-mobile-collapse]="look().gridCollapse === 'mobile'" [style.--page-content-width.px]="look().contentWidth" [style.--page-heading-max.px]="look().heading" [style.--page-hero-max.px]="look().hero" [style.--page-body-size.px]="look().body" [style.--page-corner.px]="look().corner" [style.--page-section-gap.px]="look().sectionGap"><nexa-slot name="content" /></div>` })
export class ComposePageRootComponent {
  private readonly page = inject(COMPOSE_PAGE);
  protected readonly look = computed(() => composeMetrics(this.page().tokens));
}

@Component({ ...base, selector: 'page-section', imports: [NexaSlotComponent],
  template: `<section class="page-section" [class.page-section-wide]="width() === 'extended'" [class.page-width-narrow]="width() === 'narrow'" [class.page-width-standard]="width() === 'standard'" [class.page-width-wide]="width() === 'wide'"><nexa-slot name="content" /></section>` })
export class ComposePageSectionComponent { readonly width = input(''); }

@Component({ ...base, selector: 'page-layout', imports: [NexaSlotComponent],
  template: `<div class="page-layout" [class.page-layout-grid]="columns() > 0" [class.page-columns-three]="columns() === 3" [class.page-gap-small]="gap() === 'small'" [class.page-gap-large]="gap() === 'large'" [class.page-break-tablet]="collapse() === 'tablet'" [class.page-break-mobile]="collapse() === 'mobile'"><nexa-slot name="content" /></div>` })
export class ComposePageLayoutComponent { readonly columns = input(0); readonly gap = input(''); readonly collapse = input(''); }

@Component({ ...base, selector: 'page-card', imports: [NexaSlotComponent], template: '<article class="page-card"><nexa-slot name="content" /></article>' })
export class ComposePageCardComponent {}

@Component({ ...base, selector: 'page-container', imports: [NexaSlotComponent],
  template: `<div class="page-container" [class.page-container-muted]="muted()" [class.page-width-narrow]="width() === 'narrow'" [class.page-width-standard]="width() === 'standard'" [class.page-width-wide]="width() === 'wide'"><nexa-slot name="content" /></div>` })
export class ComposePageContainerComponent { readonly width = input(''); readonly muted = input(false); }

@Component({ ...base, selector: 'page-heading',
  template: `@switch (level()) { @case (1) { <h1 class="page-heading" [class.page-heading-hero]="hero()">{{ value() }}</h1> } @case (2) { <h2 class="page-heading">{{ value() }}</h2> } @default { <h3 class="page-heading">{{ value() }}</h3> } }` })
export class ComposePageHeadingComponent { readonly level = input(2); readonly hero = input(false); readonly value = input(''); }

@Component({ ...base, selector: 'page-text', template: '<p class="page-text" [class.page-text-muted]="muted()">{{ value() }}</p>' })
export class ComposePageTextComponent { readonly value = input(''); readonly muted = input(false); }

/** A link, or with an action of the page a button. `look` is the published button template. */
@Component({ ...base, selector: 'page-button',
  template: `@if (active()) {<button type="button" [class]="classes()" [style]="styles()" (click)="press.emit()">{{ label() }}</button>} @else {<a [class]="classes()" [style]="styles()" [href]="safeHref(href())" [attr.rel]="external(href()) ? 'noopener noreferrer' : null">{{ label() }}</a>}` })
export class ComposePageButtonComponent {
  readonly label = input(''); readonly href = input(''); readonly active = input(false); readonly secondary = input(false); readonly look = input('');
  readonly press = output<void>();
  protected readonly safeHref = safeHref;
  protected readonly external = external;
  private readonly template = computed(() => parsed<ButtonLook>(this.look()));
  protected readonly classes = computed(() => {
    const hover = this.template()?.hover;
    return 'page-button' + (this.secondary() ? ' page-button-secondary' : '') + (hover === 'strong' || hover === 'none' ? ` page-button-hover-${hover}` : '');
  });
  protected readonly styles = computed(() => {
    const look = this.template();
    return look && { 'background-color': look.background, color: look.foreground, 'border-radius': `${look.radius}px`, padding: `${look.paddingY}px ${look.paddingX}px`, 'font-weight': String(look.fontWeight) };
  });
}

@Component({ ...base, selector: 'page-link',
  template: `<a class="page-link" [href]="safeHref(href())" [attr.rel]="external(href()) ? 'noopener noreferrer' : null">{{ label() }}</a>` })
export class ComposePageLinkComponent {
  readonly label = input(''); readonly href = input('');
  protected readonly safeHref = safeHref;
  protected readonly external = external;
}

@Component({ ...base, selector: 'page-image',
  template: `@if (address()) {<figure class="page-media" [class.page-media-square]="aspect() === 'square'" [class.page-media-portrait]="aspect() === 'portrait'" [class.page-media-natural]="aspect() === 'natural'" [class.page-media-contain]="fit() === 'contain'"><div class="page-media-frame"><img [src]="address()" [alt]="alt()" loading="lazy" decoding="async" referrerpolicy="no-referrer" /></div>@if (caption()) {<figcaption>{{ caption() }}</figcaption>}</figure>}` })
export class ComposePageImageComponent {
  readonly src = input(''); readonly alt = input(''); readonly caption = input(''); readonly fit = input(''); readonly aspect = input('');
  protected readonly address = computed(() => composeSafeImage(this.src()));
}

@Component({ ...base, selector: 'page-divider', template: '<hr class="page-divider" />' })
export class ComposePageDividerComponent {}

@Component({ ...base, selector: 'page-navigation',
  template: `<nav class="page-navigation" aria-label="Seitennavigation">@for (link of page().navigation; track link.path) {<a [href]="safeHref(link.path)" [attr.aria-current]="link.path === page().path ? 'page' : null">{{ link.title }}</a>}</nav>` })
export class ComposePageNavigationComponent {
  protected readonly page = inject(COMPOSE_PAGE);
  protected readonly safeHref = safeHref;
}

/** A form whose values stay on the page: submitting runs its action and sends nothing. */
@Component({ ...base, selector: 'page-form', imports: [NexaSlotComponent],
  template: '<form class="page-form" (submit)="$event.preventDefault(); submit.emit()"><nexa-slot name="content" /><button class="page-button page-form-submit" type="submit">{{ label() }}</button></form>' })
export class ComposePageFormComponent { readonly label = input(''); readonly submit = output<void>(); }

@Component({ ...base, selector: 'page-input',
  template: `<label class="page-field"><span>{{ label() }}</span>@if (kind() === 'textarea') {<textarea [value]="value()" [placeholder]="placeholder()" [required]="required()" maxlength="240" rows="4" (input)="change.emit(text($event))"></textarea>} @else {<input [type]="kind() === 'email' ? 'email' : 'text'" [value]="value()" [placeholder]="placeholder()" [required]="required()" maxlength="240" (input)="change.emit(text($event))" />}</label>` })
export class ComposePageInputComponent {
  readonly label = input(''); readonly kind = input('text'); readonly placeholder = input(''); readonly required = input(false); readonly value = input('');
  readonly change = output<string>();
  protected readonly text = (event: Event): string => (event.target as HTMLInputElement | HTMLTextAreaElement).value;
}

@Component({ ...base, selector: 'page-submission-form', imports: [ComposeSubmissionFormComponent],
  template: '@if (form(); as value) {<nelvi-compose-submission-form [config]="value" [path]="page().path" [slot]="position()" />}' })
export class ComposePageSubmissionFormComponent {
  readonly config = input(''); readonly position = input('');
  protected readonly page = inject(COMPOSE_PAGE);
  protected readonly form = computed(() => parsed<ComposeSubmissionForm>(this.config()));
}

@Component({ ...base, selector: 'page-interactive', imports: [ComposeInteractiveComponent],
  template: '@if (interaction(); as value) {<nelvi-compose-interactive [config]="value" [slot]="position()" />}' })
export class ComposePageInteractiveComponent {
  readonly config = input(''); readonly position = input('');
  protected readonly interaction = computed(() => parsed<ComposeInteraction>(this.config()));
}

@Component({ ...base, selector: 'page-collection',
  template: `<section class="page-collection" [class.is-list]="!cards()" [attr.aria-label]="title() || 'Öffentliche Inhalte'"><h2>{{ title() }}</h2>@for (item of entries(); track $index) {<article class="page-item"><h3>@if (item.href) {<a [href]="safeHref(item.href)">{{ item.title }}</a>} @else {{{ item.title }}}</h3>@if (item.summary) {<p>{{ item.summary }}</p>}</article>}</section>` })
export class ComposePageCollectionComponent {
  readonly title = input(''); readonly cards = input(true); readonly items = input('');
  protected readonly safeHref = safeHref;
  protected readonly entries = computed(() => parsed<{ title: string; summary?: string; href?: string }[]>(this.items()) ?? []);
}

/** Names only the place of an app; the Core decides which app belongs there and who may use it. */
@Component({ ...base, selector: 'page-app', imports: [ComposeAppMountComponent],
  template: `<div class="page-app" role="region" aria-label="Eingebettete Nelvi App"><nelvi-compose-app-mount [path]="page().path" [slot]="position()" [display]="display() === 'page' ? 'page' : 'inline'" [visitorEntry]="visitorEntry() === 'register' ? 'register' : 'login'" [entityForm]="form()" [entityCollection]="collection()" /></div>` })
export class ComposePageAppComponent {
  readonly position = input(''); readonly display = input('inline'); readonly visitorEntry = input('login');
  readonly entityForm = input(''); readonly entityCollection = input('');
  protected readonly page = inject(COMPOSE_PAGE);
  protected readonly form = computed(() => parsed<ComposeEntityForm>(this.entityForm()));
  protected readonly collection = computed(() => parsed<ComposeEntityCollection>(this.entityCollection()));
}

/** By the names page.nxsh registers. */
export const COMPOSE_PAGE_COMPONENTS: Readonly<Record<string, Type<unknown>>> = {
  pageRoot: ComposePageRootComponent, pageSection: ComposePageSectionComponent, pageLayout: ComposePageLayoutComponent,
  pageCard: ComposePageCardComponent, pageContainer: ComposePageContainerComponent, pageHeading: ComposePageHeadingComponent,
  pageText: ComposePageTextComponent, pageButton: ComposePageButtonComponent, pageLink: ComposePageLinkComponent,
  pageImage: ComposePageImageComponent, pageDivider: ComposePageDividerComponent, pageNavigation: ComposePageNavigationComponent,
  pageForm: ComposePageFormComponent, pageInput: ComposePageInputComponent, pageSubmissionForm: ComposePageSubmissionFormComponent,
  pageInteractive: ComposePageInteractiveComponent, pageCollection: ComposePageCollectionComponent, pageApp: ComposePageAppComponent,
};
