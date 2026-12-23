import { Injectable, signal } from '@angular/core';
import { NelviRecoveryProviderHandle, NelviRecoveryStateService } from '../../core/nelvi-recovery-state.service';
import { resolveWindowConstraints, responsiveLockedDimension, type NelviWindowConstraints } from './nelvi-window-constraints';

export type NelviResizeEdge = 'n' | 'ne' | 'e' | 'se' | 's' | 'sw' | 'w' | 'nw';

export interface NelviWindowGeometry {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface NelviWindowLayoutEntry {
  id: string;
  geometry: NelviWindowGeometry;
  restoreGeometry?: NelviWindowGeometry;
  minimized: boolean;
  maximized: boolean;
  zOrder: number;
}

export interface NelviWindowLayoutRecoveryState {
  activeWindowId: string | null;
  windows: readonly NelviWindowLayoutEntry[];
}

export interface NelviWindowRecord {
  id: string;
  el: HTMLElement;
  title: string;
  icon: string;
  minimized: boolean;
  maximized: boolean;
  minWidth?: number;
  minHeight?: number;
  resizable?: boolean;
  resizeWidth?: boolean;
  resizeHeight?: boolean;
  allowMaximize?: boolean;
  preferredWidth?: number;
  preferredHeight?: number;
  restore?: { left: string; top: string; width: string; height: string };
  transition?: 'opening' | 'minimizing' | 'restoring' | 'closing';
  openingPending?: boolean;
  transitionToken?: number;
  motion?: Animation;
}

export interface NelviWindowSnapshot {
  id: string;
  title: string;
  icon: string;
  minimized: boolean;
  maximized: boolean;
  active: boolean;
  left: number;
  top: number;
  width: number;
  height: number;
  zOrder: number;
}

const WINDOW_LAYOUT_PROVIDER_ID = 'workspace:window-layout';

@Injectable({ providedIn: 'root' })
export class NelviWindowManagerService {
  readonly windows = signal<readonly NelviWindowSnapshot[]>([]);
  private readonly records = new Map<string, NelviWindowRecord>();
  private readonly recoveryHandle: NelviRecoveryProviderHandle;
  private desktop: HTMLElement | null = null;
  private desktopResizeObserver: ResizeObserver | null = null;
  private activeId: string | null = null;
  private z = 20;
  private presentationOverride = false;
  private launcherHome = false;
  // Single App View has a different *interaction* boundary from the desktop.
  // Apps stay mounted for restoration, but only the assigned app may be focused.
  // This is a presentation guard, not a substitute for backend authorization.
  private presentationAllowedWindowIds: ReadonlySet<string> | null = null;
  private desktopActiveBeforeRestriction: string | null = null;

  constructor(private readonly recovery: NelviRecoveryStateService) {
    this.recoveryHandle = this.recovery.registerProvider<NelviWindowLayoutRecoveryState>({
      id: WINDOW_LAYOUT_PROVIDER_ID,
      kind: 'window-layout',
      schemaVersion: 1,
      snapshot: () => this.recoverySnapshot()
    });
  }

  attachDesktop(element: HTMLElement): void {
    this.desktopResizeObserver?.disconnect();
    this.desktop = element;
    const reconcile = () => {
      let changed = false;
      if (!this.presentationOverride) this.records.forEach(record => { changed = this.constrain(record) || changed; });
      this.emit();
      if (changed) this.recoveryHandle.changed();
    };
    reconcile();
    if (typeof ResizeObserver !== 'undefined') {
      this.desktopResizeObserver = new ResizeObserver(() => reconcile());
      this.desktopResizeObserver.observe(element);
    }
  }

