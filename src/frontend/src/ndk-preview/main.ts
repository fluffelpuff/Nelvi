import 'zone.js';
import { bootstrapApplication } from '@angular/platform-browser';
import { ChangeDetectionStrategy, Component, computed, inject, provideZoneChangeDetection, signal } from '@angular/core';
import type { App } from '@nexa/web';
import { NELVI_NEXA_PROFILE_UI } from '../app/apps/nexa/nelvi-nexa-service';
import { createNelviNexaWindowHost } from '../app/apps/nexa/nelvi-nexa-window-host';
import { NelviNexaWindowComponent, type NelviNexaWindowHost } from '../app/apps/nexa/nelvi-nexa-window.component';
import { NelviNexaStylesComponent } from '../app/apps/nexa/nelvi-nexa-styles.component';
import { NelviLocaleService } from '../app/core/nelvi-locale.service';
import { NelviThemeService } from '../app/core/nelvi-theme.service';

/** The state `ndk dev --preview` serves (ndk/internal/preview). */
interface Snapshot {
  revision: number;
  ok: boolean;
  error?: string;
  appId?: string;
  appName?: string;
  /** The compiled program, base64. */
  program?: string;
  translations?: Record<string, string>;
  windows?: { id: string; title: string; initial: boolean; width?: number; height?: number }[];
}

/**
 * The preview of the NDK: the program of an application in the window component and
 * with the tags of the Workspace. There is no Core, so its functions answer an error.
 */
