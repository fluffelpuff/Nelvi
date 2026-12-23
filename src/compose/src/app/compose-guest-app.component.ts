import { ChangeDetectionStrategy, Component, computed, input, signal } from '@angular/core';
import type { App } from '@nexa/web';
import type { NelviNexaShell } from '../../../frontend/src/app/apps/nexa/nelvi-nexa-bridge';
import { NELVI_NEXA_PROFILE_UI } from '../../../frontend/src/app/apps/nexa/nelvi-nexa-service';
import { NelviNexaStylesComponent } from '../../../frontend/src/app/apps/nexa/nelvi-nexa-styles.component';
import { NelviNexaWindowComponent, type NelviNexaWindowHost } from '../../../frontend/src/app/apps/nexa/nelvi-nexa-window.component';

/** A program a visitor of the website may run, as the Core delivered it. */
export interface ComposeGuestApp { readonly program: Uint8Array; readonly title: string; readonly parameters: Readonly<Record<string, unknown>> }
export type ComposeCoreRequest = (method: string, params: Record<string, unknown>) => Promise<unknown>;

const notHere = (): never => { throw new Error('This function is not available on a website'); };

/**
 * Runs a signed Nelvi app on a public website, in the page itself and without a frame.
 * A guest program has no Core method. After a visitor has signed in, `request` passes on
 * the methods the Core allows for exactly this app on this page; the Core checks every call.
 */
@Component({
  selector: 'nelvi-compose-guest-app',
  standalone: true,
  host: { class: 'nelvi-nexa-standard-host' },
  imports: [NelviNexaWindowComponent, NelviNexaStylesComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<nelvi-nexa-styles />@if (error()) {<p role="alert">Die App wurde wegen eines Fehlers beendet.</p>} @else {<div class="nx-root"><nelvi-nexa-window [program]="program()" [host]="host" (failed)="error.set(true)" /></div>}@if (message(); as text) {<p class="message" role="status">{{ text }}</p>}`,
  // The app uses the colors of the website and the sizes of the Workspace.
  styles: [`:host{display:block;flex:1;position:relative;min-width:0;--nelvi-hit-target:40px;--nelvi-control-height:42px;--nelvi-action-height:32px;--nelvi-action-height-compact:28px;--nelvi-action-radius:9px;--nelvi-action-gap:6px;--nelvi-action-inline-padding:10px;--nelvi-transition-fast:.14s ease;--nelvi-control-neutral-background:var(--compose-surface,#fff);--nelvi-control-neutral-hover:var(--nelvi-surface-hover);--nelvi-control-neutral-border:var(--nelvi-border);--nelvi-control-focus-shadow:0 0 0 3px var(--nelvi-focus-ring);--nelvi-focus-ring:color-mix(in srgb,var(--compose-accent,#2459b5) 20%,transparent);--nelvi-accent-soft:color-mix(in srgb,var(--compose-accent,#2459b5) 10%,var(--compose-surface,#fff));--nelvi-accent:var(--compose-accent,#2459b5);--nelvi-accent-strong:var(--compose-accent,#2459b5);--nelvi-text:var(--compose-text,#1d2639);--nelvi-text-secondary:color-mix(in srgb,var(--compose-text,#1d2639) 72%,transparent);--nelvi-text-tertiary:color-mix(in srgb,var(--compose-text,#1d2639) 55%,transparent);--nelvi-surface:var(--compose-surface,#fff);--nelvi-surface-raised:var(--compose-surface,#fff);--nelvi-surface-content:var(--compose-surface,#fff);--nelvi-surface-secondary:color-mix(in srgb,var(--compose-text,#1d2639) 5%,var(--compose-surface,#fff));--nelvi-surface-hover:color-mix(in srgb,var(--compose-text,#1d2639) 7%,var(--compose-surface,#fff));--nelvi-border-subtle:color-mix(in srgb,var(--compose-text,#1d2639) 12%,transparent);--nelvi-border:color-mix(in srgb,var(--compose-text,#1d2639) 20%,transparent);--nelvi-border-strong:color-mix(in srgb,var(--compose-text,#1d2639) 32%,transparent);--nelvi-danger:#b42335;--nelvi-warning:#9a5b00;--nelvi-success-strong:#167049}.message{margin:12px 0 0;font-size:14px}`],
})
export class ComposeGuestAppComponent {
  readonly app = input.required<ComposeGuestApp>();
  readonly request = input<ComposeCoreRequest | null>(null);
  protected readonly error = signal(false);
  protected readonly message = signal('');
  protected readonly program = computed<App>(() => ({ binary: this.app().program, profile: NELVI_NEXA_PROFILE_UI }));

  private messageTimer?: ReturnType<typeof setTimeout>;

  private readonly shell: NelviNexaShell = {
    notify: message => {
      this.message.set(message);
      clearTimeout(this.messageTimer);
      this.messageTimer = setTimeout(() => this.message.set(''), 5000);
    },
    locale: () => navigator.language,
    translate: (key, parameters = {}) => key.replace(/\{([A-Za-z0-9_.-]+)\}/g, (_all, name: string) => String(parameters[name] ?? '')),
    formatDateTime: value => { const date = new Date(value); return Number.isNaN(date.getTime()) ? value : date.toLocaleString(); },
    formatNumber: (value, maximumFractionDigits) => value.toLocaleString(undefined, { maximumFractionDigits }),
    formatBytes: value => value < 1024 ? `${value} B` : value < 1024 ** 2 ? `${(value / 1024).toFixed(1)} KB` : `${(value / 1024 ** 2).toFixed(1)} MB`,
    launchParameters: () => this.app().parameters,
    // A website has no window around the app: nothing to rename, close or command.
    setWindowTitle: () => undefined, closeWindow: () => false, setChrome: () => undefined, setStatus: () => undefined, setUnsaved: () => undefined,
    setCommand: () => undefined, patchCommand: () => undefined,
    openWindow: notHere, openSystemSurface: notHere, openFile: notHere, previewAppearance: notHere,
    pickFiles: async () => notHere(), uploadFile: async () => notHere(), applySettings: async () => notHere(),
  };

  protected readonly host: NelviNexaWindowHost = {
    shell: this.shell,
    requestApi: (method, params) => this.request()?.(method, params) ?? Promise.reject(new Error('This app has no access to Nelvi here')),
    subscribeEvent: () => () => undefined,
    subscribeCommand: () => () => undefined,
  };
}
