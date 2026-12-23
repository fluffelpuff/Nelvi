import { ChangeDetectionStrategy, ChangeDetectorRef, Component, OnDestroy, OnInit, forwardRef, inject, input, output, DestroyRef } from '@angular/core';
import { ABI_FINGERPRINT, ABI_VERSION, VmError, type App } from '@nexa/web';
import { registerWorkspaceInspector, workspaceDiagnostic } from '../../core/workspace-diagnostics';
import { NelviAppResourceManagerService } from '../../core/nelvi-app-resource-manager.service';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { createNelviTerminalSessionHost } from './nelvi-terminal-session';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviLanguageTransitionService } from '../../core/nelvi-language-transition.service';
import { NelviThemeService } from '../../core/nelvi-theme.service';
import { NELVI_WALLPAPERS } from '../../core/nelvi-wallpapers';
import { applyNelviSettings, type NelviSettingsAnswer } from '../../core/nelvi-settings-apply';
import { NelviWebSocketService } from '../../core/nelvi-websocket.service';
import { NelviAppRuntimeService, type NelviAppLifecycle, type NelviAppUnsavedChangesHandle, type NelviAppWindowDescriptor } from '../runtime/nelvi-app-runtime.service';
import { NelviWindowManagerService } from '../../shell/window-manager/nelvi-window-manager.service';
import { NelviCommandService } from '../../ui/commands/nelvi-command.service';
import { NelviWindowUiService } from '../../ui/ribbon/nelvi-window-ui.service';
import type { NelviNexaAppearanceField, NelviNexaCommand } from './nelvi-nexa-bridge';
import type { NelviUiCommandRegistration } from '../../ui/commands/nelvi-command.models';
import { createNelviNexaWindowHost, loadAppCallableMethods } from './nelvi-nexa-window-host';
import type { NelviFileDialogOptions } from '../../shell/dialog/nelvi-dialog.service';
import { NelviDialogService } from '../../shell/dialog/nelvi-dialog.service';
import { NelviCoreApiService } from '../../core/nelvi-core-api.service';
import { createUniqueUploadToken, uniqueFileUploadPath } from './nelvi-upload-path';
import { NELVI_NEXA_DIALOG_PRESENTER, NELVI_NEXA_FILES, type NelviNexaDialogPresenter, NELVI_NEXA_TERMINAL, type NelviNexaTerminal, NELVI_NEXA_WALLPAPERS, type NelviNexaWallpapers, NELVI_NEXA_SELECTION, NELVI_NEXA_FRAME, type NelviNexaFrame, NELVI_NEXA_LAUNCHER, type NelviNexaLauncher } from './nelvi-nexa-components';
import { NelviNexaStylesComponent } from './nelvi-nexa-styles.component';
import { NELVI_NEXA_PROFILE_UI } from './nelvi-nexa-service';
import { NelviNexaVmService } from './nelvi-nexa-vm.service';
import { NelviNexaWindowComponent, type NelviNexaWindowHost } from './nelvi-nexa-window.component';

/**
 * The application engine of Nexa applications in the Workspace: loads the compiled
 * program of the window from the verified resource cache, gives it the Core API
 * methods applications may call and the shell of this window, and shows it.
 * The Core authorizes every call the program makes.
 */