  register(record: NelviWindowRecord, preferredWidth: number, preferredHeight: number, minWidth = 280, minHeight = 280, resizable = true, rules: NelviWindowConstraints = {}): void {
    const policy = resolveWindowConstraints({ ...rules, resizable });
    record.resizeWidth = policy.resizeWidth;
    record.resizeHeight = policy.resizeHeight;
    record.allowMaximize = policy.allowMaximize;
    record.preferredWidth = Math.max(1, preferredWidth);
    record.preferredHeight = Math.max(1, preferredHeight);
    record.minWidth = Math.max(280, minWidth || 280);
    record.minHeight = Math.max(180, minHeight || 280);
    record.resizable = policy.resizeWidth || policy.resizeHeight;

    const recovered = this.recoveredEntry(record.id);
    const bounds = this.desktop?.getBoundingClientRect();
    // A fullscreen presentation must not overwrite native desktop geometry.
    const desktopWidth = this.presentationOverride ? Math.max(1024, bounds?.width || 0) : Math.max(1, bounds?.width || window.innerWidth);
    const desktopHeight = this.presentationOverride ? Math.max(768, bounds?.height || 0) : Math.max(1, bounds?.height || window.innerHeight - 64);
    const maxWidth = Math.max(1, desktopWidth - Math.min(32, desktopWidth));
    const maxHeight = Math.max(1, desktopHeight - Math.min(32, desktopHeight));
    const effectiveMinWidth = Math.min(record.minWidth, maxWidth);
    const effectiveMinHeight = Math.min(record.minHeight, maxHeight);
    const width = this.clamp(preferredWidth, effectiveMinWidth, maxWidth);
    const height = this.clamp(preferredHeight, effectiveMinHeight, maxHeight);
    const left = Math.max(0, Math.round((desktopWidth - width) / 2));
    const top = Math.max(0, Math.round((desktopHeight - height) / 2));

    const initial = recovered?.geometry
      ? { ...recovered.geometry, width: policy.resizeWidth ? recovered.geometry.width : width, height: policy.resizeHeight ? recovered.geometry.height : height }
      : { left, top, width, height };
    this.applyGeometry(record, initial);
    if (recovered?.restoreGeometry) record.restore = this.geometryToStyle(recovered.restoreGeometry);
    record.minimized = !!recovered?.minimized;
    record.maximized = record.allowMaximize !== false && !!recovered?.maximized;

    const recoveredZ = recovered && Number.isSafeInteger(recovered.zOrder) ? Math.max(1, recovered.zOrder) : 0;
    if (recoveredZ) {
      record.el.style.zIndex = String(recoveredZ);
      this.z = Math.max(this.z, recoveredZ);
    } else {
      record.el.style.zIndex = String(++this.z);
    }

    if (record.maximized) this.applyMaximized(record);
    this.applyMinimizedState(record, record.minimized);
    // New windows must begin at the same invisible frame as a minimized restore.
    // Recovery never replays the opening effect, and managed apps wait until ready.
    record.openingPending = !recovered;
    if (record.openingPending) { // Prepare even with reduced motion: readiness must precede the first paint.
      // A stable hidden base remains in force until the Web Animation itself
      // provides the first visible frame. Never expose an unanimated host.
      record.el.style.opacity = '0';
      record.el.classList.add('is-window-transitioning', 'is-opening', 'is-restore-prepared', 'is-window-reveal-settling');
    }
    this.records.set(record.id, record);
    record.el.addEventListener('pointerdown', () => { if (!this.launcherHome) this.focus(record.id); });
    if (record.openingPending) {
      window.requestAnimationFrame(() => this.openWhenReady(record.id));
    }

    const recoveredActiveId = this.recoveredState()?.activeWindowId || null;
    if (recovered && recoveredActiveId === record.id && !record.minimized && this.presentationAllows(record.id)) {
      this.setActive(record.id);
      this.emit();
      return;
    }
    if (recovered) {
      this.emit();
      return;
    }

    // A genuinely new window becomes active and its initial layout is recoverable.
    if (this.presentationAllows(record.id)) this.focus(record.id);
    else this.emit(); // An off-mode window is still registered and recoverable.
  }

  /** Plays the shared restore motion once, when a newly registered window is visible. */
  openWhenReady(id: string, lifecycleReady = false): void {
    const record = this.records.get(id);
    if (!record?.openingPending || record.minimized || record.transition) return;
    // Managed app hosts are deliberately hidden while their lifecycle starts.
    // The component calls us again as soon as the descriptor becomes active.
    // Managed app hosts mount before their program is ready. Do not
    // consume their one opening transition while the host is still invisible.
    if (!lifecycleReady && (record.el.matches('nelvi-app-window') || record.el.classList.contains('is-app-starting'))) return;
    // A ready callback can race Angular's host-class update. Do not consume
    // the only opening animation while an app is still visibility:hidden.
    if (record.el.classList.contains('is-app-starting')) return;
    record.openingPending = false;
    // Single-app and Launcher presentations own their fullscreen transitions.
    // Never play a desktop window animation behind their presentation overlays.
    if (this.presentationOverride || this.launcherHome) {
      record.el.classList.remove('is-window-transitioning', 'is-opening', 'is-restore-prepared', 'is-window-reveal-settling');
      record.el.style.removeProperty('opacity');
      return;
    }
    // The window host (chrome and app content) is fully laid out and hidden
    // until ready. Fade that single host in together: a clip-path reveal can
    // expose already painted content before the outer window boundary. Do not
    // transform glass/wallpaper panes during this animation.
    void this.playWindowTransition(record, 'opening').finally(() => {
      if (this.records.get(id) === record) record.el.classList.remove('is-window-reveal-settling');
    });
  }

  unregister(id: string, persist = true): void {
    const record = this.records.get(id);
    if (!record) return;
    this.cancelWindowTransition(record);
    this.records.delete(id);
    if (this.activeId === id) {
      this.activeId = null;
      const next = this.topVisibleRecord();
      if (next) this.focus(next.id); else this.emit();
    } else {
      this.emit();
    }
    if (persist) this.recoveryHandle.changed();
  }

  update(id: string, patch: Partial<Pick<NelviWindowRecord, 'title' | 'icon'>>): void {
    const record = this.records.get(id);
    if (!record) return;
    Object.assign(record, patch);
    this.emit();
  }

