/** Public client-only presentation policy. No app capabilities or privileges live here. */
export type NelviWorkspaceMode = 'desktop' | 'single' | 'tabs' | 'sidebar' | 'dashboard';
export type NelviInputProfile = 'mouse' | 'touch';
export type NelviDesktopPresentation = 'desktop' | 'launcher';

export function resolveDesktopPresentation(mode: NelviWorkspaceMode, phone: boolean): NelviDesktopPresentation {
  return mode === 'desktop' && phone ? 'launcher' : 'desktop';
}
export const NELVI_AVAILABLE_WORKSPACE_MODES: readonly NelviWorkspaceMode[] = ['desktop', 'single', 'tabs', 'sidebar', 'dashboard'];
export const NELVI_PHONE_MAX_WIDTH = 640;

export function safeWorkspaceMode(value: unknown): NelviWorkspaceMode {
  return value === 'single' || value === 'tabs' || value === 'sidebar' || value === 'dashboard' ? value : 'desktop';
}
export function workspaceIsPhone(width: number): boolean {
  return Number.isFinite(width) && width > 0 && width <= NELVI_PHONE_MAX_WIDTH;
}
export function shouldUseTouchProfile(pointerType: string, sinceTouchMs: number): NelviInputProfile | null {
  if (pointerType === 'touch') return 'touch';
  // Synthetic compatibility mouse events after a real touch are not a new device.
  if (pointerType === 'mouse' && sinceTouchMs >= 900) return 'mouse';
  return null;
}

/** A server response may contain older or malformed values. Never enable a mode
 * just because an untrusted preference names it. The organization allow-list
 * is authoritative for presentation, and authorization remains in Core. */
export function reconcileWorkspaceMode(
  rawAllowed: readonly unknown[] | unknown,
  rawPreferred: unknown,
  rawDefault: unknown
): { allowed: readonly NelviWorkspaceMode[]; mode: NelviWorkspaceMode } {
  const allowed = Array.isArray(rawAllowed)
    ? NELVI_AVAILABLE_WORKSPACE_MODES.filter(mode => rawAllowed.includes(mode))
    : [];
  // When a response has no usable allowed modes, keep the existing safe
  // boot fallback. Server-side permission checks still guard app operations.
  const safeAllowed = allowed.length ? allowed : ['desktop' as const];
  const preferred = NELVI_AVAILABLE_WORKSPACE_MODES.find(mode => mode === rawPreferred);
  const orgDefault = NELVI_AVAILABLE_WORKSPACE_MODES.find(mode => mode === rawDefault);
  return {
    allowed: safeAllowed,
    mode: preferred && safeAllowed.includes(preferred) ? preferred :
      orgDefault && safeAllowed.includes(orgDefault) ? orgDefault : safeAllowed[0]
  };
}

/** Mobile-only controls must never hide desktop windows after a resize. */
export function showWorkspaceOverlay(
  mode: NelviWorkspaceMode, phone: boolean, mobileHome: boolean,
  mobileSwitcher: boolean, dashboardHome: boolean
): boolean {
  return (phone && mode === 'desktop' && (mobileHome || mobileSwitcher)) ||
    (mode === 'dashboard' && dashboardHome);
}

/** Only managed app windows matching the policy-assigned app belong to Single App
 * presentation. The runtime still owns those windows; this does not grant APIs. */
export function assignedSingleAppWindowIds(
  windows: readonly { id: string; app: { id: string } }[],
  assignedAppId: string
): ReadonlySet<string> {
  if (!assignedAppId) return new Set<string>();
  return new Set(windows.filter(item => item.app.id === assignedAppId && item.id).map(item => item.id));
}
