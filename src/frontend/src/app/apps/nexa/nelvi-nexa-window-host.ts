/**
 * The host of one Nexa window. It gives a program the Core API methods the contract marks as
 * callable by applications, Core events the application may see, and the shell
 * functions of its own window. The Core still authorizes every call.
 */
import type { NelviNexaShell } from './nelvi-nexa-bridge';
import type { NelviNexaWindowHost } from './nelvi-nexa-window.component';

export interface NelviNexaWindowDeps {
  /** One Core request, with the window's context (organization, app, window). */
  request(method: string, params: Record<string, unknown>): Promise<unknown>;
  /** Core API methods applications may call (`system.api.describe`, `appCallable`). */
  apiMethods: ReadonlySet<string>;
  /** Listens for a Core event topic; returns the unsubscribe function. */
  on(topic: string, listener: (data: unknown, event: unknown) => void): () => void;
  /** Whether this application may see an event (organization, scope, permissions). */
  canForwardEvent(topic: string, data: unknown): boolean;
  /** Calls the listener when the language of the Shell changed; returns the unsubscribe function. */
  onLocale(listener: () => void): () => void;
  /** Delivers the id of a command the user ran; returns the unsubscribe function. */
  onCommand(listener: (id: string) => void): () => void;
  shell: NelviNexaShell;
}

/** Reads the methods applications may call from the Core's API description. */
export async function loadAppCallableMethods(request: (method: string, params: Record<string, unknown>) => Promise<unknown>): Promise<Set<string>> {
  const contract = await request('system.api.describe', {}) as { methods?: readonly { name?: string; appCallable?: boolean }[] };
  const methods = new Set<string>();
  for (const method of contract?.methods ?? []) if (method?.appCallable && method.name) methods.add(method.name);
  return methods;
}

/** Methods whose answer is the settings view the Shell has to take over. */
const SETTINGS_ANSWERS: ReadonlySet<string> = new Set(['settings.update', 'wallpapers.unsplash.select']);

/**
 * Core subscriptions that live until they are given back. A Nexa program has no hook for the
 * closing of its window, and the Core allows only a few of them per connection.
 */
const HELD: Readonly<Record<string, { readonly release: string; readonly key: string }>> = {
  'system.performance.subscribe': { release: 'system.performance.unsubscribe', key: 'subscriptionId' },
};

const PENDING_INSTALLS: ReadonlySet<string> = new Set(['repositories.install', 'nar.artifacts.install', 'nar.inbox.install', 'nar.installations.rollback']);

export function createNelviNexaWindowHost(deps: NelviNexaWindowDeps): NelviNexaWindowHost & { dispose(): void } {
  const held = new Map<string, Record<string, unknown>>();
  let disposed = false;
  const release = (method: string, params: Record<string, unknown>): void => { void deps.request(method, params).catch(() => undefined); };
  return {
    shell: deps.shell,
    requestApi: async (method, params) => {
      if (!deps.apiMethods.has(method)) throw Object.assign(new Error(`API method ${method} is not allowed for applications`), { code: 'NEXA_METHOD_NOT_ALLOWED' });
      let answer: unknown;
      try {
        answer = await deps.request(method, params);
      } catch (error) {
        // The installation goes on in the background: that is a result, not a failure.
        if (PENDING_INSTALLS.has(method) && (error as { code?: unknown } | null)?.code === 'NATIVE_INSTALL_PENDING') return { nativeInstallPending: true };
        // A program sees only the message, so the publisher decisions it explains itself arrive as their code.
        const code = (error as { code?: unknown } | null)?.code;
        if (typeof code === 'string' && code.startsWith('NATIVE_PUBLISHER_')) throw Object.assign(new Error(code), { code });
        throw error;
      }
      if (SETTINGS_ANSWERS.has(method)) await deps.shell.applySettings(answer);
      const rule = HELD[method];
      const value = rule ? (answer as Record<string, unknown> | null)?.[rule.key] : undefined;
      if (rule && typeof value === 'string' && value) {
        if (disposed) release(rule.release, { [rule.key]: value });
        else held.set(`${rule.release} ${value}`, { [rule.key]: value });
      }
      for (const entry of Object.values(HELD)) if (entry.release === method) held.delete(`${method} ${String(params[entry.key])}`);
      return answer;
    },
    dispose: () => {
      disposed = true;
      for (const [name, params] of held) release(name.slice(0, name.indexOf(' ')), params);
      held.clear();
    },
    subscribeCommand: deps.onCommand,
    subscribeEvent: (topic, deliver) => topic === 'nelvi.locale.changed'
      ? deps.onLocale(deliver)
      : deps.on(topic, (data) => { if (deps.canForwardEvent(topic, data)) deliver(); }),
  };
}