  focus(id: string): void {
    if (!this.presentationAllows(id)) return;
    const record = this.records.get(id);
    if (!record) return;
    // A taskbar/foreground focus during a minimize animation must reverse that
    // animation, rather than being swallowed because minimized is still false.
    if (record.transition === 'closing') return;
    if (record.minimized || record.transition === 'minimizing') {
      void this.restore(id);
      return;
    }
    if (this.activeId === id) return;
    this.setActive(id);
    record.el.style.zIndex = String(++this.z);
    this.emit();
    this.recoveryHandle.changed();
  }

  toggleFromTaskbar(id: string): void {
    if (!this.presentationAllows(id)) return;
    const record = this.records.get(id);
    if (!record) {
      window.requestAnimationFrame(() => { if (this.records.has(id)) this.toggleFromTaskbar(id); });
      return;
    }
    if (record.transition === 'minimizing') {
      void this.restore(id);
      return;
    }
    if (record.minimized || this.activeId !== id) {
      this.focus(id);
      return;
    }
    void this.minimize(id);
  }

  has(id: string): boolean { return this.records.has(id); }

  async minimize(id: string): Promise<void> {
    const record = this.records.get(id);
    if (!record || record.minimized || record.transition === 'minimizing' || record.transition === 'closing') return;
    // A restore is reversible: cancel the active animation before minimizing.
    if (record.transition === 'restoring') this.cancelWindowTransition(record);
    // A user can minimize a window before its app finished loading. Cancel the
    // pending invisible opening frame first or the prepared state suppresses
    // the minimize animation, leaving a visually stuck window.
    if (record.openingPending) this.releasePendingOpening(record);
    if (!await this.playWindowTransition(record, 'minimizing')) return;
    this.applyMinimizedState(record, true);
    record.el.classList.remove('active', 'is-active');
    record.el.removeAttribute('data-active');
    if (this.activeId === id) this.activeId = null;
    const next = this.topVisibleRecord();
    if (next) this.focus(next.id); else this.emit();
    this.recoveryHandle.changed();
  }

  async restore(id: string): Promise<void> {
    if (!this.presentationAllows(id)) return;
    const record = this.records.get(id);
    if (!record || record.transition === 'restoring' || record.transition === 'closing') return;
    // Interrupt minimizing instead of dropping a rapid restore/focus request.
    const interruptedMinimize = record.transition === 'minimizing';
    if (interruptedMinimize) this.cancelWindowTransition(record);
    const wasMinimized = record.minimized;
    const wasInactive = this.activeId !== id;
    if (!wasMinimized && !wasInactive) {
      if (interruptedMinimize) { this.emit(); this.recoveryHandle.changed(); }
      return;
    }
    const reveal = () => {
      if (wasMinimized) this.applyMinimizedState(record, false);
      if (wasInactive) {
        this.setActive(id);
        record.el.style.zIndex = String(++this.z);
      }
      this.emit();
    };
    if (wasMinimized) await this.playWindowTransition(record, 'restoring', reveal);
    else reveal();
    this.recoveryHandle.changed();
  }

  async animateClose(id: string): Promise<void> {
    const record = this.records.get(id);
    if (!record || record.minimized) return;
    if (record.openingPending) this.releasePendingOpening(record);
    this.cancelWindowTransition(record);
    await this.playWindowTransition(record, 'closing');
  }

  toggleMaximize(id: string): void {
    if (this.presentationOverride || !this.presentationAllows(id)) return;
    const record = this.records.get(id);
    if (!record || record.allowMaximize === false || record.minimized || record.transition === 'closing') return;
    // Maximizing a still visible window must not race its pending motion.
    if (record.transition === 'minimizing' || record.transition === 'restoring') this.cancelWindowTransition(record);
    if (!record.maximized) {
      record.restore = this.geometryToStyle(this.captureGeometry(record));
      record.maximized = true;
      this.applyMaximized(record);
    } else {
      record.maximized = false;
      record.el.classList.remove('maximized');
      const restore = record.restore;
      if (restore) Object.assign(record.el.style, restore);
      this.constrain(record);
    }
    if (this.activeId !== id) {
      this.setActive(id);
      record.el.style.zIndex = String(++this.z);
    }
    this.emit();
    this.recoveryHandle.changed();
  }