@Component({
  selector: 'nelvi-nexa-app',
  standalone: true,
  host: { '[class.nelvi-nexa-launcher-host]': 'launcherPresentation()', '[class.nelvi-nexa-standard-host]': '!launcherPresentation()' },
  imports: [NelviNexaWindowComponent, NelviNexaStylesComponent],
  providers: [{
    provide: NELVI_NEXA_LAUNCHER,
    useFactory: (): NelviNexaLauncher => {
      const dialogs = inject(NelviDialogService);
      const app = inject(forwardRef(() => NelviNexaAppComponent));
      return { presentation: app.launcherPresentation, active: app.launcherActive, dialogOpen: () => !!dialogs.current() };
    },
  }, {
    provide: NELVI_NEXA_FRAME,
    useFactory: (): NelviNexaFrame => {
      const windows = inject(NelviWindowManagerService);
      const app = inject(forwardRef(() => NelviNexaAppComponent));
      return { drag: event => windows.beginDrag(app.descriptor().id, event), maximize: () => windows.toggleMaximize(app.descriptor().id) };
    },
  }, {
    provide: NELVI_NEXA_SELECTION,
    useFactory: () => {
      const commands = inject(NelviCommandService);
      const app = inject(forwardRef(() => NelviNexaAppComponent));
      return (kind: string) => commands.setSelection(app.descriptor().id, { kind });
    },
  }, {
    provide: NELVI_NEXA_FILES,
    useFactory: () => {
      const core = inject(NelviCoreApiService);
      const locale = inject(NelviLocaleService);
      const app = inject(forwardRef(() => NelviNexaAppComponent));
      return {
        download: async (fileId: string) => {
          const descriptor = app.descriptor();
          const result = await core.downloadFile(fileId, undefined, { locale: locale.resolved(), bundleId: descriptor.app.bundleId, appId: descriptor.app.id, appInstanceId: descriptor.instanceId, windowId: descriptor.id, windowType: descriptor.windowType });
          return { blob: result.blob, name: String(result.file?.name ?? ''), mime: String(result.file?.mime ?? '') };
        },
      };
    },
  }, {
    // Dialogs of the program use the Shell's dialog host, owned by this window.
    provide: NELVI_NEXA_DIALOG_PRESENTER,
    useFactory: (): NelviNexaDialogPresenter => {
      const dialogs = inject(NelviDialogService);
      const app = inject(forwardRef(() => NelviNexaAppComponent));
      return {
        show: (dialogId, title, closeLabel, template, actionsTemplate, onClose) =>
          dialogs.showAppDialog({ ownerWindowId: app.descriptor().id, dialogId, template, actionsTemplate, onClose }, title, closeLabel),
        close: dialogId => dialogs.closeAppDialog(app.descriptor().id, dialogId),
      };
    },
  }, {
    // The managed terminal is the Workspace's shell session.
    provide: NELVI_NEXA_TERMINAL,
    useFactory: (): NelviNexaTerminal => {
      const ws = inject(NelviWebSocketService);
      const apps = inject(NelviAppRuntimeService);
      const locale = inject(NelviLocaleService);
      const runtime = inject(NelviRuntimeService);
      const app = inject(forwardRef(() => NelviNexaAppComponent));
      const allowed = () => !!app.descriptor().app.permissions?.includes('nelvi.terminal.execute') && runtime.can('nelvi.terminal.execute');
      let destroyed = false;
      inject(DestroyRef).onDestroy(() => { destroyed = true; });
      return {
        allowed,
        host: createNelviTerminalSessionHost({
          ws: () => ws, apps: () => apps, allowed, destroyed: () => destroyed,
          context: () => {
            const descriptor = app.descriptor();
            return { locale: locale.resolved(), bundleId: descriptor.app.bundleId, appId: descriptor.app.id, appInstanceId: descriptor.instanceId, windowId: descriptor.id, windowType: descriptor.windowType };
          },
        }),
      };
    },
  }, {
    // The catalogue of shipped wallpapers, drawn with the theme's current angle and scheme.
    provide: NELVI_NEXA_WALLPAPERS,
    useFactory: (): NelviNexaWallpapers => {
      const locale = inject(NelviLocaleService);
      const theme = inject(NelviThemeService);
      const group = (label: string, artwork: boolean) => ({
        label: locale.t(label),
        items: NELVI_WALLPAPERS.filter(item => !!item.assetUrl === artwork)
          .map(item => ({ id: item.id, label: locale.t(item.nameKey), image: theme.wallpaperImage(item.id), artwork })),
      });
      return {
        title: () => locale.t('nexa.background'),
        ownLibraryLabel: () => locale.t('nexa.wallpaperNelvi'),
        groups: () => [group('nexa.wallpaperCollection', true), group('nexa.wallpaperClassic', false)],
      };
    },
  }],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<nelvi-nexa-styles />@if (program && host) {<div class="nx-root" [attr.data-nexa-app-id]="descriptor().app.id"><nelvi-nexa-window [program]="program" [host]="host" (failed)="fail($event)" /></div>}`,
  styles: [':host{position:relative;display:flex;flex-direction:column;width:100%;height:100%;min-width:0;min-height:0}'],
})
export class NelviNexaAppComponent implements OnInit, OnDestroy {
  readonly descriptor = input.required<NelviAppWindowDescriptor>();
  /** The phone launcher shows the app; its sidebar is a drawer there. */
  readonly launcherPresentation = input(false);
  readonly launcherActive = input(false);
  readonly loadFailed = output<string>();

  protected program: App | undefined;
  protected host: ReturnType<typeof createNelviNexaWindowHost> | undefined;

  private readonly resources = inject(NelviAppResourceManagerService);
  private readonly vm = inject(NelviNexaVmService);
  private readonly ws = inject(NelviWebSocketService);
  private readonly apps = inject(NelviAppRuntimeService);
  private readonly locale = inject(NelviLocaleService);
  private readonly commands = inject(NelviCommandService);
  private readonly chrome = inject(NelviWindowUiService);
  private readonly dialogs = inject(NelviDialogService);
  private readonly core = inject(NelviCoreApiService);
  private readonly cdr = inject(ChangeDetectorRef);
  private readonly commandDefinitions = new Map<string, NelviNexaCommand>();
  private readonly commandListeners = new Set<(id: string) => void>();
  private readonly localeListeners = new Set<() => void>();
  private readonly languageTransition = inject(NelviLanguageTransitionService);
  private readonly theme = inject(NelviThemeService);
  private releaseLanguage: (() => void) | undefined;
  private releaseCommandContext: (() => void) | undefined;
  private translations: Readonly<Record<string, string>> = {};
  private effectiveLocale = '';
  private releaseInspector: (() => void) | undefined;
  /** The window's entry in the Shell's unsaved-changes registry, made on the program's first SetUnsaved(true). */
  private unsaved: NelviAppUnsavedChangesHandle | undefined;
  private vmErrors = 0;
  private destroyed = false;
  private finished = false;

  async ngOnInit(): Promise<void> {
    const descriptor = this.descriptor();
    this.transition('starting');
    try {
      const resourceId = descriptor.window.uiResource;
      if (descriptor.app.sourceKind !== 'nar' || !resourceId) throw new Error(`Missing Nexa program for ${descriptor.app.id}`);
      // The VM is normally prepared already (preloaded at login); a window
      // opened before that finished waits for the same load, not a second one.
      const [binary, , apiMethods, selected] = await Promise.all([
        this.resources.bytes(descriptor.app.id, resourceId),
        this.vm.preload(),
        loadAppCallableMethods((method, params) => this.ws.request(method, params, { context: this.context() })),
        this.resources.locale(descriptor.app.id, this.locale.resolved()).catch(() => undefined),
      ]);
      if (this.destroyed) return;
      this.releaseCommandContext = this.commands.bindWindowContext(descriptor.id, () => ({ bundleId: descriptor.app.bundleId, appId: descriptor.app.id, appInstanceId: descriptor.instanceId, windowId: descriptor.id, windowType: descriptor.windowType, parameters: descriptor.parameters }));
      this.translations = selected?.translations ?? {};
      this.effectiveLocale = selected?.locale || this.locale.resolved();
      this.host = createNelviNexaWindowHost({
        request: (method, params) => this.ws.request(method, params, { context: this.context() }),
        apiMethods,
        on: (topic, listener) => this.ws.on(topic, (data, event) => listener(data, event)),
        canForwardEvent: (topic, data) => this.apps.canForwardEvent(descriptor.app, topic, data),
        onLocale: listener => { this.localeListeners.add(listener); return () => { this.localeListeners.delete(listener); }; },
        onCommand: listener => { this.commandListeners.add(listener); return () => { this.commandListeners.delete(listener); }; },
        shell: {
          setCommand: command => this.setCommand(command),
          patchCommand: (id, patch) => this.patchCommand(id, patch),
          pickFiles: options => {
            if (!descriptor.app.permissions?.includes('nelvi.files.use')) return Promise.reject(new Error('This app has no file permission.'));
            return this.dialogs.pickFiles(options as NelviFileDialogOptions, descriptor.id);
          },
          openFile: (file, parameters) => this.apps.openFile(file, parameters),
          uploadFile: async (accept, scope, path, uniquePath, sourceId) => {
            if (!descriptor.app.permissions?.includes('nelvi.files.use')) throw new Error('This app has no file permission.');
            const choice = await this.dialogs.pickUploadFile({ kind: 'file', multiple: false, accept }, descriptor.id);
            if (!choice) return null;
            const context = { locale: this.locale.resolved(), bundleId: descriptor.app.bundleId, appId: descriptor.app.id, appInstanceId: descriptor.instanceId, windowId: descriptor.id, windowType: descriptor.windowType };
            // A transfer that fails is reported and answers like Cancel: the program keeps running.
            try {
              let file: File;
              if (choice.source === 'computer') file = choice.file;
              else {
                const downloaded = await this.core.downloadFile(choice.file.id, choice.file.version, context);
                file = new File([downloaded.blob], choice.file.name, { type: choice.file.mime || downloaded.blob.type });
              }
              const requested = path.includes('{name}') ? path.replaceAll('{name}', file.name) : `${(path || '/').replace(/\/$/, '')}/${file.name}`;
              const result = await this.core.uploadFile(file, scope, uniquePath ? uniqueFileUploadPath(requested, createUniqueUploadToken()) : requested, { bundleId: scope === 'bundle' ? descriptor.app.bundleId : undefined, sourceId: scope === 'external' ? sourceId : undefined, context });
              return { id: result.id, name: file.name };
            } catch (error) {
              this.apps.notify(error instanceof Error ? error.message : String(error), 'error');
              return null;
            }
          },
          setChrome: (mode, sidebarWidth, hasSidebar) => {
            if (this.destroyed) return;
            // A window without a sidebar keeps the room for the window controls.
            this.chrome.setChrome(descriptor.id, mode === 'standard' ? undefined : { mode, hasSidebar, sidebarWidth: hasSidebar ? (sidebarWidth || '220px') : 'var(--nelvi-window-controls-safe-inline-start,108px)' });
          },
          setStatus: (text, tone) => { if (!this.destroyed) this.chrome.setStatus(descriptor.id, text ? { text, tone } : undefined); },
          setUnsaved: unsaved => this.setUnsaved(unsaved),
          openWindow: (windowType, parameters) => this.apps.openWindow(descriptor.instanceId, windowType, parameters, descriptor.id),
          openSystemSurface: (serviceId, surfaceId, serviceInstanceId) => this.apps.openSystemSurface(descriptor, serviceId, surfaceId, serviceInstanceId),
          setWindowTitle: title => { this.apps.patch(descriptor.id, { title }); },
          closeWindow: async () => { await this.apps.requestClose(descriptor.id); return true; },
          notify: (message, tone) => this.apps.notify(message, tone),
          translate: (key, parameters = {}) => this.translate(key, parameters),
          locale: () => this.effectiveLocale,
          formatDateTime: value => this.locale.formatDateTime(value),
          formatNumber: (value, maximumFractionDigits) => this.locale.formatNumber(value, { maximumFractionDigits }),
          formatBytes: value => this.locale.formatBytes(value),
          launchParameters: () => descriptor.parameters ?? {},
          applySettings: settings => applyNelviSettings(settings as NelviSettingsAnswer, this.theme, this.locale, this.languageTransition),
          previewAppearance: (field, value) => this.previewAppearance(field, value),
        },
      });
      this.program = { binary, profile: NELVI_NEXA_PROFILE_UI };
      this.releaseInspector = registerWorkspaceInspector(descriptor.id, () => ({ abi: ABI_VERSION, abiFingerprint: ABI_FINGERPRINT, programBytes: binary.byteLength, vmErrors: this.vmErrors }));
      this.releaseLanguage = this.languageTransition.registerWindow(descriptor.id, () => this.relocalize());
      this.finish('active');
    } catch (error) {
      this.finish('crashed');
      if (!this.destroyed) this.loadFailed.emit(error instanceof Error ? error.message : String(error));
    }
    this.cdr.markForCheck();
  }

  ngOnDestroy(): void {
    this.destroyed = true;
    this.releaseLanguage?.();
    this.releaseInspector?.();
    this.unsaved?.unregister();
    this.host?.dispose();
    this.releaseCommandContext?.();
    this.commands.clearWindow(this.descriptor().id);
    this.chrome.clear(this.descriptor().id);
    this.commandListeners.clear();
    this.localeListeners.clear();
  }

  /**
   * Loads the app's texts in the new language and tells the program. The Shell is
   * not made to wait for the program: the program may be the one that saved the
   * language and is still waiting for that call to return.
   */
  private async relocalize(): Promise<void> {
    const selected = await this.resources.locale(this.descriptor().app.id, this.locale.resolved()).catch(() => undefined);
    if (this.destroyed) return;
    this.translations = selected?.translations ?? {};
    this.effectiveLocale = selected?.locale || this.locale.resolved();
    for (const listener of [...this.localeListeners]) listener();
  }

  /** Shows an appearance choice of the program before it is saved, like the Settings form did. */
  private previewAppearance(field: NelviNexaAppearanceField, value: string): void {
    if (this.destroyed || !this.descriptor().app.permissions?.includes('nelvi.settings.write')) return;
    if (field === 'accentColor') this.theme.applyPersonalAccentColor(value);
    else if (field === 'backgroundColor') this.theme.applyBackgroundColor(value);
    else if (field === 'wallpaperId') this.theme.applyWallpaperId(value);
    else if (field === 'glassClarity') this.theme.applyGlass(Number(value), this.theme.glassContrast());
    else this.theme.applyGlass(this.theme.glassClarity(), value === 'true');
  }

  /**
   * Changes the program has not saved. The Shell then asks before the window closes, the app ends
   * or the user signs out; there is no save action, so the choice is to discard them or stay.
   */
  private setUnsaved(unsaved: boolean): void {
    if (this.destroyed) return;
    if (!this.unsaved) {
      if (!unsaved) return;
      const descriptor = this.descriptor();
      this.unsaved = this.apps.registerUnsavedChangesContext(descriptor.instanceId, { key: 'nexa', windowId: descriptor.id, label: descriptor.title || descriptor.app.name });
    }
    if (unsaved) this.unsaved.markDirty();
    else this.unsaved.markClean();
  }

  /** Registers the command in the shell; running it tells the program by id. */
  private setCommand(command: NelviNexaCommand): void {
    if (this.destroyed) return;
    this.commandDefinitions.set(command.id, command);
    const registrations: NelviUiCommandRegistration[] = [...this.commandDefinitions.values()].map(definition => ({
      id: definition.id,
      label: definition.label,
      description: definition.description || undefined,
      icon: definition.icon || undefined,
      category: definition.category || undefined,
      shortcut: definition.shortcut || undefined,
      kind: definition.kind ?? 'action',
      keywords: definition.keywords,
      contextMenu: definition.contextMenu,
      contextKind: definition.contextKind,
      palette: definition.palette,
      execute: () => { for (const listener of [...this.commandListeners]) listener(definition.id); },
      state: () => ({ visible: definition.visible ?? true, enabled: definition.enabled ?? true, checked: definition.checked ?? false, busy: definition.busy ?? false }),
    }));
    this.commands.replaceWindow(this.descriptor().id, registrations);
  }

  /** The state or kind of a command the program registered before. */
  private patchCommand(id: string, patch: Partial<NelviNexaCommand>): void {
    const existing = this.commandDefinitions.get(id);
    if (!existing) throw new Error(`Unknown command ${id}`);
    this.setCommand({ ...existing, ...patch });
  }

  protected fail(error: Error): void {
    this.vmErrors++;
    workspaceDiagnostic('nexa', error instanceof VmError ? error.operation : 'program', 'failed', this.descriptor().id);
    this.finish('crashed');
    if (!this.destroyed) this.loadFailed.emit(error.message);
  }

  private finish(state: 'active' | 'crashed'): void {
    if (this.destroyed || (this.finished && state === 'active')) return;
    this.finished = state === 'active';
    this.transition(state);
  }

  /** The window component alone reveals the window once this state is set. */
  private transition(lifecycle: NelviAppLifecycle): void {
    const { id, instanceId } = this.descriptor();
    this.apps.patch(id, { lifecycle });
    this.apps.patchInstance(instanceId, { lifecycle });
  }

  private context() {
    const descriptor = this.descriptor();
    return { locale: this.locale.resolved(), bundleId: descriptor.app.bundleId, appId: descriptor.app.id, appInstanceId: descriptor.instanceId, windowId: descriptor.id, windowType: descriptor.windowType };
  }

  private translate(key: string, parameters: Record<string, unknown>): string {
    const normalized = String(key || '').trim();
    if (!normalized) return '';
    const template = this.translations[normalized] ?? this.locale.t(normalized);
    return String(template).replace(/\{([A-Za-z0-9_.-]+)\}/g, (_match, name: string) => String(parameters[name] ?? ''));
  }
}
