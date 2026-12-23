import { AfterViewInit, Component, ElementRef, EventEmitter, Input, OnChanges, OnDestroy, Output, SimpleChanges, ChangeDetectionStrategy } from '@angular/core';
import { NelviIconComponent } from '../../ui/icon/nelvi-icon.component';
import { NelviRibbonComponent } from '../../ui/ribbon/nelvi-ribbon.component';
import { NelviWindowUiService } from '../../ui/ribbon/nelvi-window-ui.service';
import { NelviWindowManagerService, type NelviResizeEdge } from '../window-manager/nelvi-window-manager.service';
import { NelviCommandOverlayService } from '../../ui/commands/nelvi-command-overlay.service';
import { NelviCommandService } from '../../ui/commands/nelvi-command.service';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { NelviWorkspaceModeService } from '../workspace/nelvi-workspace-mode.service';

@Component({
  selector: 'nelvi-window-shell',
  standalone: true,
  imports: [NelviIconComponent, NelviRibbonComponent],
  templateUrl: './nelvi-window-shell.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrls: ['./nelvi-window-shell.component.scss', './nelvi-window-shell-controls.component.scss', './nelvi-window-shell-unified.component.scss']
})
export class NelviWindowShellComponent implements AfterViewInit, OnChanges, OnDestroy {
  @Input({ required: true }) windowId = '';
  @Input({ required: true }) title = 'Nelvi Workspace';
  @Input() subtitle = '';
  @Input() icon = 'window';
  @Input() preferredWidth = 960;
  @Input() preferredHeight = 700;
  @Input() minWidth = 280;
  @Input() minHeight = 280;
  @Input() resizable = true;
  @Input() resizeWidth = true;
  @Input() resizeHeight = true;
  @Input() allowMaximize = true;
  @Input() controls: 'standard'|'close-only' = 'standard';
  @Input() fixed = false;
  @Input() statusText = '';
  @Input() statusTone: 'default' | 'error' | 'success' = 'default';
  @Output() close = new EventEmitter<void>();
  private registered = false;

  constructor(readonly manager: NelviWindowManagerService, readonly ui: NelviWindowUiService, private readonly element: ElementRef<HTMLElement>, private readonly commandOverlay: NelviCommandOverlayService, private readonly commands:NelviCommandService, readonly locale:NelviLocaleService, readonly modes: NelviWorkspaceModeService) {}

  ngAfterViewInit(): void {
    const host = this.element.nativeElement.parentElement;
    if (!host || !this.windowId || this.registered) return;
    host.id = this.windowId;
    this.manager.register({ id: this.windowId, el: host, title: this.title, icon: this.icon, minimized: false, maximized: false }, this.preferredWidth, this.preferredHeight, this.minWidth, this.minHeight, this.resizable, {
      resizeWidth: this.resizeWidth, resizeHeight: this.resizeHeight,
      allowMaximize: this.allowMaximize, fixed: this.fixed
    });
    this.registered = true;
  }
  ngOnChanges(changes: SimpleChanges): void { if (this.registered && (changes['title'] || changes['icon'])) this.manager.update(this.windowId, { title: this.title, icon: this.icon }); }
  ngOnDestroy(): void { if (this.registered) this.manager.unregister(this.windowId); this.ui.clear(this.windowId); }
  canMaximize(): boolean { return !this.fixed && this.allowMaximize; }
  canResizeWidth(): boolean { return !this.fixed && this.resizable && this.resizeWidth; }
  canResizeHeight(): boolean { return !this.fixed && this.resizable && this.resizeHeight; }
  drag(event: PointerEvent): void { this.manager.beginDrag(this.windowId, event); }
  resize(event: PointerEvent, edge: NelviResizeEdge): void { this.manager.beginResize(this.windowId, event, edge); }
  openContextMenu(event: MouseEvent): void {
    const target=event.target instanceof Element?event.target:null;
    if(target?.closest('input,textarea,[contenteditable="true"]'))return;
    this.manager.focus(this.windowId);
    if(!target?.closest('[data-nelvi-item-context]'))this.commands.setSelection(this.windowId,null);
    if(!this.commands.list(this.windowId,'context-menu').length)return;
    event.preventDefault();event.stopPropagation();
    this.commandOverlay.openContextMenu(this.windowId,event.clientX,event.clientY);
  }
  integratedSidebarChrome(): boolean { const mode=this.ui.chrome(this.windowId)?.mode; return mode === 'sidebar' || mode === 'frame'; }
  windowFrameChrome(): boolean { const mode=this.ui.chrome(this.windowId)?.mode; return mode === 'frame' || mode === 'unified' || mode === 'seamless'; }
  unifiedChrome(): boolean { const mode=this.ui.chrome(this.windowId)?.mode; return mode === 'unified' || mode === 'seamless'; }
  seamlessChrome(): boolean { return this.ui.chrome(this.windowId)?.mode === 'seamless'; }
  integratedSidebarWidth(): string | null { return this.ui.chrome(this.windowId)?.sidebarWidth || null; }
  /** The footer starts at the content boundary; unlike titlebar controls it never uses the safety inset. */
  statusSidebarVisible(): boolean { return this.ui.chrome(this.windowId)?.hasSidebar === true; }
  statusSidebarWidth(): string { return this.statusSidebarVisible() ? (this.ui.chrome(this.windowId)?.sidebarWidth || '0px') : '0px'; }
  effectiveStatus(): string { return this.ui.status(this.windowId)?.text || this.statusText; }
  effectiveTone(): string { return this.ui.status(this.windowId)?.tone || this.statusTone; }
}