  beginDrag(id: string, event: PointerEvent): void {
    if (this.presentationOverride || !this.presentationAllows(id) || !event.isPrimary) return;
    const record = this.records.get(id);
    if (!record || record.maximized || event.button !== 0 || record.el.classList.contains('is-moving')) return;
    const handle = event.currentTarget as Element | null;
    if (!handle?.matches('[data-nelvi-window-drag-handle="true"]')) return;
    const target = event.target as Element | null;
    if (target?.closest('.window-controls,button,input,select,textarea,a,[role="button"],[contenteditable="true"],[draggable="true"]')) return;
    this.focus(id);
    // Let a finger own the titlebar gesture instead of triggering browser panning.
    if (event.pointerType === 'touch') event.preventDefault();
    const startX = event.clientX;
    const startY = event.clientY;
    const startLeft = record.el.offsetLeft;
    const startTop = record.el.offsetTop;
    const pointerId = event.pointerId;
    try { (event.currentTarget as HTMLElement | null)?.setPointerCapture?.(pointerId); } catch { /* The browser may have cancelled touch capture. */ }
    record.el.classList.add('is-moving');

    // A pointer can deliver several moves per paint. Do not interleave layout
    // reads and left/top writes for every event: position the window once per
    // animation frame, using the latest pointer coordinates.
    let dragFrame = 0;
    let dragX = startX;
    let dragY = startY;
    const positionWindow = () => {
      const bounds = this.desktop?.getBoundingClientRect();
      const maxLeft = Math.max(0, (bounds?.width || window.innerWidth) - record.el.offsetWidth);
      const maxTop = Math.max(0, (bounds?.height || window.innerHeight) - 48);
      record.el.style.left = `${Math.max(0, Math.min(maxLeft, startLeft + dragX - startX))}px`;
      record.el.style.top = `${Math.max(0, Math.min(maxTop, startTop + dragY - startY))}px`;
    };
    const move = (moveEvent: PointerEvent) => {
      if (moveEvent.pointerId !== pointerId || this.presentationOverride || this.records.get(id) !== record) return;
      dragX = moveEvent.clientX;
      dragY = moveEvent.clientY;
      if (!dragFrame) dragFrame = window.requestAnimationFrame(() => { dragFrame = 0; positionWindow(); });
    };
    const up = (upEvent: PointerEvent) => {
      if (upEvent.pointerId !== pointerId) return;
      if (dragFrame) window.cancelAnimationFrame(dragFrame);
      dragFrame = 0;
      record.el.classList.remove('is-moving');
      window.removeEventListener('pointermove', move);
      window.removeEventListener('pointerup', up);
      window.removeEventListener('pointercancel', up);
      if (this.records.get(id) !== record) return;
      if (upEvent.type === 'pointercancel' || this.presentationOverride) {
        record.el.style.left = `${startLeft}px`;
        record.el.style.top = `${startTop}px`;
      } else {
        dragX = upEvent.clientX;
        dragY = upEvent.clientY;
        positionWindow();
      }
      this.emit();
      if (record.el.offsetLeft !== startLeft || record.el.offsetTop !== startTop) this.recoveryHandle.changed();
    };
    window.addEventListener('pointermove', move);
    // Not once: unrelated pointers must not terminate another finger's gesture.
    window.addEventListener('pointerup', up);
    window.addEventListener('pointercancel', up);
  }

  beginResize(id: string, event: PointerEvent, edge: NelviResizeEdge = 'se'): void {
    if (this.presentationOverride || !this.presentationAllows(id) || !event.isPrimary) return;
    const record = this.records.get(id);
    if (!record || record.maximized || event.button !== 0 || record.el.classList.contains('is-resizing')) return;
    const horizontal = edge.includes('w') || edge.includes('e');
    const vertical = edge.includes('n') || edge.includes('s');
    if ((horizontal && record.resizeWidth === false) || (vertical && record.resizeHeight === false)) return;
    this.focus(id);
    event.preventDefault();
    event.stopPropagation();

    const startX = event.clientX;
    const startY = event.clientY;
    const startLeft = record.el.offsetLeft;
    const startTop = record.el.offsetTop;
    const startWidth = record.el.offsetWidth;
    const startHeight = record.el.offsetHeight;
    const configuredMinWidth = record.minWidth || 280;
    const configuredMinHeight = record.minHeight || 280;
    const pointerId = event.pointerId;
    try { (event.currentTarget as HTMLElement | null)?.setPointerCapture?.(pointerId); } catch { /* Capture is best-effort. */ }
    record.el.classList.add('is-resizing');

    const move = (moveEvent: PointerEvent) => {
      if (moveEvent.pointerId !== pointerId || this.presentationOverride || this.records.get(id) !== record) return;
      const desktopWidth = this.desktop?.clientWidth || window.innerWidth;
      const desktopHeight = this.desktop?.clientHeight || Math.max(0, window.innerHeight - 64);
      const dx = moveEvent.clientX - startX;
      const dy = moveEvent.clientY - startY;

      let left = startLeft;
      let top = startTop;
      let width = startWidth;
      let height = startHeight;

      const eastMaxWidth = Math.max(1, desktopWidth - startLeft);
      const southMaxHeight = Math.max(1, desktopHeight - startTop);
      const eastMinWidth = Math.min(configuredMinWidth, eastMaxWidth);
      const southMinHeight = Math.min(configuredMinHeight, southMaxHeight);
      if (edge.includes('e')) width = this.clamp(startWidth + dx, eastMinWidth, eastMaxWidth);
      if (edge.includes('s')) height = this.clamp(startHeight + dy, southMinHeight, southMaxHeight);

      if (edge.includes('w')) {
        const rightEdge = Math.min(desktopWidth, startLeft + startWidth);
        const westMinWidth = Math.min(configuredMinWidth, Math.max(1, rightEdge));
        left = this.clamp(startLeft + dx, 0, Math.max(0, rightEdge - westMinWidth));
        width = rightEdge - left;
      }
      if (edge.includes('n')) {
        const bottomEdge = Math.min(desktopHeight, startTop + startHeight);
        const northMinHeight = Math.min(configuredMinHeight, Math.max(1, bottomEdge));
        top = this.clamp(startTop + dy, 0, Math.max(0, bottomEdge - northMinHeight));
        height = bottomEdge - top;
      }

      record.el.style.left = `${left}px`;
      record.el.style.top = `${top}px`;
      record.el.style.width = `${width}px`;
      record.el.style.height = `${height}px`;
    };

    const up = (upEvent: PointerEvent) => {
      if (upEvent.pointerId !== pointerId) return;
      record.el.classList.remove('is-resizing');
      window.removeEventListener('pointermove', move);
      window.removeEventListener('pointerup', up);
      window.removeEventListener('pointercancel', up);
      if (this.records.get(id) !== record) return;
      if (upEvent.type === 'pointercancel' || this.presentationOverride) {
        record.el.style.left = `${startLeft}px`;
        record.el.style.top = `${startTop}px`;
        record.el.style.width = `${startWidth}px`;
        record.el.style.height = `${startHeight}px`;
      }
      this.emit();
      if (record.el.offsetLeft !== startLeft || record.el.offsetTop !== startTop || record.el.offsetWidth !== startWidth || record.el.offsetHeight !== startHeight) this.recoveryHandle.changed();
    };
    window.addEventListener('pointermove', move);
    window.addEventListener('pointerup', up);
    window.addEventListener('pointercancel', up);
  }

