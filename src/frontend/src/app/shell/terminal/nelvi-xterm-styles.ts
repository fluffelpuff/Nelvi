import { NELVI_UI_VERSION } from '../../nelvi-version';

// xterm's helpers and screen require its upstream CSS. Load the same-origin,
// shipped stylesheet before terminal.open(), independently of cached global
// Workspace styles. The fixed URL is build-owned, not provided by an app.
let stylesheetReady: Promise<void> | undefined;
export function ensureXtermStylesheet(): Promise<void> {
  if (stylesheetReady) return stylesheetReady;
  stylesheetReady = new Promise<void>((resolve, reject) => {
    const link = document.createElement('link');
    link.rel = 'stylesheet';
    link.href = `/assets/xterm/xterm.css?ngsw-bypass=1&v=${encodeURIComponent(NELVI_UI_VERSION)}`;
    link.dataset['nelviXtermStylesheet'] = 'true';
    link.onload = () => resolve();
    link.onerror = () => {
      link.remove();
      stylesheetReady = undefined;
      reject(new Error('The local xterm stylesheet could not be loaded'));
    };
    document.head.appendChild(link);
  });
  return stylesheetReady;
}

// xterm.js owns scrolling inside its dynamically created .xterm-viewport.
// Configure that element after terminal.open() and before FitAddon.fit().
// A native thin scrollbar stays available for scrollback; never suppress it.
export function configureXtermScrollbar(container: HTMLElement): void {
  const viewport = container.querySelector<HTMLElement>('.xterm-viewport');
  if (!viewport) throw new Error('xterm scrolling viewport is missing');
  viewport.style.setProperty('scrollbar-width', 'thin');
  // Overlay-scrollbar systems otherwise reserve 0px and may conceal the rail.
  // Reserve a narrow, native gutter without disabling scrollback or thumb dragging.
  viewport.style.setProperty('scrollbar-gutter', 'stable');
  viewport.style.setProperty('scrollbar-color', 'rgba(175, 189, 210, .55) transparent');
}

// Check computed layout, not the parent's initial visibility:hidden state.
// In particular, the xterm helper textarea must never appear as terminal text.
export function xtermStylesApplied(viewport: HTMLElement): boolean {
  const helper = viewport.querySelector<HTMLTextAreaElement>('.xterm-helper-textarea');
  const screen = viewport.querySelector<HTMLElement>('.xterm-screen');
  if (!helper || !screen) return false;
  return getComputedStyle(helper).position === 'absolute' &&
    getComputedStyle(helper).opacity === '0' &&
    getComputedStyle(screen).position === 'relative';
}
