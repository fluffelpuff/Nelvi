import 'zone.js';
import { bootstrapApplication } from '@angular/platform-browser';
import { provideZoneChangeDetection } from '@angular/core';
import { ComposeAppComponent } from './app/compose-app.component';

bootstrapApplication(ComposeAppComponent, {
  providers: [provideZoneChangeDetection({ eventCoalescing: true })]
}).catch(error => console.error('Nelvi Compose startup failed', error));