  /** Teardown defaults to non-persistent; user-driven closes flow through unregister(). */
  closeAll(persist = false): void {
    this.desktopResizeObserver?.disconnect();
    this.desktopResizeObserver = null;
    this.desktop = null;
    const hadRecords = this.records.size > 0;
    for (const record of [...this.records.values()]) record.el.remove();
    this.records.clear();
    this.activeId = null;
    this.emit();
    if (persist && hadRecords) this.recoveryHandle.changed();
  }

  activeWindowId(): string | null { return this.activeId; }

  /** An optional allow-set enforces Single App View at the window-manager boundary.
   * It prevents keyboard, pointer and programmatic focus of background windows.
   * On returning to Desktop, restore the previously focused desktop window.
   */
  setPresentationAllowedWindows(allowed: ReadonlySet<string> | null): void {
    const current = this.presentationAllowedWindowIds;
    if (current === null && allowed === null) return;
    if (current && allowed && current.size === allowed.size && [...current].every(id => allowed.has(id))) return;
    if (!current && allowed) this.desktopActiveBeforeRestriction = this.activeId;
    this.presentationAllowedWindowIds = allowed ? new Set(allowed) : null;
    if (allowed === null) {
      const previous = this.desktopActiveBeforeRestriction;
      this.desktopActiveBeforeRestriction = null;
      const restore = previous && this.records.get(previous);
      if (restore && !restore.minimized) this.setActive(previous!);
      else if (!this.activeId || !this.records.has(this.activeId) || this.records.get(this.activeId)?.minimized) {
        const next = this.topVisibleRecord();
        this.setActive(next?.id || null);
      }
    } else if (!this.activeId || !this.presentationAllows(this.activeId) || this.records.get(this.activeId)?.minimized) {
      this.setActive(this.topVisibleRecord()?.id || null);
    }
    this.emit();
  }

  private presentationAllows(id: string): boolean {
    return this.presentationAllowedWindowIds === null || this.presentationAllowedWindowIds.has(id);
  }

  setLauncherHome(enabled: boolean): void {
    if (this.launcherHome === enabled) return;
    this.launcherHome = enabled;
    this.emit();
  }

  /** Full-canvas modes change only visibility and hit testing, never window geometry or leases. */
  setPresentationOverride(enabled: boolean): void {
    if (this.presentationOverride === enabled) return;
    this.presentationOverride = enabled;
    if (enabled && (!this.activeId || this.records.get(this.activeId)?.minimized)) {
      const next = this.topVisibleRecord();
      if (next) this.setActive(next.id);
    }
    if (!enabled) this.syncLayouts();
    else this.emit();
  }

  syncLayouts(): void {
    if (this.presentationOverride) { this.emit(); return; }
    let changed = false;
    this.records.forEach(record => { changed = this.constrain(record) || changed; });
    this.emit();
    if (changed) this.recoveryHandle.changed();
  }

