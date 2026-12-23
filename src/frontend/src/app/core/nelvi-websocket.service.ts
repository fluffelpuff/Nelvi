import { Injectable, signal } from '@angular/core';
import { beginWorkspaceRequest, workspaceDiagnostic } from './workspace-diagnostics';
import { nelviStartupDiagnostics } from './nelvi-startup-diagnostics';
import { NelviClientPlatformService } from './nelvi-client-platform.service';
import { NelviLocaleService } from './nelvi-locale.service';
import { NelviWorkspaceAttachment, NelviWorkspaceLeaseGrant } from './nelvi-workspace.models';
import {
  NELVI_PROTOCOL,
  NelviConnectionState,
  NelviProgressMessage,
  NelviProgressValue,
  NelviProtocolErrorBody,
  NelviProtocolWelcome,
  NelviReadableStream,
  NelviRequestOptions,
  NelviRpcEvent,
  NelviRpcResponse,
  NelviStreamChunk,
  NelviStreamDescriptor,
  NelviStreamEnd,
  NelviStreamErrorMessage
} from './nelvi.models';

const EVENT_CURSOR_KEY = 'nelvi.protocol.eventCursor';
const WORKSPACE_RESUME_KEY = 'nelvi.workspace.resume';

interface PendingRequest {
  resolve: (value: unknown) => void;
  reject: (reason?: unknown) => void;
  timer: number;
  abortCleanup?: () => void;
  onProgress?: (progress: NelviProgressValue, message: NelviProgressMessage) => void;
}

type EventHandler = (data: unknown, event: NelviRpcEvent) => void;
type ConnectionHandler = (state: NelviConnectionState) => void;
type WelcomeHandler = (welcome: NelviProtocolWelcome) => void;

type StreamWireMessage = NelviStreamChunk | NelviStreamEnd | NelviStreamErrorMessage;

export class NelviProtocolError extends Error {
  readonly code: string;
  readonly category: string;
  readonly retryable: boolean;
  readonly details?: unknown;
  readonly requestId?: string;
  readonly traceId?: string;

  constructor(body: NelviProtocolErrorBody, options: { requestId?: string; traceId?: string } = {}) {
    super(body.message || body.code || 'Nelvi Protocol error');
    this.name = 'NelviProtocolError';
    this.code = body.code;
    this.category = body.category;
    this.retryable = body.retryable;
    this.details = body.details;
    this.requestId = options.requestId;
    this.traceId = options.traceId;
  }
}

class ReadableProtocolStream<T> implements NelviReadableStream<T> {
  readonly closed: Promise<unknown>;
  private resolveClosed!: (value: unknown) => void;
  private rejectClosed!: (reason?: unknown) => void;
  private readonly values: T[] = [];
  private readonly waiters: Array<{ resolve: (result: IteratorResult<T>) => void; reject: (reason?: unknown) => void }> = [];
  private done = false;
  private failure: unknown = null;

  constructor(
    readonly descriptor: NelviStreamDescriptor,
    private readonly cancelRemote: (streamId: string, reason?: string) => Promise<boolean>,
    private readonly dispose: () => void
  ) {
    this.closed = new Promise((resolve, reject) => {
      this.resolveClosed = resolve;
      this.rejectClosed = reject;
    });
  }

  push(value: T): void {
    if (this.done) return;
    const waiter = this.waiters.shift();
    if (waiter) waiter.resolve({ value, done: false });
    else this.values.push(value);
  }

  finish(summary?: unknown): void {
    if (this.done) return;
    this.done = true;
    this.resolveClosed(summary);
    this.dispose();
    while (this.waiters.length) this.waiters.shift()!.resolve({ value: undefined as T, done: true });
  }

  fail(error: unknown): void {
    if (this.done) return;
    this.done = true;
    this.failure = error;
    this.rejectClosed(error);
    this.dispose();
    while (this.waiters.length) this.waiters.shift()!.reject(error);
  }

  async cancel(reason = 'client cancelled stream'): Promise<boolean> {
    if (this.done) return false;
    const accepted = await this.cancelRemote(this.descriptor.streamId, reason);
    if (!accepted) this.finish({ reason: 'not-active' });
    return accepted;
  }

