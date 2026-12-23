import { ChangeDetectionStrategy, Component, ViewEncapsulation, computed, forwardRef, inject, input, output } from '@angular/core';
import { NEXA_CONFIG, NexaService, NexaViewComponent, type NexaConfig } from '@nexa/angular';
import type { App } from '@nexa/web';
import { NELVI_NEXA_DISABLED_FEATURES, NELVI_NEXA_PROFILE_UI, NelviNexaService, isLateNexaDelivery } from '../../../frontend/src/app/apps/nexa/nelvi-nexa-service';
import { COMPOSE_PAGE, COMPOSE_PAGE_COMPONENTS, type ComposePageContext } from './compose-page-tags';

/**
 * Runs the program the Core compiled for a published page. The program gets no host
 * functions at all: it can only change its own values and draw the tags of a page.
 */
@Component({
  selector: 'nelvi-compose-page',
  standalone: true,
  imports: [NexaViewComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  encapsulation: ViewEncapsulation.None,
  providers: [
    { provide: NEXA_CONFIG, useFactory: (): NexaConfig => ({ components: { ...COMPOSE_PAGE_COMPONENTS }, disabledFeatures: [...NELVI_NEXA_DISABLED_FEATURES], tickMs: 0 }) },
    { provide: NexaService, useClass: NelviNexaService },
    { provide: COMPOSE_PAGE, useFactory: () => inject(forwardRef(() => ComposePageComponent)).page },
  ],
  template: '<nexa-view [program]="app()" (failed)="report($event)" />',
  styleUrl: './compose-page.scss',
})
export class ComposePageComponent {
  readonly program = input.required<Uint8Array>();
  readonly page = input.required<ComposePageContext>();
  readonly failed = output<Error>();
  protected readonly app = computed<App>(() => ({ binary: this.program(), profile: NELVI_NEXA_PROFILE_UI }));

  protected report(error: unknown): void { if (!isLateNexaDelivery(error)) this.failed.emit(error instanceof Error ? error : new Error(String(error))); }
}