  recoverySnapshot(): NelviWindowLayoutRecoveryState {
    return {
      activeWindowId: this.activeId,
      windows: [...this.records.values()].map(record => ({
        id: record.id,
        geometry: this.normalGeometry(record),
        restoreGeometry: record.restore ? this.styleToGeometry(record.restore, this.normalGeometry(record)) : undefined,
        minimized: record.minimized,
        maximized: record.maximized,
        zOrder: this.zOrder(record)
      })).sort((a, b) => a.zOrder - b.zOrder)
    };
  }

  private recoveredState(): NelviWindowLayoutRecoveryState | undefined {
    const payload = this.recovery.remoteProvider<NelviWindowLayoutRecoveryState>(WINDOW_LAYOUT_PROVIDER_ID)?.payload;
    if (!payload || typeof payload !== 'object' || !Array.isArray(payload.windows)) return undefined;
    return payload;
  }

  private recoveredEntry(id: string): NelviWindowLayoutEntry | undefined {
    const entry = this.recoveredState()?.windows.find(item => item && item.id === id);
    if (!entry || !this.validGeometry(entry.geometry)) return undefined;
    return {
      ...entry,
      geometry: this.normalizeGeometry(entry.geometry),
      restoreGeometry: this.validGeometry(entry.restoreGeometry) ? this.normalizeGeometry(entry.restoreGeometry!) : undefined,
      zOrder: Number.isSafeInteger(entry.zOrder) ? entry.zOrder : 1,
      minimized: !!entry.minimized,
      maximized: !!entry.maximized
    };
  }

  private applyMaximized(record: NelviWindowRecord): void {
    record.el.classList.add('maximized');
    record.el.style.left = '0';
    record.el.style.top = '0';
    record.el.style.width = '100%';
    record.el.style.height = '100%';
  }

  private applyGeometry(record: NelviWindowRecord, geometry: NelviWindowGeometry): void {
    const normalized = this.normalizeGeometry(geometry);
    record.el.style.left = `${normalized.left}px`;
    record.el.style.top = `${normalized.top}px`;
    record.el.style.width = `${normalized.width}px`;
    record.el.style.height = `${normalized.height}px`;
    this.constrain(record);
  }

  private normalGeometry(record: NelviWindowRecord): NelviWindowGeometry {
    if (record.maximized && record.restore) return this.styleToGeometry(record.restore, this.captureGeometry(record));
    return this.captureGeometry(record);
  }

  private captureGeometry(record: NelviWindowRecord): NelviWindowGeometry {
    return {
      left: this.pixel(record.el.style.left, record.el.offsetLeft),
      top: this.pixel(record.el.style.top, record.el.offsetTop),
      width: this.pixel(record.el.style.width, record.el.offsetWidth || record.minWidth || 280),
      height: this.pixel(record.el.style.height, record.el.offsetHeight || record.minHeight || 180)
    };
  }

  private constrain(record: NelviWindowRecord): boolean {
    if (this.presentationOverride || !this.desktop || record.maximized) return false;
    const before = this.captureGeometry(record);
    const desktopWidth = Math.max(1, this.desktop.clientWidth);
    const desktopHeight = Math.max(1, this.desktop.clientHeight);
    const minWidth = Math.min(record.minWidth || 280, desktopWidth);
    const minHeight = Math.min(record.minHeight || 180, desktopHeight);
    // A locked axis has a preferred design size, but never forces overflow on a
    // tablet/phone. It returns to its preferred size when space is available again.
    const width = record.resizeWidth === false
      ? responsiveLockedDimension(record.preferredWidth || before.width, desktopWidth)
      : this.clamp(before.width, minWidth, desktopWidth);
    const height = record.resizeHeight === false
      ? responsiveLockedDimension(record.preferredHeight || before.height, desktopHeight)
      : this.clamp(before.height, minHeight, desktopHeight);
    const maxLeft = Math.max(0, desktopWidth - width);
    const maxTop = Math.max(0, desktopHeight - height);
    const next: NelviWindowGeometry = {
      left: this.clamp(before.left, 0, maxLeft),
      top: this.clamp(before.top, 0, maxTop),
      width,
      height
    };
    record.el.style.left = `${next.left}px`;
    record.el.style.top = `${next.top}px`;
    record.el.style.width = `${next.width}px`;
    record.el.style.height = `${next.height}px`;
    return before.left !== next.left || before.top !== next.top || before.width !== next.width || before.height !== next.height;
  }