  [Symbol.asyncIterator](): AsyncIterator<T> {
    return {
      next: () => {
        if (this.values.length) return Promise.resolve({ value: this.values.shift()!, done: false });
        if (this.failure) return Promise.reject(this.failure);
        if (this.done) return Promise.resolve({ value: undefined as T, done: true });
        return new Promise<IteratorResult<T>>((resolve, reject) => this.waiters.push({ resolve, reject }));
      },
      return: async () => {
        await this.cancel('iterator closed');
        return { value: undefined as T, done: true };
      }
    };
  }
}

/**
 * The Workspace's single connection to the Core (Nelvi Protocol nelvi/1).
 *
 * Life cycle:
 *  - connect() opens the socket, sends hello (session token, last event
 *    cursor, workspace lease) and resolves with the server's welcome;
 *  - request() sends one RPC and resolves with its response; every request
 *    has a client timeout and can be aborted, both send a cancel to the Core;
 *  - events update the persisted cursor so a reconnect replays what was
 *    missed; a replay gap is announced as the local event protocol.replay.gap;
 *  - a lost socket rejects all pending requests and streams with a retryable
 *    error and reconnects with exponential backoff. Requests are never
 *    re-sent automatically: the caller decides whether a write is repeated.
 *
 * Liveness: the Core sends a heartbeat every intervalMs. A socket that stays
 * silent longer than timeoutMs is dropped by the watchdog. Browsers notice a
 * dead TCP connection (sleep, network change) only after minutes otherwise.
 */
@Injectable({ providedIn: 'root' })
export class NelviWebSocketService {
  readonly state = signal<NelviConnectionState>('disconnected');
  readonly latencyMs = signal<number | null>(null);
  readonly reconnectAttempt = signal(0);
  readonly welcome = signal<NelviProtocolWelcome | null>(null);
  readonly workspaceLease = signal<NelviWorkspaceLeaseGrant | null>(null);

  private socket: WebSocket | null = null;
  private connectPromise: Promise<NelviProtocolWelcome> | null = null;
  private sequence = 0;
  private reconnectTimer: number | null = null;
  private stopped = false;
  private sessionToken = '';
  private lastEventCursor = Number(sessionStorage.getItem(EVENT_CURSOR_KEY) || 0) || 0;
  private readonly pending = new Map<string, PendingRequest>();
  private readonly eventHandlers = new Map<string, Set<EventHandler>>();
  private readonly connectionHandlers = new Set<ConnectionHandler>();
  private readonly welcomeHandlers = new Set<WelcomeHandler>();
  private readonly streams = new Map<string, ReadableProtocolStream<unknown>>();
  private readonly streamBacklog = new Map<string, StreamWireMessage[]>();
  private readonly controlWaiters = new Map<string, { resolve: (accepted: boolean) => void; timer: number }>();
  private watchdogTimer: number | null = null;
  private lastMessageAt = 0;