@Component({
  selector: 'ndk-preview',
  standalone: true,
  imports: [NelviNexaWindowComponent, NelviNexaStylesComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<nelvi-nexa-styles />
<header><strong>{{ snapshot()?.appName || 'Nelvi NDK Preview' }}</strong><span>{{ status() }}</span>
@for (command of commands(); track command.id) {<button type="button" (click)="run(command.id)">{{ command.label }}</button>}</header>
<main>@for (window of windows(); track window.key) {
<section [style.width.px]="window.width || 850" [style.height.px]="window.height || 580"><h1>{{ titles()[window.id] ?? window.title }}</h1>
<div class="content"><div class="nx-root"><nelvi-nexa-window [program]="window.program" [host]="window.host" (failed)="log('error', $event.message)" /></div></div></section>}
</main>
<pre role="log" aria-live="polite">{{ messages().join('\\n') }}</pre>`,
  styles: [`:host{display:flex;flex-direction:column;height:100vh}
header{display:flex;gap:12px;align-items:center;padding:10px 16px;background:var(--nelvi-surface);color:var(--nelvi-text)}
main{flex:1;overflow:auto;display:flex;flex-wrap:wrap;gap:16px;padding:16px;align-content:flex-start}
section{display:flex;flex-direction:column;max-width:100%;border:1px solid var(--nelvi-border);border-radius:12px;overflow:hidden;background:var(--nelvi-surface)}
h1{margin:0;padding:8px 14px;font-size:13px;text-align:center}
.content{position:relative;display:flex;flex-direction:column;flex:1;min-height:0;overflow:auto}
pre{margin:0;height:120px;overflow:auto;padding:8px 16px;background:var(--nelvi-surface);color:var(--nelvi-text);white-space:pre-wrap}`],
})
class NdkPreviewComponent {
  private readonly locale = inject(NelviLocaleService);
  protected readonly snapshot = signal<Snapshot | undefined>(undefined);
  protected readonly messages = signal<readonly string[]>([]);
  protected readonly titles = signal<Readonly<Record<string, string>>>({});
  protected readonly commands = signal<readonly { id: string; label: string }[]>([]);
  private readonly opened = signal<readonly string[]>([]);
  private readonly commandListeners = new Set<(id: string) => void>();
  private hosts: { dispose(): void }[] = [];

  protected readonly status = computed(() => {
    const snapshot = this.snapshot();
    return !snapshot ? 'Loading …' : snapshot.ok ? `Revision ${snapshot.revision} · Core functions are not available` : 'Build failed';
  });
  /** One entry per window of this revision: opening a window must not restart the others. */
  private readonly prepared = computed(() => {
    const snapshot = this.snapshot();
    if (!snapshot?.program) return [];
    const program: App = { binary: Uint8Array.from(atob(snapshot.program), char => char.charCodeAt(0)), profile: NELVI_NEXA_PROFILE_UI };
    return (snapshot.windows ?? []).map(window => ({ ...window, key: `${snapshot.revision} ${window.id}`, program, host: this.host(window.id) }));
  });
  protected readonly windows = computed(() => this.prepared().filter(window => this.opened().includes(window.id)));

  constructor() {
    inject(NelviThemeService).apply('system');
    new EventSource('/events').addEventListener('reload', () => { void this.reload(); });
  }

  protected run(id: string): void { for (const listener of [...this.commandListeners]) listener(id); }

  protected log(level: string, message: string): void {
    this.messages.update(list => [`${new Date().toLocaleTimeString()} ${level}: ${message}`, ...list].slice(0, 100));
  }

  private async reload(): Promise<void> {
    const snapshot = await (await fetch('/api/preview', { cache: 'no-store' })).json() as Snapshot;
    if (snapshot.revision === this.snapshot()?.revision) return;
    for (const host of this.hosts) host.dispose();
    this.hosts = [];
    this.titles.set({});
    this.commands.set([]);
    const windows = snapshot.windows ?? [];
    this.opened.set(windows.filter(window => window.initial).map(window => window.id));
    this.snapshot.set(snapshot);
    if (snapshot.error) this.log('error', snapshot.error);
  }

  private host(windowId: string): NelviNexaWindowHost {
    const offline = (what: string) => new Error(`${what} is not available in the preview; test it in Nelvi`);
    const translate = (key: string, parameters: Record<string, unknown> = {}) =>
      (this.snapshot()?.translations?.[key] ?? this.locale.t(key)).replace(/\{([A-Za-z0-9_.-]+)\}/g, (_match, name: string) => String(parameters[name] ?? ''));
    const host = createNelviNexaWindowHost({
      request: () => Promise.reject(new Error('unreachable')),
      // The host refuses every Core method, like one an application may not call.
      apiMethods: new Set(),
      on: () => () => undefined,
      canForwardEvent: () => false,
      onLocale: () => () => undefined,
      onCommand: listener => { this.commandListeners.add(listener); return () => { this.commandListeners.delete(listener); }; },
      shell: {
        setCommand: command => this.commands.update(list => [...list.filter(entry => entry.id !== command.id), command]),
        patchCommand: () => undefined,
        pickFiles: () => Promise.reject(offline('File selection')),
        uploadFile: () => Promise.reject(offline('Upload')),
        openFile: () => { throw offline('Opening files'); },
        openSystemSurface: () => { throw offline('A system surface'); },
        setChrome: () => undefined,
        setStatus: text => { if (text) this.log('status', text); },
        // The preview has no close confirmation for unsaved changes.
        setUnsaved: () => undefined,
        openWindow: windowType => {
          if (!this.snapshot()?.windows?.some(window => window.id === windowType)) throw new Error(`Unknown window ${windowType}`);
          this.opened.update(list => list.includes(windowType) ? list : [...list, windowType]);
          return windowType;
        },
        setWindowTitle: title => this.titles.update(titles => ({ ...titles, [windowId]: title })),
        closeWindow: () => { this.opened.update(list => list.filter(id => id !== windowId)); return true; },
        notify: (message, tone) => this.log(tone ?? 'info', message),
        translate,
        locale: () => this.locale.resolved(),
        formatDateTime: value => this.locale.formatDateTime(value),
        formatNumber: (value, maximumFractionDigits) => this.locale.formatNumber(value, { maximumFractionDigits }),
        formatBytes: value => this.locale.formatBytes(value),
        launchParameters: () => ({}),
        applySettings: () => Promise.resolve(),
        previewAppearance: () => undefined,
      },
    });
    this.hosts.push(host);
    return host;
  }
}

bootstrapApplication(NdkPreviewComponent, { providers: [provideZoneChangeDetection({ eventCoalescing: true })] })
  .catch(error => console.error('Nelvi NDK preview failed', error));
