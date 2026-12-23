import { Component, signal, ChangeDetectionStrategy } from '@angular/core';
import { NelviRuntimeService } from '../../core/nelvi-runtime.service';
import { NelviThemeService } from '../../core/nelvi-theme.service';
import { NelviLanguageTransitionService } from '../../core/nelvi-language-transition.service';
import { NelviAppRuntimeService } from '../../apps/runtime/nelvi-app-runtime.service';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviWorkspaceModeService, type NelviWorkspaceSettings } from './nelvi-workspace-mode.service';
import { NELVI_AVAILABLE_WORKSPACE_MODES, safeWorkspaceMode, type NelviWorkspaceMode } from './nelvi-workspace-mode-policy';

/** Single App View is its own shell. It does not contain the Desktop taskbar or app launcher. */
@Component({
  selector: 'nelvi-single-app-chrome',
  standalone: true,
  imports: [NelviIconComponent],
  template: `
    <header class="nelvi-single-topbar">
      <div class="nelvi-single-identity">
        <span class="nelvi-single-mark"><nelvi-icon name="start"></nelvi-icon></span>
        <strong>{{runtime.branding().productName}}</strong>
        <span class="nelvi-single-app-name">{{assignedAppName()}}</span>
      </div>
      <div class="nelvi-single-tools">
        <button type="button" (click)="toggleTheme()" [attr.aria-label]="theme.resolved()==='dark'?'Helles Design':'Dunkles Design'" [title]="theme.resolved()==='dark'?'Helles Design':'Dunkles Design'"><nelvi-icon [name]="theme.resolved()==='dark'?'sun':'moon'"></nelvi-icon></button>
        <button type="button" (click)="openSettings()" aria-label="Einstellungen" title="Einstellungen"><nelvi-icon name="settings"></nelvi-icon></button>
        <button type="button" (click)="logout()" aria-label="Abmelden" title="Abmelden"><nelvi-icon name="logout"></nelvi-icon></button>
      </div>
    </header>
    @if (modes.settingsModalOpen()) {
      <div class="nelvi-single-modal-backdrop" (click)="closeSettings()">
        <section class="nelvi-single-settings" role="dialog" aria-modal="true" aria-labelledby="nelvi-single-settings-title" (click)="$event.stopPropagation()" (keydown.escape)="closeSettings()">
          <div class="nelvi-single-settings-head"><h2 id="nelvi-single-settings-title">Workspace-Einstellungen</h2><button type="button" (click)="closeSettings()" aria-label="Schließen"><nelvi-icon name="close"></nelvi-icon></button></div>
          <div class="nelvi-single-settings-scroll">
            <label>Darstellung
              <select [value]="theme.preference()" (change)="saveTheme($any($event.target).value)" [disabled]="busy()">
                <option value="system">System</option><option value="light">Hell</option><option value="dark">Dunkel</option>
              </select>
            </label>
            <label>Sprache
              <select [value]="language()" (change)="saveLanguage($any($event.target).value)" [disabled]="busy()">
                <option value="auto">Automatisch</option><option value="de-DE">Deutsch</option><option value="en-US">English</option>
              </select>
            </label>
            @if (modes.allowedModes().length > 1) {
              <label>Workspace-Anzeigemodus
                <select [value]="modes.mode()" (change)="setMode($any($event.target).value)" [disabled]="busy()">
                  @for (mode of modes.allowedModes(); track mode) { <option [value]="mode">{{modeLabel(mode)}}</option> }
                </select>
              </label>
            }
            @if (modes.canManageOrganization()) {
              <fieldset class="nelvi-single-admin-policy">
                <legend>Organisationsvorgaben</legend>
                <p>Nur Administratoren können den Standardmodus, erlaubte Alternativen und die feste Anwendung festlegen.</p>
                <label>Standardmodus
                  <select [value]="defaultMode()" (change)="defaultMode.set($any($event.target).value)">
                    @for (mode of workspaceModes; track mode) { <option [value]="mode">{{modeLabel(mode)}}</option> }
                  </select>
                </label>
                <label>Erlaubte Modi
                  <select [value]="allowed()" (change)="allowed.set($any($event.target).value)">
                    @for (choice of modeCombinations; track choice.value) { <option [value]="choice.value">{{choice.label}}</option> }
                  </select>
                </label>
                <label>Feste Anwendung im Single App View
                  <select [value]="appId()" (change)="appId.set($any($event.target).value)">
                    <option value="">Keine Anwendung</option>
                    @for (app of apps.apps(); track app.id) { <option [value]="app.id">{{app.name}}</option> }
                  </select>
                </label>
                <button class="nelvi-single-save" type="button" [disabled]="busy()" (click)="savePolicy()">Organisationsvorgaben speichern</button>
              </fieldset>
            }
            @if (error()) { <p class="nelvi-single-error" role="alert">{{error()}}</p> }
          </div>
        </section>
      </div>
    }
  `,
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrls: ['./nelvi-single-app-chrome.component.scss']
})
export class NelviSingleAppChromeComponent {
  readonly workspaceModes = NELVI_AVAILABLE_WORKSPACE_MODES;
  readonly modeCombinations = Array.from({length: (1 << NELVI_AVAILABLE_WORKSPACE_MODES.length) - 1}, (_, index) => {
    const enabled = NELVI_AVAILABLE_WORKSPACE_MODES.filter((_, i) => ((index + 1) & (1 << i)) !== 0);
    return { value: enabled.join(','), label: enabled.map(mode => this.modeLabel(mode)).join(' + ') };
  });
  modeLabel(mode: NelviWorkspaceMode): string {
    return ({desktop:'Desktop Mode',single:'Single App View',tabs:'Tab Mode',sidebar:'Sidebar Mode',dashboard:'Dashboard Mode'})[mode];
  }
  readonly busy = signal(false);
  readonly error = signal('');
  readonly language = signal('auto');
  readonly defaultMode = signal<NelviWorkspaceMode>('desktop');
  readonly allowed = signal('desktop');
  readonly appId = signal('');
  constructor(readonly runtime: NelviRuntimeService, readonly theme: NelviThemeService, readonly modes: NelviWorkspaceModeService, readonly apps: NelviAppRuntimeService, private readonly languageTransition:NelviLanguageTransitionService) {}
  assignedAppName(): string { return this.apps.apps().find(app => app.id === this.modes.singleAppId())?.name || 'Single App View'; }
  async openSettings(): Promise<void> {
    this.error.set('');
    this.defaultMode.set(this.modes.organizationDefault());
    this.allowed.set(this.modes.organizationAllowed());
    this.appId.set(this.modes.singleAppId());
    this.modes.settingsModalOpen.set(true);
    try { const settings = await this.runtime.websocket.request<{locale?:string}>('settings.get',{}); this.language.set(settings.locale || 'auto'); }
    catch (err) { this.error.set(this.message(err)); }
  }
  closeSettings(): void { this.modes.settingsModalOpen.set(false); this.error.set(''); }
  async toggleTheme(): Promise<void> { await this.saveTheme(this.theme.resolved() === 'dark' ? 'light' : 'dark'); }
  async saveTheme(value: string): Promise<void> {
    if (value !== 'dark' && value !== 'light' && value !== 'system') return;
    this.busy.set(true);
    try {
      await this.runtime.websocket.request('settings.update', {theme:value});
      this.theme.apply(value, undefined, undefined, undefined, undefined, this.theme.wallpaperSource());
      this.error.set('');
    } catch (err) { this.error.set(this.message(err)); }
    finally { this.busy.set(false); }
  }
  async saveLanguage(value: string): Promise<void> {
    if (!['auto','de-DE','en-US'].includes(value)) return;
    this.busy.set(true);
    try {
      const settings=await this.runtime.websocket.request<{locale?:string;resolvedLocale?:string}>('settings.update',{locale:value});
      await this.languageTransition.apply(settings.locale||value,settings.resolvedLocale||this.runtime.locale.resolved());
      this.language.set(value);
      this.error.set('');
    } catch (err) { this.error.set(this.message(err)); }
    finally { this.busy.set(false); }
  }
  async setMode(value: string): Promise<void> {
    const requested = safeWorkspaceMode(value);
    if (!this.modes.allowedModes().includes(requested)) return;
    this.busy.set(true);
    try { await this.modes.setMode(requested); this.error.set(''); this.closeSettings(); }
    catch (err) { this.error.set(this.message(err)); }
    finally { this.busy.set(false); }
  }
  async savePolicy(): Promise<void> {
    if (!this.modes.canManageOrganization()) return;
    this.busy.set(true);
    try {
      const result = await this.runtime.websocket.request<NelviWorkspaceSettings>('settings.update', {
        organizationWorkspaceDefault: this.defaultMode(),
        organizationWorkspaceAllowed: this.allowed(),
        organizationSingleAppId: this.appId()
      });
      this.modes.applySettings(result);
      this.error.set('');
      if (this.modes.mode() !== 'single') this.closeSettings();
    } catch (err) { this.error.set(this.message(err)); }
    finally { this.busy.set(false); }
  }
  async logout(): Promise<void> { await this.runtime.logout(); }
  private message(error: unknown): string { return error instanceof Error ? error.message : String(error); }
}
