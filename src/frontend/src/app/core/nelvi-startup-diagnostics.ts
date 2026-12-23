/**
 * Opt-in, tab-scoped startup diagnostics. Does not change the service worker,
 * workspace lease, network routing or security policy. Only enum-like fields
 * are retained: never URLs/query strings, user IDs, session IDs or tokens.
 */
const ENABLED_KEY = 'nelvi.diagnostics.enabled';
const ENTRIES_KEY = 'nelvi.diagnostics.events';
const RUN_KEY = 'nelvi.diagnostics.run';
const MAX_EVENTS = 120;
const MAX_VALUE_LENGTH = 64;
const FIELDS = new Set(['state','status','code','attempt','delayMs','generation','attached','resumeAttempted','hasLease','reconnect','fatal','controlled','workerStarted','navigationType','durationMs','transferSize','workerState','workerFetchFailures','source','online','errorCount','visibility','httpStatus','reason','resource']);

export interface NelviDiagnosticEntry {
  at: string;
  run: number;
  event: string;
  data: Record<string,string|number|boolean>;
}

function store(): Storage | null {
  try { return typeof sessionStorage === 'undefined' ? null : sessionStorage; } catch { return null; }
}

/** Reject any dynamic identifiers, secrets or arbitrary strings at one shared boundary. */
export function safeDiagnosticFields(raw: Record<string,unknown>): Record<string,string|number|boolean> {
  const output: Record<string,string|number|boolean> = {};
  for (const [key,value] of Object.entries(raw)) {
    if (!FIELDS.has(key)) continue;
    if (typeof value === 'boolean') output[key] = value;
    else if (typeof value === 'number' && Number.isFinite(value)) output[key] = Math.max(0,Math.min(1e10,Math.round(value)));
    else if (typeof value === 'string' && /^[A-Za-z0-9_.:-]{1,64}$/.test(value)) {
      // Server error codes are symbolic; never accept arbitrary opaque strings.
      if (key === 'code' && !/^(?:[A-Z][A-Z0-9_]{1,63}|default-src|script-src|form-action|style-src|frame-src|connect-src|img-src|worker-src|font-src|object-src|base-uri|unknown|none)$/.test(value)) continue;
      output[key] = value.slice(0,MAX_VALUE_LENGTH);
    }
  }
  return output;
}

/** Path-only categorization: never store URL, query string or file identifier. */
export function diagnosticResourceCategory(uri: string, origin: string): string {
  try {
    const parsed = new URL(uri,origin);
    if (parsed.origin !== origin) return 'external';
    if (parsed.pathname === '/') return 'document';
    if (parsed.pathname === '/ngsw/state') return 'sw-state';
    if (parsed.pathname === '/ngsw.json') return 'sw-manifest';
    if (parsed.pathname === '/nelvi-frontend-version.json') return 'frontend-version';
    if (parsed.pathname === '/ws') return 'websocket';
    if (parsed.pathname.endsWith('.js')) return 'script';
    if (parsed.pathname.endsWith('.css')) return 'stylesheet';
    return 'other';
  } catch { return 'unknown'; }
}

export class NelviStartupDiagnostics {
  readonly enabled: boolean;
  private run = 0;
  constructor() {
    const s = store();
    let requested: string | null = null;
    try { if (typeof location !== 'undefined') requested = new URL(location.href).searchParams.get('nelvi-diag'); } catch { /* do not affect startup */ }
    if (requested === '1') { try { s?.setItem(ENABLED_KEY,'1'); } catch {} }
    if (requested === '0') { try { s?.removeItem(ENABLED_KEY); } catch {} }
    let enabledBefore = false;
    try { enabledBefore = s?.getItem(ENABLED_KEY) === '1'; } catch { /* blocked storage */ }
    this.enabled = requested === '1' || (requested !== '0' && enabledBefore);
    if (this.enabled && s) {
      try { this.run = Math.min(1e9,(Number(s.getItem(RUN_KEY))||0)+1); s.setItem(RUN_KEY,String(this.run)); } catch {}
    }
  }
  record(event: string, raw: Record<string,unknown> = {}): void {
    if (!this.enabled || !/^[a-z][a-z0-9.:-]{1,60}$/.test(event)) return;
    const s=store(); if (!s) return;
    try {
      const old = JSON.parse(s.getItem(ENTRIES_KEY) || '[]') as unknown;
      const entries: NelviDiagnosticEntry[] = Array.isArray(old) ? old.slice(-(MAX_EVENTS-1)) : [];
      entries.push({at:new Date().toISOString(),run:this.run,event,data:safeDiagnosticFields(raw)});
      s.setItem(ENTRIES_KEY,JSON.stringify(entries));
    } catch { /* diagnostics must never break the Workspace */ }
  }
  /** Captures only browser-provided metadata; never request/response bodies. */
  start(): void {
    if (!this.enabled || typeof window === 'undefined') return;
    const controlled=Boolean(navigator.serviceWorker?.controller);
    this.record('page.start',{controlled,online:navigator.onLine,visibility:document.visibilityState});
    const navigation=performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming|undefined;
    if (navigation) this.record('navigation.timing',{
      navigationType:navigation.type,
      httpStatus:navigation.responseStatus || 0,
      workerStarted:navigation.workerStart > 0,
      durationMs:navigation.duration,
      transferSize:navigation.transferSize
    });
    window.addEventListener('securitypolicyviolation', e => this.record('csp.violation', {
      // Include only the directive, never an offending URL or sample.
      code: e.effectiveDirective || e.violatedDirective || 'unknown',
      source: e.disposition
    }));
    window.addEventListener('online',()=>this.record('network.online',{online:true}));
    window.addEventListener('offline',()=>this.record('network.offline',{online:false}));
    window.addEventListener('pagehide',()=>this.record('page.hide',{}));
    navigator.serviceWorker?.addEventListener('controllerchange',()=>{
      this.record('sw.controllerchange',{controlled:Boolean(navigator.serviceWorker.controller)});
      void this.serviceWorkerSummary();
    });
    if (typeof PerformanceObserver !== 'undefined') {
      try {
        new PerformanceObserver(list => {
          for (const entry of list.getEntries()) {
            const resource=entry as PerformanceResourceTiming;
            // HTTP errors only. Never record the request URL or query string.
            if (resource.responseStatus >= 400) this.record('resource.http.failed',{httpStatus:resource.responseStatus,source:'browser',resource:diagnosticResourceCategory(resource.name,window.location.origin)});
          }
        }).observe({type:'resource',buffered:true});
      } catch { /* monitoring is best-effort */ }
    }
    void this.serviceWorkerSummary();
  }
  async serviceWorkerSummary(): Promise<void> {
    if (!this.enabled || !navigator.serviceWorker?.controller) return;
    try {
      // Angular's own debug endpoint: summarize only status and failure count.
      const response=await fetch('/ngsw/state',{cache:'no-store'});
      if (!response.ok) {this.record('sw.state.http',{status:response.status});return;}
      const content=(await response.text()).slice(0,64000);
      const state=content.match(/^Driver state:\s*([A-Z_]+)/m)?.[1] || 'unknown';
      const errors=(content.match(/TypeError\(Failed to fetch/g)||[]).length;
      this.record('sw.state',{workerState:state,workerFetchFailures:errors});
    } catch {this.record('sw.state.error',{code:'FETCH_FAILED'});}
  }
}

export const nelviStartupDiagnostics = new NelviStartupDiagnostics();