  /** The browser owns the visual motion, not a timer or a CSS class that may be
   * overridden by application styles.  The same keyframes as window-shell.scss
   * are run directly on the *registered window host*, never its inner chrome.
   */
  private async playWindowTransition(record: NelviWindowRecord, transition: 'opening' | 'minimizing' | 'restoring' | 'closing', reveal?: () => void): Promise<boolean> {
    const isCurrent = () => this.records.get(record.id) === record;
    if (!isCurrent()) return false;
    if (this.prefersReducedMotion() || this.presentationOverride || this.launcherHome) {
      reveal?.();
      record.openingPending = false;
      record.el.classList.remove('is-opening', 'is-restore-prepared', 'is-window-transitioning', 'is-window-reveal-settling');
      record.el.style.removeProperty('opacity');
      return isCurrent();
    }

    const token = (record.transitionToken || 0) + 1;
    record.transitionToken = token;
    record.transition = transition;
    record.el.classList.add('is-window-transitioning');
    const firstOpen = transition === 'opening';
    // Opening retains a hidden base throughout the entire transition. The
    // Web Animation overrides that ordinary base with its sampled frames;
    // opening never toggles a competing CSS visibility rule mid-animation.
    if (!firstOpen) record.el.classList.remove('is-opening', 'is-restoring', 'is-minimizing', 'is-closing', 'is-restore-prepared');
    reveal?.();
    // Opacity is composited on the window host as one layer; frame, controls,
    // content and glass appear at the same instant in every animation frame.
    // Opening and restoring are the same reveal motion; other transitions stay unchanged.
    const frames: Keyframe[] = transition === 'minimizing' ? [
      { opacity: 1, transform: 'translate3d(0,0,0) scale(1)' },
      { opacity: 0, transform: 'translate3d(0,8px,0) scale(.985)' }
    ] : transition === 'closing' ? [
      { opacity: 1, transform: 'translate3d(0,0,0) scale(1)' },
      { opacity: 0, transform: 'translate3d(0,6px,0) scale(.975)' }
    ] : [
      { opacity: 0, transform: 'translate3d(0,4px,0)' },
      { opacity: 1, transform: 'translate3d(0,0,0)' }
    ];
    const duration = transition === 'minimizing' ? 160 : transition === 'closing' ? 190 : 180;
    const easing = transition === 'minimizing' ? 'cubic-bezier(.4,0,1,1)' : transition === 'closing'
      ? 'cubic-bezier(.35,0,.75,.2)' : 'cubic-bezier(.16,1,.3,1)';
    // A detached/hidden window cannot show motion.  Do not wait invisibly and
    // then suddenly hide it: finish that operation immediately instead.
    if (!record.el.isConnected || getComputedStyle(record.el).display === 'none') {
      record.el.classList.remove('is-window-transitioning', 'is-opening', 'is-restore-prepared', 'is-window-reveal-settling');
      record.el.style.removeProperty('opacity');
      record.transition = undefined;
      return isCurrent();
    }
    let animation: Animation;
    try {
      animation = record.el.animate(frames, { duration, easing, fill: 'both' });
      if (firstOpen) {
        // Install the compositor's invisible starting frame BEFORE dropping
        // the CSS preparation frame. No intermediate, fully visible host can
        // be painted between the class change and the animation's first tick.
        animation.pause();
        animation.currentTime = 0;
      }
    } catch {
      // Unsupported animation engine: reveal immediately, not after a fake wait.
      record.el.classList.remove('is-window-transitioning', 'is-opening', 'is-restore-prepared', 'is-window-reveal-settling');
      record.el.style.removeProperty('opacity');
      record.transition = undefined;
      return isCurrent();
    }
    record.motion = animation;
    // Wait for the real rendered animation rather than an unconditional sleep.
    // A bounded fallback prevents a browser with suspended animation timelines
    // from leaving the window unresponsive forever.
    let timeout = 0;
    try {
      if (firstOpen) {
        // Resolve initial layout while the element stays hidden. There is
        // deliberately no class/opacity change before the animation plays.
        // Two animation frames now prime the *paused layer*, rather than
        // starting its 180 ms transition during first-time rasterization.
        // The timeout also covers throttled/background tabs.
        record.el.getBoundingClientRect();
        await new Promise<void>(resolve => {
          let frameA = 0;
          let frameB = 0;
          let done = false;
          const finish = () => {
            if (done) return;
            done = true;
            window.clearTimeout(watchdog);
            if (frameA) window.cancelAnimationFrame(frameA);
            if (frameB) window.cancelAnimationFrame(frameB);
            resolve();
          };
          const watchdog = window.setTimeout(finish, 240);
          frameA = window.requestAnimationFrame(() => {
            frameA = 0;
            frameB = window.requestAnimationFrame(finish);
          });
        });
        if (!isCurrent() || record.transitionToken !== token || record.motion !== animation) return false;
        animation.play();
      }
      await Promise.race([
        animation.finished.catch(() => undefined),
        new Promise<void>(resolve => { timeout = window.setTimeout(resolve, duration + 130); })
      ]);
    } finally {
      window.clearTimeout(timeout);
      if (record.motion === animation) record.motion = undefined;
      if (isCurrent() && record.transitionToken === token && firstOpen) {
        // Drop the hidden base only while the finished animation still owns
        // the rendered final frame. Cancelling it now exposes the same frame,
        // not an intermediate unanimated window.
        record.el.classList.remove('is-opening', 'is-restore-prepared');
        record.el.style.removeProperty('opacity');
      }
      if (isCurrent() && record.transitionToken === token && transition === 'closing') {
        // Keep the final invisible frame until the caller removes the window.
        // Otherwise cancelling a fill:both animation would briefly flash the
        // fully visible window while its destruction is scheduled by Angular.
        record.el.style.opacity = '0';
      }
      animation.cancel();
      if (isCurrent() && record.transitionToken === token) {
        record.el.classList.remove('is-window-transitioning');
        record.transition = undefined;
      }
    }
    return isCurrent() && record.transitionToken === token;
  }

