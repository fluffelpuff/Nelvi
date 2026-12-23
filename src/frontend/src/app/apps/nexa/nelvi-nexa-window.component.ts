import { ChangeDetectionStrategy, Component, DestroyRef, InjectionToken, Type, effect, inject, input, output } from '@angular/core';
import { NEXA_CONFIG, NexaService, NexaViewComponent, type NexaConfig } from '@nexa/angular';
import type { App } from '@nexa/web';
import { NELVI_NEXA_EVENTS } from './nelvi-nexa-api.generated';
import { NELVI_NEXA_HOST_EVENTS, NELVI_NEXA_UI_COMPONENTS } from './nelvi-nexa-components';
import { NELVI_NEXA_COMMAND_EVENT, nelviNexaBridgeFunctions, type NelviNexaShell } from './nelvi-nexa-bridge';
import { nelviNexaEvents, nelviNexaFunctions, type NelviNexaHost } from './nelvi-nexa-host';
import { NELVI_NEXA_DISABLED_FEATURES, NelviNexaService, isLateNexaDelivery } from './nelvi-nexa-service';
import { NelviNexaVmService } from './nelvi-nexa-vm.service';

/** What one application window gives its Nexa program. */
export interface NelviNexaWindowHost extends NelviNexaHost {
  /** The window shell: title, windows, notifications, language. */
  readonly shell: NelviNexaShell;
  /** Delivers Core events (by topic) while the window is open; returns the unsubscribe function. */
  subscribeEvent(topic: string, deliver: () => void): () => void;
  /** Delivers the id of a command the user ran (palette, menu, shortcut); returns the unsubscribe function. */
  subscribeCommand(deliver: (id: string) => void): () => void;
}

/** The Angular components that draw the tags a Nexa program uses, by the name `#registry` declares. */
export const NELVI_NEXA_COMPONENTS = new InjectionToken<Record<string, Type<unknown>>>('NELVI_NEXA_COMPONENTS', { providedIn: 'root', factory: () => ({ ...NELVI_NEXA_UI_COMPONENTS }) });

const TICK_MS = 250;

class WindowState {
  host: NelviNexaWindowHost | undefined;
  private readonly listeners = new Set<{ name: string; deliver: (value: string) => void }>();
  /** For the tag `hostEvent`. */
  listen(name: string, deliver: (value: string) => void): () => void {
    const entry = { name, deliver };
    this.listeners.add(entry);
    return () => { this.listeners.delete(entry); };
  }
  raise(name: string, value: string): void { [...this.listeners].filter(entry => entry.name === name).forEach(entry => entry.deliver(value)); }
}

/**
 * Runs one compiled Nexa program for one window. Every window has its own VM, its own
 * host functions and its own event subscriptions, so a program only ever acts with
 * the rights of the window that started it; the Core still authorizes every call.
 */
@Component({
  selector: 'nelvi-nexa-window',
  standalone: true,
  imports: [NexaViewComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  providers: [
    { provide: WindowState, useFactory: () => new WindowState() },
    {
      provide: NEXA_CONFIG,
      useFactory: (): NexaConfig => {
        const state = inject(WindowState);
        const host: NelviNexaHost = {
          requestApi: (method, params) => {
            if (!state.host) return Promise.reject(new Error('Nexa window has no host'));
            return state.host.requestApi(method, params);
          },
        };
        return {
          components: inject(NELVI_NEXA_COMPONENTS),
          functions: {
            ...nelviNexaFunctions(host),
            ...nelviNexaBridgeFunctions(() => { if (!state.host) throw new Error('Nexa window has no host'); return state.host.shell; }),
          },
          events: [...nelviNexaEvents, NELVI_NEXA_COMMAND_EVENT],
          disabledFeatures: [...NELVI_NEXA_DISABLED_FEATURES],
          tickMs: TICK_MS,
          // The VM loaded once at login (NelviNexaVmService). The runtime
          // accepts a loaded WebAssembly.Module; NexaConfig only declares
          // URL and bytes, hence the cast. Undefined: the embedded VM is used.
          wasm: inject(NelviNexaVmService).prepared as unknown as NexaConfig['wasm'],
        };
      },
    },
    { provide: NELVI_NEXA_HOST_EVENTS, useFactory: () => { const state = inject(WindowState); return state.listen.bind(state); } },
    { provide: NexaService, useClass: NelviNexaService },
  ],
  template: '<nexa-view [program]="program()" (failed)="report($event)" />',
})
export class NelviNexaWindowComponent {
  readonly program = input.required<App>();
  readonly host = input.required<NelviNexaWindowHost>();
  /** The program could not start or stopped with an error. */
  readonly failed = output<Error>();

  private readonly state = inject(WindowState);
  private readonly nexa = inject(NexaService);

  constructor() {
    let release: (() => void)[] = [];
    effect(() => {
      const host = this.host();
      this.state.host = host;
      release.forEach(fn => fn());
      const fail = (error: unknown) => this.report(error);
      release = [
        ...Object.entries(NELVI_NEXA_EVENTS).map(([topic, name]) =>
          host.subscribeEvent(topic, () => { this.state.raise(name, ''); void this.nexa.emit(name).catch(fail); })),
        host.subscribeCommand(id => { this.state.raise(NELVI_NEXA_COMMAND_EVENT, id); void this.nexa.emit(NELVI_NEXA_COMMAND_EVENT, id).catch(fail); }),
      ];
    });
    inject(DestroyRef).onDestroy(() => { release.forEach(fn => fn()); release = []; this.state.host = undefined; });
  }

  protected report(error: unknown): void {
    if (!isLateNexaDelivery(error)) this.failed.emit(error instanceof Error ? error : new Error(String(error)));
  }
}
