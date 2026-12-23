import { ChangeDetectionStrategy, Component, ElementRef, Input, QueryList, ViewChild, ViewChildren, signal } from '@angular/core';

export interface ComposeInteraction {
  kind: 'tabs' | 'accordion' | 'dialog';
  items: Array<{ label: string; text: string }>;
}

/** Text-only, client-local interaction. No HTML injection, network calls or Core bridge. */
@Component({
  selector: 'nelvi-compose-interactive',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (config; as interaction) {
      @switch (interaction.kind) {
        @case ('tabs') {
          <div class="interactive-tabs">
            <div class="tab-list" role="tablist" aria-label="Inhalte">
              @for (item of interaction.items; track $index; let index = $index) {
                <button #tabButton type="button" role="tab" [id]="controlId('tab', index)" [attr.aria-controls]="controlId('panel', index)"
                  [attr.aria-selected]="activeTab() === index" [tabIndex]="activeTab() === index ? 0 : -1"
                  (click)="activateTab(index)" (keydown)="onTabKeydown($event, index)">{{ item.label }}</button>
              }
            </div>
            @for (item of interaction.items; track $index; let index = $index) {
              @if (activeTab() === index) {
                <div class="tab-panel" role="tabpanel" [id]="controlId('panel', index)" [attr.aria-labelledby]="controlId('tab', index)" tabindex="0">{{ item.text }}</div>
              }
            }
          </div>
        }
        @case ('accordion') {
          <div class="interactive-accordion">
            @for (item of interaction.items; track $index; let index = $index) {
              <section class="accordion-entry">
                <h3><button type="button" [id]="controlId('heading', index)" [attr.aria-controls]="controlId('answer', index)" [attr.aria-expanded]="expanded() === index" (click)="toggle(index)">
                  <span>{{ item.label }}</span><span class="chevron" aria-hidden="true">{{ expanded() === index ? '−' : '+' }}</span>
                </button></h3>
                @if (expanded() === index) { <div class="accordion-answer" [id]="controlId('answer', index)" role="region" [attr.aria-labelledby]="controlId('heading', index)">{{ item.text }}</div> }
              </section>
            }
          </div>
        }
        @case ('dialog') {
          <div class="interactive-dialog">
            <button class="dialog-trigger" type="button" (click)="openDialog()">{{ interaction.items[0].label }}</button>
            <dialog #modal (close)="onDialogClose()" (cancel)="onDialogClose()" [attr.aria-labelledby]="controlId('dialog-title', 0)">
              <div class="dialog-content">
                <div class="dialog-top"><h2 [id]="controlId('dialog-title', 0)">{{ interaction.items[0].label }}</h2><button class="dialog-close" type="button" (click)="closeDialog()" aria-label="Dialog schließen">×</button></div>
                <p>{{ interaction.items[0].text }}</p>
                <div class="dialog-actions"><button type="button" (click)="closeDialog()">Schließen</button></div>
              </div>
            </dialog>
          </div>
        }
      }
    }
  `,
  styles: [`
    :host{display:block;margin:24px 0;color:var(--compose-text,#1d2639)}
    button{font:inherit;cursor:pointer;touch-action:manipulation}
    button:focus-visible,[tabindex="0"]:focus-visible{outline:3px solid var(--compose-accent,#2459b5);outline-offset:3px}
    .tab-list{display:flex;align-items:stretch;flex-wrap:wrap;gap:4px;border-bottom:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 18%,transparent)}
    .tab-list button{border:0;border-bottom:3px solid transparent;background:transparent;color:inherit;padding:12px 17px;font-weight:600;opacity:.72;border-radius:8px 8px 0 0}
    .tab-list button[aria-selected="true"]{color:var(--compose-accent,#2459b5);opacity:1;border-bottom-color:currentColor;background:color-mix(in srgb,var(--compose-accent,#2459b5) 7%,transparent)}
    .tab-panel{padding:22px 16px;white-space:pre-wrap;overflow-wrap:anywhere;line-height:1.7;min-height:72px}
    .interactive-accordion{border:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 16%,transparent);border-radius:12px;overflow:hidden;background:var(--compose-surface,#fff)}
    .accordion-entry+.accordion-entry{border-top:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 14%,transparent)}
    .accordion-entry h3{margin:0;font-size:16px;letter-spacing:normal}
    .accordion-entry h3 button{display:flex;align-items:center;justify-content:space-between;gap:16px;text-align:left;width:100%;padding:17px 20px;background:transparent;color:inherit;border:0;font-weight:650}
    .accordion-entry h3 button:hover{background:color-mix(in srgb,var(--compose-accent,#2459b5) 6%,transparent)}
    .chevron{font-size:23px;line-height:1;color:var(--compose-accent,#2459b5)}
    .accordion-answer{padding:0 20px 20px;white-space:pre-wrap;overflow-wrap:anywhere;line-height:1.7}
    .dialog-trigger{border:0;border-radius:11px;padding:12px 22px;color:white;background:var(--compose-accent,#2459b5);font-weight:650;max-width:100%}
    dialog{color:var(--compose-text,#1d2639);background:var(--compose-surface,#fff);border:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 15%,transparent);border-radius:18px;padding:0;width:min(92vw,560px);max-height:min(85vh,780px);box-shadow:0 24px 80px #0004}
    dialog::backdrop{background:rgba(13,23,43,.58)}
    .dialog-content{padding:clamp(20px,4vw,32px);overflow:auto;max-height:80vh}
    .dialog-top{display:flex;gap:18px;align-items:flex-start;justify-content:space-between}
    .dialog-top h2{font-size:24px;line-height:1.3;letter-spacing:-.02em;margin:0}
    .dialog-close{border:0;border-radius:8px;background:transparent;color:inherit;font-size:28px;line-height:1;padding:2px 9px}
    .dialog-content p{line-height:1.7;white-space:pre-wrap;overflow-wrap:anywhere}
    .dialog-actions{display:flex;justify-content:flex-end;margin-top:26px}
    .dialog-actions button{border:1px solid color-mix(in srgb,var(--compose-text,#1d2639) 19%,transparent);border-radius:9px;padding:9px 17px;background:transparent;color:inherit}
    @media(prefers-reduced-motion:reduce){*{scroll-behavior:auto}}
  `]
})
export class ComposeInteractiveComponent {
  @Input({required:true}) config!: ComposeInteraction;
  @Input({required:true}) slot = '';
  @ViewChild('modal') modal?: ElementRef<HTMLDialogElement>;
  @ViewChildren('tabButton') tabs?: QueryList<ElementRef<HTMLButtonElement>>;
  readonly activeTab = signal(0);
  readonly expanded = signal<number|null>(null);
  // Slot is a publication tree location, not executable input.
  controlId(part:string,index:number):string { return `compose-${this.slot.replace(/[^a-z0-9]/gi,'-')}-${part}-${index}`; }
  activateTab(index:number):void { if(index >= 0 && index < this.config.items.length) this.activeTab.set(index); }
  onTabKeydown(event:KeyboardEvent,index:number):void {
    const length=this.config.items.length;
    const next = event.key === 'ArrowRight' ? (index+1)%length : event.key === 'ArrowLeft' ? (index+length-1)%length : event.key === 'Home' ? 0 : event.key === 'End' ? length-1 : -1;
    if(next<0)return;
    event.preventDefault();this.activateTab(next);this.tabs?.get(next)?.nativeElement.focus();
  }
  toggle(index:number):void { this.expanded.update(current=>current===index?null:index); }
  openDialog():void { const dialog=this.modal?.nativeElement;if(dialog && !dialog.open)dialog.showModal(); }
  closeDialog():void { this.modal?.nativeElement.close(); }
  onDialogClose():void { /* Native dialog restores keyboard focus and traps focus while open. */ }
}
