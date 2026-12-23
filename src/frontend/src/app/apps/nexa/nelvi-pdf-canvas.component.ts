import { CommonModule } from '@angular/common';
import { AfterViewInit, ChangeDetectorRef, Component, ElementRef, Input, OnChanges, OnDestroy, QueryList, SimpleChanges, ViewChildren, ChangeDetectionStrategy } from '@angular/core';

/** PDF documents are rendered into local canvases, with no iframe or remote script. */
@Component({
  selector: 'nelvi-pdf-canvas',
  standalone: true,
  imports: [CommonModule],
  template: `<div class="nelvi-pdf-canvas">
    @if (error) { <div class="nelvi-pdf-state" role="alert">{{error}}</div> }
    @else if (loading) { <div class="nelvi-pdf-state" role="status">PDF wird geladen …</div> }
    @if (totalPages > renderedLimit) { <div class="nelvi-pdf-state">Aus Leistungsgründen werden die ersten {{renderedLimit}} von {{totalPages}} Seiten dargestellt.</div> }
    @for (page of pages; track page) {
      <section class="nelvi-pdf-page" [attr.aria-label]="'Seite ' + page">
        <canvas #pdfCanvas [attr.aria-label]="'PDF-Seite ' + page" role="img"></canvas>
      </section>
    }
  </div>`,
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrls: ['./nelvi-pdf-canvas.component.scss']
})
export class NelviPdfCanvasComponent implements OnChanges, AfterViewInit, OnDestroy {
  @Input() data: Uint8Array | null = null;
  @Input() zoom = 1;
  @ViewChildren('pdfCanvas') canvases!: QueryList<ElementRef<HTMLCanvasElement>>;
  pages: number[] = [];
  totalPages = 0;
  readonly renderedLimit = 60;
  loading = false;
  error = '';
  private epoch = 0;
  private pdf: any = null;
  private tasks: any[] = [];
  private ready = false;
  private destroyed = false;

  constructor(private readonly cdr: ChangeDetectorRef) {}
  ngAfterViewInit(): void { this.ready = true; if (this.data) void this.load(); }
  ngOnChanges(changes: SimpleChanges): void {
    if (!this.ready) return;
    if (changes['data']) void this.load();
    else if (changes['zoom']) void this.rerender();
  }
  ngOnDestroy(): void { this.destroyed = true; this.epoch++; this.stop(); }
  private stop(): void {
    for (const task of this.tasks) { try { task.cancel(); } catch {} }
    this.tasks = [];
    if (this.pdf) { const old = this.pdf; this.pdf = null; void old.destroy(); }
  }
  private async load(): Promise<void> {
    const token = ++this.epoch;
    this.stop(); this.pages = []; this.totalPages = 0; this.error = '';
    this.loading = !!this.data;
    this.cdr.markForCheck();
    if (!this.data) return;
    try {
      // Lazy import ensures PDF.js does not enlarge the initial Workspace bundle.
      const pdfjs = await import('pdfjs-dist');
      // The Angular Service Worker can serve an already-cached .mjs with
      // application/octet-stream. Native module workers require a JavaScript
      // MIME type. Bypass only the PWA interceptor for this same-origin worker;
      // the network endpoint serves text/javascript (confirmed in Workspace).
      const workerUrl = new URL('assets/pdfjs/pdf.worker.min.mjs', document.baseURI);
      workerUrl.searchParams.set('ngsw-bypass', '1');
      pdfjs.GlobalWorkerOptions.workerSrc = workerUrl.toString();
      // Work exclusively on bytes already obtained through the authenticated Core
      // download. No second HTTP request, blob fetch or CSP exception is required.
      const data = new Uint8Array(this.data);
      if (token !== this.epoch || this.destroyed) return;
      // No eval, iframe, external document script, or unrestricted link navigation.
      const task = pdfjs.getDocument({ data, isEvalSupported: false, enableXfa: false, useSystemFonts: true });
      const pdf = await task.promise;
      if (token !== this.epoch || this.destroyed) { await pdf.destroy(); return; }
      this.pdf = pdf;
      this.totalPages = pdf.numPages;
      this.pages = Array.from({length: Math.min(pdf.numPages, this.renderedLimit)}, (_, i) => i + 1);
      this.loading = false;
      this.cdr.detectChanges();
      await this.renderPages(token);
    } catch (err) {
      if (token !== this.epoch || this.destroyed) return;
      this.error = err instanceof Error ? err.message : String(err);
      this.loading = false; this.cdr.markForCheck();
    }
  }
  private async rerender(): Promise<void> {
    const token = ++this.epoch;
    const active = [...this.tasks];
    for (const task of active) { try { task.cancel(); } catch {} }
    await Promise.allSettled(active.map(task => task.promise));
    if (token !== this.epoch || this.destroyed) return;
    await this.renderPages(token);
  }
  private async renderPages(token: number): Promise<void> {
    if (!this.pdf || !this.canvases) return;
    const pdf = this.pdf;
    for (let index = 0; index < this.pages.length; index++) {
      if (token !== this.epoch || this.destroyed) return;
      const canvas = this.canvases.get(index)?.nativeElement;
      if (!canvas) return;
      try {
        const page = await pdf.getPage(index + 1);
        if (token !== this.epoch || this.destroyed) return;
        const viewport = page.getViewport({ scale: Math.max(.4, Math.min(3, Number(this.zoom) || 1)) * 1.3 });
        // Limit individual page dimensions to protect browser memory on crafted PDFs.
        const ratio = Math.min(1, 4096 / Math.max(viewport.width, viewport.height));
        const finalViewport = ratio === 1 ? viewport : page.getViewport({scale: viewport.scale * ratio});
        canvas.width = Math.ceil(finalViewport.width);
        canvas.height = Math.ceil(finalViewport.height);
        const context = canvas.getContext('2d');
        if (!context) throw new Error('Canvas ist nicht verfügbar.');
        const render = page.render({canvasContext: context, viewport: finalViewport, canvas});
        this.tasks.push(render);
        await render.promise;
        this.tasks = this.tasks.filter(task => task !== render);
        page.cleanup();
      } catch (err) {
        if (token !== this.epoch || this.destroyed) return;
        this.error = err instanceof Error ? err.message : String(err);
        this.cdr.markForCheck();
        return;
      }
    }
  }
}
