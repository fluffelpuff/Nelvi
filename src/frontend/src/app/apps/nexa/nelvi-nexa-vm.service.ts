import { Injectable } from '@angular/core';
import { NexaRuntime } from '@nexa/web';

/** Where the build puts the `nexavm.wasm` of the pinned `@nexa/web` package (angular.json assets). */
const NEXA_VM_ASSET = 'nexa/nexavm.wasm';

/**
 * Loads and prepares the Nexa VM once per Workspace, right after login.
 *
 * The VM is a finished program from the Nexa release; nothing is built here.
 * Every application window runs its own Nexa runtime and worker (isolation),
 * but all of them share one loaded WebAssembly.Module: it is immutable and
 * only instantiated inside each window's worker. Without this service every
 * window start decoded the 7 MB VM embedded in `@nexa/web` from base64.
 *
 * The VM comes from the Workspace's own origin as a static asset and is
 * prepared while it downloads; the service worker keeps the file after the
 * first load. If the asset cannot be loaded, the windows fall back to the VM
 * embedded in `@nexa/web`; apps still start, only slower.
 */
@Injectable({ providedIn: 'root' })
export class NelviNexaVmService {
  /** The prepared VM once preload has finished; read synchronously by each window's Nexa config. */
  prepared: WebAssembly.Module | undefined;
  private loading: Promise<WebAssembly.Module | undefined> | undefined;

  /** Starts loading once; later calls return the same promise. Never rejects. */
  preload(): Promise<WebAssembly.Module | undefined> {
    if (this.prepared) return Promise.resolve(this.prepared);
    return this.loading ??= this.loadOnce();
  }

  private async loadOnce(): Promise<WebAssembly.Module | undefined> {
    const started = performance.now();
    try {
      const module = await this.load(new URL(NEXA_VM_ASSET, document.baseURI));
      // Checks the module's ABI against this @nexa/web and prepares the
      // embedded worker scripts once, so the first window does not pay for it.
      const probe = new NexaRuntime();
      try { await probe.initialize(module); } finally { probe.close(); }
      this.prepared = module;
      console.info(`Nelvi: Nexa VM ready in ${Math.round(performance.now() - started)} ms`);
      return module;
    } catch (error) {
      // A later preload (next login, next window) tries again.
      this.loading = undefined;
      console.warn('Nelvi: Nexa VM preload failed; windows use the embedded VM', error);
      return undefined;
    }
  }

  /**
   * Loads the VM file into a WebAssembly.Module. The browser API for this is
   * named compileStreaming/compile; it only loads and checks the finished VM.
   */
  private async load(url: URL): Promise<WebAssembly.Module> {
    try {
      return await WebAssembly.compileStreaming(fetch(url));
    } catch {
      // The streaming variant needs Content-Type application/wasm; a server
      // or desktop protocol that sends another type still gets the VM.
      const response = await fetch(url);
      if (!response.ok) throw new Error(`Nexa VM download failed (${response.status})`);
      return WebAssembly.compile(await response.arrayBuffer());
    }
  }
}
