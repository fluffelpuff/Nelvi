/**
 * Native Compose grants are five-minute Core capabilities, not public page
 * permissions. Both malformed and implausibly long lifetimes fail closed.
 * Pure helper so expiry logic can be tested without an Angular browser.
 */
export const MAX_COMPOSE_GRANT_LIFETIME_MS = 5 * 60_000;
export function composeGrantTimeRemaining(expiresAt: string, now: number): number {
  if (typeof expiresAt !== 'string' || typeof now !== 'number' || !Number.isFinite(now)) return 0;
  const expires = Date.parse(expiresAt);
  if (!Number.isFinite(expires) || expires <= now || expires > now + MAX_COMPOSE_GRANT_LIFETIME_MS + 5_000) return 0;
  return expires - now;
}
