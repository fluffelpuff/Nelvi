/** Optional author-defined window rules. They restrict user actions, not responsive layout. */
export interface NelviWindowConstraints {
  resizable?: boolean;
  allowMaximize?: boolean;
  resizeWidth?: boolean;
  resizeHeight?: boolean;
  fixed?: boolean;
}

export interface NelviResolvedWindowConstraints {
  resizeWidth: boolean;
  resizeHeight: boolean;
  allowMaximize: boolean;
}

export function resolveWindowConstraints(input: NelviWindowConstraints = {}): NelviResolvedWindowConstraints {
  const locked = input.fixed === true;
  return {
    resizeWidth: !locked && input.resizable !== false && input.resizeWidth !== false,
    resizeHeight: !locked && input.resizable !== false && input.resizeHeight !== false,
    allowMaximize: !locked && input.allowMaximize !== false
  };
}

/** Fixed axes grow back to their preferred size after the viewport expands. */
export function responsiveLockedDimension(preferred: number, available: number): number {
  const usable = Math.max(1, available - Math.min(32, available));
  return Math.max(1, Math.min(Math.max(1, preferred), usable));
}