  constructor(private readonly platform: NelviClientPlatformService, private readonly locale: NelviLocaleService) {
    // When the network returns, skip the remaining backoff delay. A tab that
    // becomes visible again checks at once whether its socket is still alive.
    window.addEventListener('online', () => this.reconnectNow());
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') this.checkLiveness();
    });
  }

  setSessionToken(token: string): void { this.sessionToken = String(token || '').trim(); }
  clearSessionToken(): void { this.sessionToken = ''; }
  // The compatibility credential can only reach legacy registry/bundle UI.
  // All NAR resources use authenticated WebSocket RPC and never need GET headers.

  acceptWorkspaceAttachment(attachment: NelviWorkspaceAttachment): void {
    if (!attachment?.lease?.sessionId || !Number.isFinite(attachment.lease.generation) || attachment.lease.generation <= 0) {
      this.clearWorkspaceLease();
      return;
    }
    this.setWorkspaceLease(attachment.lease);
  }

  clearWorkspaceLease(): void {
    if (this.workspaceLease()) nelviStartupDiagnostics.record('workspace.lease.clear',{generation:this.workspaceLease()!.generation});
    this.workspaceLease.set(null);
    sessionStorage.removeItem(WORKSPACE_RESUME_KEY);
  }

  connect(): Promise<NelviProtocolWelcome> {
    this.stopped = false;
    if (this.socket?.readyState === WebSocket.OPEN && this.welcome()) return Promise.resolve(this.welcome()!);
    if (this.connectPromise) return this.connectPromise;

    const reconnecting = this.reconnectAttempt() > 0;
    this.setConnectionState(reconnecting ? 'reconnecting' : 'connecting');
    nelviStartupDiagnostics.record('ws.connect',{reconnect:reconnecting,attempt:this.reconnectAttempt(),hasLease:Boolean(this.workspaceLease())});

    const attempt: Promise<NelviProtocolWelcome> = new Promise<NelviProtocolWelcome>((resolve, reject) => {
      const socket = new WebSocket(this.platform.websocketUrl());
      this.socket = socket;
      const helloId = this.nextId('hello');
      let welcomed = false;
      let settled = false;

      // Ends this attempt before a welcome. Only the attempt that is still
      // current may clear connectPromise: a late timer of an old attempt
      // must not detach a newer connection from it.
      const failHandshake = (error: Error) => {
        if (welcomed || settled) return;
        settled = true;
        window.clearTimeout(initialTimeout);
        if (this.connectPromise === attempt) this.connectPromise = null;
        reject(error);
      };

      const initialTimeout = window.setTimeout(() => {
        if (welcomed) return;
        try { socket.close(4000, 'handshake timeout'); } catch { /* ignore */ }
        failHandshake(new Error(this.locale.t('protocol.HANDSHAKE_TIMEOUT')));
      }, 10_000);

      socket.addEventListener('open', () => {
        nelviStartupDiagnostics.record('ws.open',{resumeAttempted:Boolean(this.workspaceResumePayload())});
        socket.send(JSON.stringify({
          protocol: NELVI_PROTOCOL,
          type: 'hello',
          id: helloId,
          supported: [NELVI_PROTOCOL],
          client: this.platform.clientInfo(),
          resume: {
            sessionToken: this.sessionToken || undefined,
            lastEventCursor: this.lastEventCursor || undefined,
            workspace: this.workspaceResumePayload()
          }
        }));
      }, { once: true });

      socket.addEventListener('message', event => {
        if (this.socket !== socket) return;
        this.lastMessageAt = Date.now();
        const raw = String(event.data || '');
        let message: any;
        try { message = JSON.parse(raw); }
        catch { console.warn(this.locale.t('protocol.INVALID_SERVER_RESPONSE')); return; }

        if (!welcomed) {
          if (message?.type === 'protocol.error') {
            failHandshake(new NelviProtocolError(this.localizedError(message.error || { code: 'PROTOCOL_ERROR', message: '', category: 'protocol', retryable: false })));
            return;
          }
          if (settled || message?.type !== 'welcome' || message?.id !== helloId || message?.protocol !== NELVI_PROTOCOL) return;
          welcomed = true;
          window.clearTimeout(initialTimeout);
          const welcome = message as NelviProtocolWelcome;
          nelviStartupDiagnostics.record('ws.welcome',{attached:Boolean(welcome.workspace?.attached),resumeAttempted:Boolean(welcome.workspace?.resumeAttempted),code:welcome.workspace?.error?.code || 'none'});
          this.applyWelcomeWorkspace(welcome);
          this.applyReplayInfo(welcome);
          this.welcome.set(welcome);
          if (this.connectPromise === attempt) this.connectPromise = null;
          this.reconnectAttempt.set(0);
          this.startWatchdog(socket, welcome.heartbeat);
          this.setConnectionState('connected');
          this.welcomeHandlers.forEach(handler => this.safe(() => handler(welcome), 'welcome handler'));
          if (welcome.replay.gap) {
            this.emitLocalEvent('protocol.replay.gap', welcome.replay);
          }
          resolve(welcome);
          return;
        }
        this.handleMessage(message);
      });

      socket.addEventListener('error', () => {
        nelviStartupDiagnostics.record('ws.error',{code:welcomed?'AFTER_WELCOME':'BEFORE_WELCOME'});
        failHandshake(new Error(this.locale.protocolError('CONNECTION_FAILED')));
      });
      socket.addEventListener('close', event => {
        // The Core may close before its welcome (state unavailable, rejected
        // hello) without an error event. Fail the attempt at once instead of
        // leaving the caller waiting for the handshake timeout.
        failHandshake(new Error(this.locale.protocolError('CONNECTION_FAILED')));
        this.handleClose(socket, event.code, event.wasClean);
      });
    });

    this.connectPromise = attempt;
    // Covers every failure path, including a WebSocket constructor that
    // throws: a rejected attempt must never stay cached as connectPromise.
    attempt.catch(() => { if (this.connectPromise === attempt) this.connectPromise = null; });
    return attempt;
  }

  /** Closes the connection on purpose (logout, shutdown); no reconnect follows. */
  disconnect(): void {
    this.stopped = true;
    if (this.reconnectTimer !== null) window.clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
    this.stopWatchdog();
    try { this.socket?.close(1000, 'client shutdown'); } catch { /* ignore */ }
    this.socket = null;
    this.welcome.set(null);
    this.rejectPending(new NelviProtocolError({ code: 'CONNECTION_CLOSED', message: this.locale.protocolError('CONNECTION_CLOSED'), category: 'transport', retryable: true }));
    this.failStreams(new NelviProtocolError({ code: 'CONNECTION_CLOSED', message: this.locale.protocolError('CONNECTION_CLOSED'), category: 'transport', retryable: true }));
    this.setConnectionState('disconnected');
  }

  /**
   * Sends one RPC. The Core caps timeoutMs at its own maximum; the client
   * timer uses the same value, so both sides give up together. On timeout or
   * abort a cancel is sent and the promise rejects; a response arriving later
   * is dropped because its id is no longer pending.
   */
  async request<T, TProgress = unknown>(
    method: string,
    params: Record<string, unknown> = {},
    options: number | NelviRequestOptions<TProgress> = {}
  ): Promise<T> {
    const normalized: NelviRequestOptions<TProgress> = typeof options === 'number' ? { timeoutMs: options } : options;
    await this.connect();
    const socket = this.socket;
    if (!socket || socket.readyState !== WebSocket.OPEN) throw new Error(this.locale.protocolError('NOT_CONNECTED'));
    if (normalized.signal?.aborted) throw new DOMException('Request aborted', 'AbortError');

    const id = this.nextId('req');
    const finishDiagnostic = beginWorkspaceRequest(method,normalized.context?.windowId || '');
    const timeoutMs = Math.max(1000, normalized.timeoutMs ?? 30_000);
    return new Promise<T>((resolve, reject) => {
      const timer = window.setTimeout(() => {
        const pending = this.pending.get(id);
        if (!pending) return;
        this.pending.delete(id);
        pending.abortCleanup?.();
        this.sendCancel(id, 'client timeout');
        finishDiagnostic('CLIENT_TIMEOUT');
        reject(new NelviProtocolError({ code: 'CLIENT_TIMEOUT', message: this.locale.t('protocol.CLIENT_TIMEOUT',{method}), category: 'timeout', retryable: true }, { requestId: id }));
      }, timeoutMs);

      let abortCleanup: (() => void) | undefined;
      if (normalized.signal) {
        const abort = () => {
          const pending = this.pending.get(id);
          if (!pending) return;
          this.pending.delete(id);
          window.clearTimeout(pending.timer);
          this.sendCancel(id, 'abort signal');
          finishDiagnostic('ABORTED');
          reject(new DOMException('Request aborted', 'AbortError'));
        };
        normalized.signal.addEventListener('abort', abort, { once: true });
        abortCleanup = () => normalized.signal?.removeEventListener('abort', abort);
      }

      this.pending.set(id, {
        resolve: value => { finishDiagnostic('ok'); resolve(value as T); },
        reject: reason => { finishDiagnostic(reason instanceof NelviProtocolError ? reason.code : 'failed'); reject(reason); },
        timer,
        abortCleanup,
        onProgress: normalized.onProgress as PendingRequest['onProgress']
      });

      try {
        socket.send(JSON.stringify({
          protocol: NELVI_PROTOCOL,
          type: 'request',
          id,
          method,
          params,
          context: normalized.context || this.defaultContext(),
          timeoutMs,
          idempotencyKey: normalized.idempotencyKey || undefined
        }));
      } catch (error) {
        // Params that cannot be serialized never reached the Core: end the
        // request now instead of leaving it to the timeout and a cancel for
        // an id the Core never saw.
        this.pending.delete(id);
        window.clearTimeout(timer);
        abortCleanup?.();
        finishDiagnostic('SEND_FAILED');
        reject(error);
      }
    });
  }

  async requestStream<T>(
    method: string,
    params: Record<string, unknown> = {},
    options: number | NelviRequestOptions = {}
  ): Promise<NelviReadableStream<T>> {
    const descriptor = await this.request<NelviStreamDescriptor>(method, params, options);
    if (!descriptor?.streamId || descriptor.direction !== 'server-to-client') {
      throw new NelviProtocolError({ code: 'INVALID_STREAM', message: this.locale.t('protocol.INVALID_STREAM',{method}), category: 'protocol', retryable: false });
    }
    const stream = new ReadableProtocolStream<T>(
      descriptor,
      (streamId, reason) => this.cancelStream(streamId, reason),
      () => this.streams.delete(descriptor.streamId)
    );
    this.streams.set(descriptor.streamId, stream as ReadableProtocolStream<unknown>);
    const backlog = this.streamBacklog.get(descriptor.streamId) || [];
    this.streamBacklog.delete(descriptor.streamId);
    backlog.forEach(message => this.deliverStreamMessage(message));
    return stream;
  }

  async ping(): Promise<number> {
    const started = performance.now();
    await this.request<{ pong: boolean }>('system.ping', {}, 5000);
    const value = Math.max(0, Math.round(performance.now() - started));
    this.latencyMs.set(value);
    return value;
  }

  on<T>(topic: string, handler: (data: T, event: NelviRpcEvent<T>) => void): () => void {
    const wrapped: EventHandler = (value, event) => handler(value as T, event as NelviRpcEvent<T>);
    const handlers = this.eventHandlers.get(topic) || new Set<EventHandler>();
    handlers.add(wrapped);
    this.eventHandlers.set(topic, handlers);
    return () => {
      handlers.delete(wrapped);
      // Topics with per-window names would otherwise leave empty sets behind.
      if (!handlers.size && this.eventHandlers.get(topic) === handlers) this.eventHandlers.delete(topic);
    };
  }

  onConnection(handler: ConnectionHandler): () => void {
    this.connectionHandlers.add(handler);
    handler(this.state());
    return () => this.connectionHandlers.delete(handler);
  }

  onWelcome(handler: WelcomeHandler): () => void {
    this.welcomeHandlers.add(handler);
    const current = this.welcome();
    if (current) handler(current);
    return () => this.welcomeHandlers.delete(handler);
  }

  private handleMessage(payload: any): void {
    if (!payload || payload.protocol !== NELVI_PROTOCOL) return;

    if (payload.type === 'heartbeat') {
      const sentAt = Date.parse(String(payload.time || ''));
      if (Number.isFinite(sentAt)) this.latencyMs.set(Math.max(0, Date.now() - sentAt));
      this.send({ protocol: NELVI_PROTOCOL, type: 'heartbeat.ack', id: payload.id, sequence: payload.sequence, clientTime: new Date().toISOString() });
      return;
    }

    if (payload.type === 'response') {
      const response = payload as NelviRpcResponse;
      const pending = this.pending.get(response.id);
      if (!pending) return;
      this.pending.delete(response.id);
      window.clearTimeout(pending.timer);
      pending.abortCleanup?.();
      if (response.ok) {
        pending.resolve(response.result);
      } else {
        const error = new NelviProtocolError(this.localizedError(response.error || { code: 'BACKEND_ERROR', message: '', category: 'application', retryable: false }), { requestId: response.id, traceId: response.meta?.traceId });
        // Workspace fencing failures can arrive as ordinary RPC responses, not
        // only protocol.error frames. Clear the browser-side grant immediately
        // so no later call keeps using stale ownership metadata.
        if (this.isTerminalWorkspaceError(error.code)) {
          nelviStartupDiagnostics.record('workspace.fenced',{code:error.code,source:'response',generation:this.workspaceLease()?.generation || 0});
          this.clearWorkspaceLease();
        }
        pending.reject(error);
      }
      return;
    }

    if (payload.type === 'progress') {
      const progress = payload as NelviProgressMessage;
      const pending = this.pending.get(progress.requestId);
      if (pending?.onProgress) this.safe(() => pending.onProgress!(progress.progress, progress), `progress '${progress.requestId}'`);
      return;
    }

    if (payload.type === 'event') {
      const event = payload as NelviRpcEvent;
      workspaceDiagnostic('events',event.topic,'received','',undefined,event.organizationId);
      if (Number.isFinite(event.cursor) && event.cursor > this.lastEventCursor) {
        this.lastEventCursor = event.cursor;
        sessionStorage.setItem(EVENT_CURSOR_KEY, String(event.cursor));
      }
      this.eventHandlers.get(event.topic)?.forEach(handler => this.safe(() => handler(event.data, event), `event '${event.topic}'`));
      return;
    }

    if (payload.type === 'stream.chunk' || payload.type === 'stream.end' || payload.type === 'stream.error') {
      this.deliverStreamMessage(payload as StreamWireMessage);
      return;
    }

    if (payload.type === 'cancel.ack' || payload.type === 'stream.cancel.ack') {
      const waiter = this.controlWaiters.get(String(payload.id || ''));
      if (!waiter) return;
      this.controlWaiters.delete(String(payload.id));
      window.clearTimeout(waiter.timer);
      waiter.resolve(payload.accepted === true);
      return;
    }

    if (payload.type === 'protocol.error') {
      const error = new NelviProtocolError(this.localizedError(payload.error || { code: 'PROTOCOL_ERROR', message: '', category: 'protocol', retryable: false }));
      if (this.isTerminalWorkspaceError(error.code)) {
        nelviStartupDiagnostics.record('workspace.fenced',{code:error.code,source:'protocol',generation:this.workspaceLease()?.generation || 0});
        this.clearWorkspaceLease();
      }
      workspaceDiagnostic('console','protocol.error',error.code);
      console.error(error);
      if (payload.fatal === true) this.socket?.close(4002, 'fatal protocol error');
    }
  }

  private workspaceResumePayload(): { sessionId: string; leaseGeneration: number } | undefined {
    try {
      const raw = sessionStorage.getItem(WORKSPACE_RESUME_KEY);
      if (!raw) return undefined;
      const value = JSON.parse(raw) as { sessionId?: unknown; leaseGeneration?: unknown };
      const sessionId = String(value.sessionId || '').trim();
      const leaseGeneration = Number(value.leaseGeneration || 0);
      if (!sessionId || !Number.isSafeInteger(leaseGeneration) || leaseGeneration <= 0) return undefined;
      return { sessionId, leaseGeneration };
    } catch {
      sessionStorage.removeItem(WORKSPACE_RESUME_KEY);
      return undefined;
    }
  }

  private setWorkspaceLease(lease: NelviWorkspaceLeaseGrant): void {
    nelviStartupDiagnostics.record('workspace.lease.set',{generation:lease.generation});
    this.workspaceLease.set(lease);
    sessionStorage.setItem(WORKSPACE_RESUME_KEY, JSON.stringify({ sessionId: lease.sessionId, leaseGeneration: lease.generation }));
  }

  private applyWelcomeWorkspace(welcome: NelviProtocolWelcome): void {
    if (!welcome.session.authenticated) {
      nelviStartupDiagnostics.record('workspace.welcome.unauthenticated');
      this.clearWorkspaceLease();
      return;
    }
    const workspace = welcome.workspace;
    if (workspace?.attached && workspace.sessionId && Number(workspace.leaseGeneration) > 0) {
      this.setWorkspaceLease({
        sessionId: workspace.sessionId,
        clientInstanceId: this.platform.clientInstanceId(),
        generation: Number(workspace.leaseGeneration),
        expiresAt: String(workspace.expiresAt || ''),
        renewAt: String(workspace.renewAt || '')
      });
      return;
    }
    if (workspace?.resumeAttempted && workspace.error && !workspace.error.retryable) {
      nelviStartupDiagnostics.record('workspace.resume.failed',{code:workspace.error.code || 'UNKNOWN'});
      this.clearWorkspaceLease();
    }
  }

  private localizedError(body: NelviProtocolErrorBody): NelviProtocolErrorBody {
    const message = body.messageKey ? this.locale.t(body.messageKey) : this.locale.protocolError(body.code, body.message);
    return {...body, message};
  }

  private isTerminalWorkspaceError(code: string): boolean {
    return code === 'WORKSPACE_LEASE_LOST' || code === 'WORKSPACE_LEASE_HELD' || code === 'WORKSPACE_NOT_FOUND' || code === 'WORKSPACE_ENDED';
  }

  private deliverStreamMessage(message: StreamWireMessage): void {
    const stream = this.streams.get(message.streamId);
    if (!stream) {
      const backlog = this.streamBacklog.get(message.streamId) || [];
      backlog.push(message);
      this.streamBacklog.set(message.streamId, backlog.slice(-32));
      window.setTimeout(() => this.streamBacklog.delete(message.streamId), 10_000);
      return;
    }
    if (message.type === 'stream.chunk') stream.push(message.data);
    else if (message.type === 'stream.end') stream.finish(message.summary);
    else stream.fail(new NelviProtocolError(message.error));
  }

  private sendCancel(requestId: string, reason: string): void {
    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) return;
    const id = this.nextId('cancel');
    this.send({ protocol: NELVI_PROTOCOL, type: 'cancel', id, requestId, reason });
  }

  private cancelStream(streamId: string, reason = 'client cancelled stream'): Promise<boolean> {
    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) return Promise.resolve(false);
    const id = this.nextId('stream-cancel');
    return new Promise<boolean>(resolve => {
      const timer = window.setTimeout(() => {
        this.controlWaiters.delete(id);
        resolve(false);
      }, 5000);
      this.controlWaiters.set(id, { resolve, timer });
      this.send({ protocol: NELVI_PROTOCOL, type: 'stream.cancel', id, streamId, reason });
    });
  }

  /**
   * Ends the current socket: pending requests and streams fail with a
   * retryable error and, unless disconnect() was called, a reconnect is
   * scheduled. Close events of sockets that were already replaced or dropped
   * are ignored.
   */
  private handleClose(socket: WebSocket, code: number, wasClean: boolean): void {
    if (this.socket !== socket) return;
    nelviStartupDiagnostics.record('ws.closed',{code,reason:wasClean?'CLEAN':'UNCLEAN'});
    this.stopWatchdog();
    this.socket = null;
    this.connectPromise = null;
    this.welcome.set(null);
    this.rejectPending(new NelviProtocolError({ code: 'CONNECTION_LOST', message: this.locale.protocolError('CONNECTION_LOST'), category: 'transport', retryable: true }));
    this.failStreams(new NelviProtocolError({ code: 'STREAM_CONNECTION_LOST', message: this.locale.protocolError('STREAM_CONNECTION_LOST'), category: 'transport', retryable: true }));
    this.setConnectionState('disconnected');
    if (this.stopped) return;
    this.scheduleReconnect();
  }

  /**
   * Starts the liveness check for a welcomed socket. Every server message
   * counts as a sign of life; the Core sends at least one heartbeat per
   * interval. The check runs once per interval, so an idle Workspace wakes
   * up only as often as the heartbeat itself.
   */
  private startWatchdog(socket: WebSocket, heartbeat: NelviProtocolWelcome['heartbeat'] | undefined): void {
    this.stopWatchdog();
    const intervalMs = Math.max(1000, Number(heartbeat?.intervalMs) || 30_000);
    const timeoutMs = Math.max(intervalMs * 2, Number(heartbeat?.timeoutMs) || intervalMs * 3);
    this.lastMessageAt = Date.now();
    this.watchdogTimer = window.setInterval(() => {
      if (this.socket !== socket) { this.stopWatchdog(); return; }
      if (Date.now() - this.lastMessageAt > timeoutMs) this.dropSocket(socket, 4001, 'heartbeat timeout');
    }, intervalMs);
  }

  private stopWatchdog(): void {
    if (this.watchdogTimer !== null) window.clearInterval(this.watchdogTimer);
    this.watchdogTimer = null;
  }

  /** Runs the watchdog check now, e.g. when a sleeping tab becomes visible. */
  private checkLiveness(): void {
    const socket = this.socket;
    const timeoutMs = this.welcome()?.heartbeat?.timeoutMs || 90_000;
    if (socket && this.welcome() && Date.now() - this.lastMessageAt > timeoutMs) this.dropSocket(socket, 4001, 'heartbeat timeout');
  }

  /**
   * Gives up a socket that no longer delivers anything. close() on a dead TCP
   * connection may take minutes to fire its close event, so the socket is
   * detached and handled as closed right away; its late close event is
   * ignored by handleClose.
   */
  private dropSocket(socket: WebSocket, code: number, reason: string): void {
    nelviStartupDiagnostics.record('ws.dropped',{code,reason});
    try { socket.close(code, reason); } catch { /* ignore */ }
    this.handleClose(socket, code, false);
  }

  /** Reconnects without waiting for the backoff when the network is back. */
  private reconnectNow(): void {
    if (this.stopped || this.socket || this.connectPromise || this.reconnectTimer === null) return;
    window.clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
    void this.connect().catch(() => this.scheduleReconnect());
  }

  /**
   * Adopts the Core's cursor after a replay gap. A cursor from an earlier
   * event store would otherwise stay above every new event and each later
   * reconnect would ask for a replay that can never match.
   */
  private applyReplayInfo(welcome: NelviProtocolWelcome): void {
    if (!welcome.replay?.gap) return;
    const latest = Number(welcome.replay.latestCursor || 0);
    if (!Number.isSafeInteger(latest) || latest < 0) return;
    this.lastEventCursor = latest;
    sessionStorage.setItem(EVENT_CURSOR_KEY, String(latest));
  }

  /**
   * Exponential backoff from 500 ms up to 15 s with ±20 % jitter, so many
   * Workspaces do not reconnect to a restarted Core at the same moment.
   */
  private scheduleReconnect(): void {
    if (this.reconnectTimer !== null || this.stopped) return;
    const attempt = this.reconnectAttempt() + 1;
    this.reconnectAttempt.set(attempt);
    this.setConnectionState('reconnecting');
    const base = Math.min(15_000, 500 * 2 ** Math.min(attempt - 1, 5));
    const jitter = Math.round(base * (Math.random() * 0.4 - 0.2));
    const delay = Math.max(250, base + jitter);
    nelviStartupDiagnostics.record('ws.reconnect.scheduled',{attempt,delayMs:delay});
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      void this.connect().catch(() => this.scheduleReconnect());
    }, delay);
  }

  private rejectPending(error: Error): void {
    this.pending.forEach(pending => {
      window.clearTimeout(pending.timer);
      pending.abortCleanup?.();
      pending.reject(error);
    });
    this.pending.clear();
  }

  private failStreams(error: Error): void {
    this.streams.forEach(stream => stream.fail(error));
    this.streams.clear();
    this.streamBacklog.clear();
  }

  private emitLocalEvent(topic: string, data: unknown): void {
    const event = { protocol: NELVI_PROTOCOL, type: 'event', id: 'local', cursor: this.lastEventCursor, topic, data, time: new Date().toISOString() } as NelviRpcEvent;
    this.eventHandlers.get(topic)?.forEach(handler => this.safe(() => handler(data, event), `local event '${topic}'`));
  }

  private defaultContext() {
    return {
      locale: this.locale.resolved(),
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
    };
  }

  private send(value: unknown): void {
    if (this.socket?.readyState === WebSocket.OPEN) this.socket.send(JSON.stringify(value));
  }

  private nextId(prefix: string): string {
    this.sequence += 1;
    const random = globalThis.crypto?.randomUUID?.().replaceAll('-', '').slice(0, 16) || Math.random().toString(36).slice(2, 14);
    return `${prefix}-${Date.now().toString(36)}-${this.sequence.toString(36)}-${random}`;
  }

  private setConnectionState(state: NelviConnectionState): void {
    if (this.state() === state) return;
    this.state.set(state);
    nelviStartupDiagnostics.record('ws.state',{state});
    this.connectionHandlers.forEach(handler => this.safe(() => handler(state), 'connection handler'));
  }

  private safe(action: () => void, label: string): void {
    try { action(); } catch (error) { console.error(`Nelvi ${label} failed`, error); }
  }
}
