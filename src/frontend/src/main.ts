import 'zone.js';
import { bootstrapApplication } from '@angular/platform-browser';
import { appConfig } from './app/app.config';
import { AppComponent } from './app/app.component';
import { NELVI_BUILD_MARKER, NELVI_UI_VERSION } from './app/nelvi-version';
import { nelviStartupDiagnostics } from './app/core/nelvi-startup-diagnostics';

const nelviGlobal = globalThis as typeof globalThis & {
  __NELVI_BUILD__?: string;
  __NELVI_VERSION__?: string;
};
nelviGlobal.__NELVI_BUILD__ = NELVI_BUILD_MARKER;
nelviGlobal.__NELVI_VERSION__ = NELVI_UI_VERSION;
nelviStartupDiagnostics.start();

// Workspace starts only its own shell. Compose renders apps through the shared
// native Angular host, never through a second bootstrapped page.
bootstrapApplication(AppComponent, appConfig).catch(error => {
  nelviStartupDiagnostics.record('bootstrap.failed',{code:'BOOTSTRAP_FAILED'});
  console.error('Nelvi bootstrap failed', error);
});
