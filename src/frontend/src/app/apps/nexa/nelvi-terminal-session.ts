import type { NelviWebSocketService } from '../../core/nelvi-websocket.service';
import type { NelviAppRuntimeService } from '../runtime/nelvi-app-runtime.service';
import type { NelviTerminalSessionEvent, NelviTerminalSessionHost } from './nelvi-terminal-view.component';

/** What the managed terminal of an application window needs from its application engine. */
export interface NelviTerminalSessionContext {
  ws(): NelviWebSocketService;
  apps(): NelviAppRuntimeService;
  /** The app context sent with every Core request of the terminal. */
  context(): Record<string, unknown>;
  allowed(): boolean;
  destroyed(): boolean;
}

/**
 * Trusted workspace host of the managed terminal (`terminal.session.*`). The application never receives a Core WebSocket, a general RPC interface or
 * permission to open another window.
 */
export function createNelviTerminalSessionHost(owner: NelviTerminalSessionContext): NelviTerminalSessionHost {
  const request = async <T>(method: string, params: Record<string, unknown>, timeoutMs = 30_000): Promise<T> => {
    if (method !== 'terminal.session.close' && (owner.destroyed() || !owner.allowed())) throw new Error('Terminal permission denied');
    return owner.ws().request<T>(method, params, { context: owner.context(), timeoutMs });
  };
  return {
    open: (cols, rows) => request('terminal.session.open', { cols, rows }, 180_000),
    write: async (sessionId, data) => { await request('terminal.session.write', { sessionId, data }); },
    resize: async (sessionId, cols, rows) => { await request('terminal.session.resize', { sessionId, cols, rows }); },
    restore: sessionId => request('terminal.session.restore', { sessionId }),
    close: async sessionId => { await request('terminal.session.close', { sessionId }); },
    listen: callback => owner.ws().on<NelviTerminalSessionEvent>('nelvi.terminal.session', callback),
    onConnection: callback => owner.ws().onConnection(callback),
    action: async (sessionId, event) => {
      let output = ''; let error = ''; let status = 0;
      try {
        if (!owner.allowed()) throw new Error('Terminal permission denied');
        const args = event.args;
        const apps = owner.apps();
        switch (event.command) {
          case 'apps': {
            if (args.length !== 2 || args[0] !== 'open') throw new Error('Usage: apps open <appId>');
            const app = apps.apps().find(item => item.id === args[1]);
            if (!app) throw new Error('App unavailable');
            const id = apps.open(app);
            output = id ? `App started: ${id}\n` : 'App opening requested\n';
            break;
          }
          case 'ps': {
            if (args.length !== 0) throw new Error('Usage: ps');
            output = apps.instances().filter(item => item.lifecycle !== 'closed')
              .map(item => `${item.id}  ${item.app.id}  ${item.lifecycle}`).join('\n');
            if (output) output += '\n';
            break;
          }
          case 'kill': {
            if (args.length !== 1) throw new Error('Usage: kill <appInstanceId>');
            const instance = apps.instances().find(item => item.id === args[0]);
            if (!instance) throw new Error('App instance unavailable');
            if (!await apps.requestTerminateInstance(instance.id)) throw new Error('App termination cancelled');
            output = `App stopped: ${instance.id}\n`;
            break;
          }
          default: throw new Error('Unsupported workspace operation');
        }
      } catch (problem) { status = 1; error = problem instanceof Error ? problem.message : String(problem); }
      await request('terminal.session.action.respond', { sessionId, requestId: event.requestId, output, error, status });
    },
  };
}
