import { Injectable } from '@angular/core';
import { NexaService } from '@nexa/angular';
import type { NexaInstance } from '@nexa/web';

/** Features a program never gets: no file system, no network (Native Egress stays the only way out), no native modules. Loops are allowed; the VM's instruction fuel bounds every task. */
export const NELVI_NEXA_DISABLED_FEATURES: readonly string[] = ['fs', 'network', 'nsi'];
/** The execution profile of a program with a user interface (`.ui`). */
export const NELVI_NEXA_PROFILE_UI = 0x53;

/**
 * Late deliveries the runtime rejects by design while the program keeps running: an event of a view that has just
 * been replaced, and a host call of a component that has left the page.
 */
const STALE_GENERATION = 'stale event generation';
const LATE_DELIVERIES = new Set([STALE_GENERATION, 'stale or foreign event route', 'stale or foreign request', 'VM request ended']);

/** Whether an error only says that an event or answer came after the view had changed. */
export const isLateNexaDelivery = (error: unknown): boolean => LATE_DELIVERIES.has(error instanceof Error ? error.message : String(error));

/**
 * Keeps what the user does while the program is still drawing. The runtime rejects an event that was sent before
 * the last change of the view; without this, fast typing would lose characters. Events go in one by one and in
 * order, and such an event is sent again for the current view. If its listener is gone, the route is stale and
 * the event is dropped.
 */
@Injectable()
export class NelviNexaService extends NexaService {
  override async create(...args: Parameters<NexaService['create']>): Promise<NexaInstance> {
    const instance = await super.create(...args);
    const enqueue = instance.enqueueRoute.bind(instance);
    const deliver = async (route: Parameters<typeof enqueue>[0], values: Parameters<typeof enqueue>[1]): ReturnType<typeof enqueue> => {
      for (;;) {
        try { return await enqueue(route, values); }
        catch (error) { if (instance.closed || !(error instanceof Error) || error.message !== STALE_GENERATION) throw error; }
      }
    };
    let last: Promise<unknown> = Promise.resolve();
    instance.enqueueRoute = (route, values) => {
      const next = last.then(() => deliver(route, values));
      last = next.catch(() => undefined);
      return next;
    };
    return instance;
  }
}
