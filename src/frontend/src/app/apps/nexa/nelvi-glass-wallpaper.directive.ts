import { AfterViewInit, Directive, ElementRef, OnDestroy } from '@angular/core';
import { desktopGlassWallpaperGeometry } from './nelvi-glass-wallpaper-geometry';

/** Desktop-only, inset-glass wallpaper behind the sidebars of app windows.
 * The painting plane follows the existing desktop shell and ignores opaque window
 * body ancestors. Navigation remains in its pane above the plane.
 */
@Directive({selector:'[nelviDesktopGlassWallpaper]',standalone:true})
export class NelviDesktopGlassWallpaperDirective implements AfterViewInit, OnDestroy {
  private viewport:HTMLElement|null=null;
  private windowHost:HTMLElement|null=null;
  private resizeObserver?:ResizeObserver;
  private themeObserver?:MutationObserver;
  private windowObserver?:MutationObserver;
  private frame=0;
  private imageUrl='';
  private naturalSize?:{width:number;height:number};
  private stopped=false;
  private readonly update=()=>this.schedule();
  private readonly moving=(event:PointerEvent)=>{
    if(event.buttons && (this.windowHost?.contains(event.target as Node) || this.windowHost?.classList.contains('is-moving')))this.schedule();
  };

  constructor(private readonly element:ElementRef<HTMLElement>) {}

  ngAfterViewInit():void {
    const glass=this.element.nativeElement;
    this.viewport=glass.closest('.nelvi-shell');
    this.windowHost=glass.closest('nelvi-app-window');
    // No observers, image probes or global pointer listeners in Sidebar/Tab/
    // Single-App modes. Their panes never paint the Desktop wallpaper.
    if(!this.viewport||!this.windowHost||!glass.closest('.desktop'))return;
    this.resizeObserver=new ResizeObserver(this.update);
    this.resizeObserver.observe(glass);
    this.resizeObserver.observe(this.viewport);
    this.resizeObserver.observe(this.windowHost);
    this.themeObserver=new MutationObserver(this.update);
    this.themeObserver.observe(document.documentElement,{attributes:true,attributeFilter:['style','data-nelvi-theme','data-nelvi-wallpaper']});
    this.windowObserver=new MutationObserver(this.update);
    this.windowObserver.observe(this.windowHost,{attributes:true,attributeFilter:['style','class']});
    window.addEventListener('resize',this.update,{passive:true});
    window.addEventListener('scroll',this.update,true);
    window.addEventListener('pointermove',this.moving,{passive:true,capture:true});
    window.addEventListener('pointerup',this.update,{passive:true});
    this.windowHost.addEventListener('transitionrun',this.update);
    this.windowHost.addEventListener('transitionend',this.update);
    this.schedule();
  }

  private schedule():void {
    if(this.stopped||this.frame)return;
    this.frame=requestAnimationFrame(()=>{this.frame=0;this.sync();});
  }

  private sync():void {
    const glass=this.element.nativeElement;
    const desktop=this.viewport;
    if(!desktop||!glass.closest('.desktop'))return;
    const desktopStyle=getComputedStyle(desktop);
    const collection=document.documentElement.getAttribute('data-nelvi-wallpaper')?.startsWith('collection-')??false;
    const image=desktopStyle.backgroundImage;
    const url=this.firstUrl(image);
    if(url!==this.imageUrl){
      this.imageUrl=url;
      this.naturalSize=undefined;
      if(url&&!collection){
        const asset=new Image();
        asset.onload=()=>{
          if(this.stopped||this.imageUrl!==url)return;
          this.naturalSize={width:asset.naturalWidth,height:asset.naturalHeight};
          this.schedule();
        };
        asset.src=url;
      }
    }
    const desktopRect=desktop.getBoundingClientRect();
    const glassRect=glass.getBoundingClientRect();
    const artboardWidth=Number(desktopStyle.getPropertyValue('--nelvi-wallpaper-artboard-width'));
    // Bundled SVG artboard dimensions are known synchronously; do not create a
    // second image request or briefly deform glass before Image.onload.
    const imageSize=collection&&Number.isFinite(artboardWidth)&&artboardWidth>0
      ? {width:artboardWidth,height:2160} : this.naturalSize;
    const geometry=desktopGlassWallpaperGeometry(desktopRect,glassRect,imageSize,'cover');
    // Layer two is the full-desktop color fallback, never a restarted window
    // gradient. The selected vector artboard is shared with the shell.
    const size=collection?`${geometry.size}, ${desktopRect.width}px ${desktopRect.height}px`:geometry.size;
    const position=collection?`${geometry.position}, ${desktopRect.left-glassRect.left}px ${desktopRect.top-glassRect.top}px`:geometry.position;
    if(glass.style.backgroundSize!==size)glass.style.backgroundSize=size;
    if(glass.style.backgroundPosition!==position)glass.style.backgroundPosition=position;
  }

  private firstUrl(image:string):string {
    const match=image.match(/url\((?:["']?)(.*?)(?:["']?)\)/);
    return match?.[1]?.replace(/["']$/,'')||'';
  }

  ngOnDestroy():void {
    this.stopped=true;
    if(this.frame)cancelAnimationFrame(this.frame);
    this.resizeObserver?.disconnect();
    this.themeObserver?.disconnect();
    this.windowObserver?.disconnect();
    window.removeEventListener('resize',this.update);
    window.removeEventListener('scroll',this.update,true);
    window.removeEventListener('pointermove',this.moving,true);
    window.removeEventListener('pointerup',this.update);
    this.windowHost?.removeEventListener('transitionrun',this.update);
    this.windowHost?.removeEventListener('transitionend',this.update);
  }
}
