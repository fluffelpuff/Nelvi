import { ChangeDetectionStrategy, Component, OnInit, computed, signal } from '@angular/core';
import { ComposePageComponent } from './compose-page.component';
import type { ComposePageContext } from './compose-page-tags';
import { composeProgram } from './compose-program';

/** Entry of a public website: header, navigation and footer around the program of the page.
 * It reads only what the Core published. There is no Workspace client, administration
 * endpoint or Nelvi session here.
 */
interface PublicTheme { background:string; surface:string; text:string; accent:string; font:string; spacing:string; tokens?:unknown; }
interface PublicChrome { brand:string; footer:string; navigationMode:string; links:Array<{path:string; title:string}>; }
interface PublicPage {
  chrome?: PublicChrome;
  theme?: PublicTheme;
  siteName: string;
  path: string;
  title: string;
  seo?: { title?:string; description?:string; noIndex?:boolean };
  navigation: Array<{ path: string; title: string }>;
  program: string;
}
/** How often and how long to wait for a page the Core is still compiling. */
const PREPARING_ATTEMPTS = 15, PREPARING_WAIT_MS = 2000;

@Component({
  selector: 'nelvi-compose-root',
  standalone: true,
  imports: [ComposePageComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (page(); as site) {
      <div class="page-frame" [style.--compose-background]="themeColor(site.theme?.background,'#fafbfe')" [style.--compose-surface]="themeColor(site.theme?.surface,'#ffffff')" [style.--compose-text]="themeColor(site.theme?.text,'#1d2639')" [style.--compose-accent]="themeColor(site.theme?.accent,'#2459b5')" [style.--compose-font]="themeFont(site.theme?.font)" [style.--compose-spacing]="themeSpacing(site.theme?.spacing)">
        <header class="site-header">
          <a class="site-mark" href="/" [attr.aria-label]="site.siteName + ' – Startseite'">{{ site.chrome?.brand || site.siteName }}</a>
          @if (site.navigation.length > 1 || (site.chrome?.navigationMode === 'custom' && site.navigation.length === 1)) {
            <nav aria-label="Hauptnavigation" class="site-nav">
              @for (nav of site.navigation; track nav.path) {
                <a [href]="nav.path" [attr.aria-current]="nav.path === site.path ? 'page' : null">{{ nav.title }}</a>
              }
            </nav>
          }
        </header>
        <main id="content" class="main-content">
          @if (program(); as bytes) { <nelvi-compose-page [program]="bytes" [page]="context()" (failed)="fail()" /> }
        </main>
        <footer class="site-footer"><span>{{ site.chrome?.brand || site.siteName }}</span>@if (site.chrome?.footer) {<span>{{ site.chrome?.footer }}</span>}</footer>
      </div>
    } @else if (loading()) {
      <main class="state" role="status" aria-live="polite"><div class="pulse" aria-hidden="true"></div>Website wird geladen …</main>
    } @else {
      <main class="state" role="alert"><h1>Seite nicht verfügbar</h1><p>Diese Seite wurde nicht veröffentlicht oder existiert nicht.</p></main>
    }
  `,
  styles: [`
    :host { display:block; min-height:100vh; background:#fafbfe; color:#1d2639; font:16px/1.65 system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif; }
    .page-frame { min-height:100vh; display:flex; flex-direction:column; background:var(--compose-background,#fafbfe); color:var(--compose-text,#1d2639);font-family:var(--compose-font,system-ui,sans-serif); }
    .site-header { min-height:86px; padding:18px clamp(22px,6vw,88px); display:flex; gap:24px; justify-content:space-between; align-items:center; border-bottom:1px solid #e5e9f0; background:var(--compose-surface,#fff); }
    .site-mark { font-size:20px; font-weight:760; letter-spacing:-.035em; color:var(--compose-text,#182643); text-decoration:none; overflow-wrap:anywhere; }
    .site-nav { display:flex; align-items:center; flex-wrap:wrap; gap:10px 26px; }
    .site-nav a { color:var(--compose-text,#4e617e); text-decoration:none; padding:6px 0; font-size:14px; }
    .site-nav a:hover,.site-nav a[aria-current=page] { color:var(--compose-accent,#2058b6); }
    .site-nav a[aria-current=page] { border-bottom:2px solid currentColor; }
    .main-content { flex:1; width:100%; max-width:1440px; padding:var(--compose-spacing,24px) 24px 96px; margin:0 auto; min-width:0; }
    a:focus-visible { outline:3px solid #568bdb; outline-offset:4px; }
    /* An app that fills the whole page. */
    .main-content:has(nelvi-compose-app-mount.full-page) { max-width:none; padding:0; margin:0; display:flex; flex-direction:column; }
    .site-footer { display:flex; justify-content:space-between; flex-wrap:wrap; gap:10px; padding:24px clamp(22px,6vw,88px); border-top:1px solid #e5e9f0; color:#738198; font-size:12px; }
    .state { display:flex; flex-direction:column; align-items:center; justify-content:center; min-height:100vh; text-align:center; padding:32px; color:#526077; }
    .state h1 { font-size:clamp(30px,4vw,44px); }
    .pulse { width:30px; height:30px; border:3px solid #dbe3f3; border-top-color:#356cd2; border-radius:50%; animation:spin .8s linear infinite; }
    @keyframes spin { to { transform:rotate(360deg); } }
    @media(max-width:650px) { .site-header { align-items:flex-start; flex-direction:column; gap:10px; } .site-nav { gap:8px 18px; } .main-content { padding-top:52px; } }
    @media(prefers-reduced-motion:reduce) { .pulse { animation:none; } }
  `]
})
export class ComposeAppComponent implements OnInit {
  themeColor(value:string|undefined,fallback:string):string {return typeof value==='string'&&/^#[0-9a-fA-F]{6}$/.test(value)?value:fallback;}
  themeFont(value:string|undefined):string {return value==='serif'?'Georgia,"Times New Roman",serif':value==='mono'?'ui-monospace,Menlo,Consolas,monospace':'system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif';}
  themeSpacing(value:string|undefined):string {return value==='compact'?'16px':value==='relaxed'?'36px':'24px';}

  private setMeta(name:string, value:string): void {
    let el = document.head.querySelector(`meta[name="${name}"]`) as HTMLMetaElement | null;
    if (!el) {el=document.createElement('meta');el.name=name;document.head.appendChild(el);}
    el.content=value;
  }
  readonly page = signal<PublicPage | null>(null);
  readonly program = signal<Uint8Array | null>(null);
  readonly loading = signal(true);
  readonly context = computed<ComposePageContext>(() => {
    const page = this.page();
    return { path: page?.path ?? '/', navigation: page?.navigation ?? [], tokens: page?.theme?.tokens };
  });

  async ngOnInit(): Promise<void> {
    try {
      // The route is always checked server-side against a published snapshot.
      const route = window.location.pathname;
      const response = await this.load(route);
      if (!response.ok) throw new Error('Page unavailable');
      const data: PublicPage = await response.json();
      const program = composeProgram(data?.program);
      if (!program || data.path !== route || !Array.isArray(data.navigation)) throw new Error('Invalid public page');
      this.program.set(program);
      this.page.set(data);
      document.title = (data.seo?.title || data.title) + ' · ' + data.siteName;
      this.setMeta('description', data.seo?.description || '');
      this.setMeta('robots', data.seo?.noIndex ? 'noindex, nofollow' : 'index, follow');
    } catch {
      this.fail();
    } finally {
      this.loading.set(false);
    }
  }

  /** Right after an update the Core compiles the pages again; until then it asks to come back. */
  private async load(route: string): Promise<Response> {
    for (let attempt = 1; ; attempt++) {
      const response = await fetch('/_nelvi/compose/page.json?path=' + encodeURIComponent(route), {
        credentials: 'omit', cache: 'no-store', redirect: 'error', headers: { Accept: 'application/json' }
      });
      if (response.status !== 503 || attempt === PREPARING_ATTEMPTS) return response;
      await new Promise(resolve => setTimeout(resolve, PREPARING_WAIT_MS));
    }
  }

  protected fail(): void {
    this.page.set(null);
    this.program.set(null);
    document.title = 'Seite nicht verfügbar';
    this.setMeta('description', '');
    this.setMeta('robots', 'noindex, nofollow');
  }
}