  private releasePendingOpening(record: NelviWindowRecord): void {
    record.openingPending = false;
    record.el.style.removeProperty('opacity');
    record.el.classList.remove('is-opening', 'is-restore-prepared', 'is-window-transitioning', 'is-window-reveal-settling');
  }

  private cancelWindowTransition(record: NelviWindowRecord): void {
    record.transitionToken = (record.transitionToken || 0) + 1;
    record.transition = undefined;
    record.motion?.cancel();
    record.motion = undefined;
    record.el.style.removeProperty('opacity');
    record.el.classList.remove('is-window-transitioning', 'is-opening', 'is-minimizing', 'is-restoring', 'is-restore-prepared', 'is-closing', 'is-window-reveal-settling');
  }

  private prefersReducedMotion(): boolean {
    return typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  }

  private applyMinimizedState(record: NelviWindowRecord, minimized: boolean): void {
    record.minimized = minimized;
    record.el.hidden = minimized;
    record.el.classList.toggle('is-minimized', minimized);
    if (minimized) record.el.setAttribute('aria-hidden', 'true');
    else record.el.removeAttribute('aria-hidden');
    record.el.toggleAttribute('inert', minimized);
  }

  private setActive(id: string | null): void {
    this.records.forEach(item => {
      const active = item.id === id;
      item.el.classList.toggle('active', active);
      item.el.classList.toggle('is-active', active);
      item.el.toggleAttribute('data-active', active);
    });
    this.activeId = id;
  }

  private topVisibleRecord(): NelviWindowRecord | undefined {
    return [...this.records.values()].filter(item => !item.minimized && this.presentationAllows(item.id)).sort((a, b) => this.zOrder(b) - this.zOrder(a))[0];
  }

  private normalizeGeometry(value: NelviWindowGeometry): NelviWindowGeometry {
    return {
      left: Math.max(0, Math.round(Number(value.left) || 0)),
      top: Math.max(0, Math.round(Number(value.top) || 0)),
      width: Math.max(1, Math.round(Number(value.width) || 1)),
      height: Math.max(1, Math.round(Number(value.height) || 1))
    };
  }

  private validGeometry(value: unknown): value is NelviWindowGeometry {
    if (!value || typeof value !== 'object') return false;
    const geometry = value as Record<string, unknown>;
    return ['left', 'top', 'width', 'height'].every(key => Number.isFinite(Number(geometry[key])));
  }

  private geometryToStyle(geometry: NelviWindowGeometry): { left: string; top: string; width: string; height: string } {
    const normalized = this.normalizeGeometry(geometry);
    return { left: `${normalized.left}px`, top: `${normalized.top}px`, width: `${normalized.width}px`, height: `${normalized.height}px` };
  }

  private styleToGeometry(style: { left: string; top: string; width: string; height: string }, fallback: NelviWindowGeometry): NelviWindowGeometry {
    return {
      left: this.pixel(style.left, fallback.left),
      top: this.pixel(style.top, fallback.top),
      width: this.pixel(style.width, fallback.width),
      height: this.pixel(style.height, fallback.height)
    };
  }

  private pixel(value: string, fallback: number): number {
    const parsed = Number.parseFloat(value);
    return Number.isFinite(parsed) ? Math.round(parsed) : Math.round(fallback || 0);
  }

  private zOrder(record: NelviWindowRecord): number {
    const value = Number.parseInt(record.el.style.zIndex || '0', 10);
    return Number.isFinite(value) ? value : 0;
  }

  private clamp(value: number, min: number, max: number): number { return Math.min(Math.max(value, min), Math.max(min, max)); }

  private emit(): void {
    // Hidden inactive windows stay mounted (including their programs), but cannot receive
    // keyboard focus or assistive-technology navigation in single-app modes.
    for (const record of this.records.values()) {
      const hidden = record.minimized || !this.presentationAllows(record.id) || this.launcherHome || (this.presentationOverride && record.id !== this.activeId);
      record.el.toggleAttribute('inert', hidden);
      if (hidden) record.el.setAttribute('aria-hidden', 'true');
      else record.el.removeAttribute('aria-hidden');
    }
    this.windows.set([...this.records.values()].map(record => {
      const geometry = this.normalGeometry(record);
      return {
        id: record.id,
        title: record.title,
        icon: record.icon,
        minimized: record.minimized,
        maximized: record.maximized,
        active: record.id === this.activeId && !record.minimized,
        left: geometry.left,
        top: geometry.top,
        width: geometry.width,
        height: geometry.height,
        zOrder: this.zOrder(record)
      };
    }).sort((a, b) => a.zOrder - b.zOrder));
  }
}
