import { ApplicationConfig, isDevMode, provideZoneChangeDetection } from '@angular/core';
import { provideServiceWorker } from '@angular/service-worker';

const pwaEnabled = typeof window !== 'undefined' && window.isSecureContext && 'serviceWorker' in navigator && !isDevMode() && !window.__NELVI_DESKTOP_BRIDGE__;

export const appConfig: ApplicationConfig = {
  providers: [
    provideZoneChangeDetection({ eventCoalescing: true }),
    provideServiceWorker('ngsw-worker.js', {
      enabled: pwaEnabled,
      registrationStrategy: 'registerImmediately'
    })
  ]
};
