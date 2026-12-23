/** Wait for real terminal dimensions before printing startup text.
 * The terminal window may be invisible while Angular lays it out; visibility
 * hidden preserves geometry, whereas the xterm initial column count does not.
 * RAF is injected to keep the sizing contract deterministic in tests.
 */
export async function waitForTerminalViewport(
  hasUsableDimensions: () => boolean,
  nextAnimationFrame: () => Promise<void>,
  cancelled: () => boolean,
  maxFrames = 16
): Promise<boolean> {
  for (let frame = 0; frame <= maxFrames; frame++) {
    if (cancelled()) return false;
    if (hasUsableDimensions()) return true;
    if (frame < maxFrames) await nextAnimationFrame();
  }
  return false;
}
