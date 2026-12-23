import { Injectable, signal } from '@angular/core';

@Injectable({ providedIn: 'root' })
export class NelviShellStateService {
  readonly startMenuOpen = signal(false);

  toggleStartMenu(): void { this.startMenuOpen.update(value => !value); }
  closeStartMenu(): void { this.startMenuOpen.set(false); }
}
