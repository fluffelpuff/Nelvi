import { Injectable, signal } from '@angular/core';
import { NelviExternalWallpaper, NelviTheme, NelviWallpaperSource } from './nelvi.models';
import { NELVI_DEFAULT_WALLPAPER, nelviWallpaper, nelviWallpaperImage, NelviWallpaperVariant } from './nelvi-wallpapers';

const DEFAULT_BACKGROUND_COLOR = '#3157c8';
const DEFAULT_USER_ACCENT_COLOR = '#645ec1';
const DEFAULT_WALLPAPER_ACCENT_COLOR = '#7568f8';
const DEFAULT_WALLPAPER_ANGLE = 135;
const HEX_COLOR = /^#[0-9a-f]{6}$/i;

@Injectable({ providedIn: 'root' })
export class NelviThemeService {
  readonly preference=signal<NelviTheme>('system'); readonly resolved=signal<'light'|'dark'>('light');
  readonly backgroundColor = signal(DEFAULT_BACKGROUND_COLOR); readonly accentColor=signal(DEFAULT_USER_ACCENT_COLOR); readonly wallpaperAccentColor=signal(DEFAULT_WALLPAPER_ACCENT_COLOR); readonly wallpaperAngle=signal(DEFAULT_WALLPAPER_ANGLE); readonly wallpaperId=signal(NELVI_DEFAULT_WALLPAPER);
  readonly glassClarity=signal(60); readonly glassContrast=signal(false);
  readonly wallpaperSource=signal<NelviWallpaperSource>('nelvi'); readonly activeExternalWallpaper=signal<NelviExternalWallpaper|null>(null);
  private readonly media=window.matchMedia('(prefers-color-scheme: dark)');
  private brandingAccentColor = '#6673ee';
  private personalAccentSelected = false;
  constructor(){this.media.addEventListener('change',()=>this.apply(this.preference(),undefined,undefined,undefined,undefined,this.wallpaperSource()));}
  apply(theme:NelviTheme,backgroundColor?:string,wallpaperId?:string,wallpaperAccentColor?:string,wallpaperAngle?:number,wallpaperSource:NelviWallpaperSource='nelvi',accentColor?:string):void{
    this.preference.set(theme); if(backgroundColor!==undefined)this.applyBackgroundColor(backgroundColor,false); if(wallpaperAccentColor!==undefined)this.applyWallpaperAccentColor(wallpaperAccentColor,false);if(accentColor!==undefined)this.applyPersonalAccentColor(accentColor,false); if(wallpaperAngle!==undefined)this.applyWallpaperAngle(wallpaperAngle,false); if(wallpaperId!==undefined)this.wallpaperId.set(nelviWallpaper(wallpaperId).id);
    const resolved=theme==='system'?(this.media.matches?'dark':'light'):theme; this.resolved.set(resolved); document.documentElement.setAttribute('data-nelvi-theme',resolved); document.documentElement.style.colorScheme=resolved;this.applyUserAccent();
    if(wallpaperSource!=='unsplash'){this.wallpaperSource.set('nelvi');this.activeExternalWallpaper.set(null);this.applyWallpaper();}
  }
  applyBackgroundColor(value:string,refresh=true):void{const normalized=HEX_COLOR.test((value||'').trim())?value.trim().toLowerCase():DEFAULT_BACKGROUND_COLOR;this.backgroundColor.set(normalized);document.documentElement.style.setProperty('--nelvi-wallpaper-color',normalized);if(refresh&&this.wallpaperSource()==='nelvi')this.applyWallpaper();}
  applyWallpaperAccentColor(value:string,refresh=true):void{const normalized=HEX_COLOR.test((value||'').trim())?value.trim().toLowerCase():DEFAULT_WALLPAPER_ACCENT_COLOR;this.wallpaperAccentColor.set(normalized);document.documentElement.style.setProperty('--nelvi-wallpaper-accent',normalized);if(refresh&&this.wallpaperSource()==='nelvi')this.applyWallpaper();}
  applyPersonalAccentColor(value:string,refresh=true):void{const normalized=HEX_COLOR.test((value||'').trim())?value.trim().toLowerCase():DEFAULT_USER_ACCENT_COLOR;this.accentColor.set(normalized);this.personalAccentSelected=true;if(refresh)this.applyUserAccent();}
  /** Branding is only the fallback. It must not override authenticated user settings. */
  setBrandingAccentColor(value:string):void{
    this.brandingAccentColor=HEX_COLOR.test((value||'').trim())?value.trim().toLowerCase():'#6673ee';
    this.applyUserAccent();
  }
  /** Revert to the public/domain branding when the current user logs out. */
  clearPersonalAccent():void{this.personalAccentSelected=false;this.applyUserAccent();this.applyGlass(60,false);}
  private applyUserAccent():void{
    const root=document.documentElement;
    const color=this.personalAccentSelected?this.accentColor():this.brandingAccentColor;
    root.style.setProperty('--nelvi-accent',color);
    root.style.setProperty('--nelvi-accent-strong',`color-mix(in srgb, ${color} 78%, ${this.resolved()==='dark'?'white':'black'})`);
    root.style.setProperty('--nelvi-accent-soft',`color-mix(in srgb, ${color} ${this.resolved()==='dark'?'19%':'13%'}, var(--nelvi-surface))`);
    root.style.setProperty('--nelvi-focus-ring',`color-mix(in srgb, ${color} 24%, transparent)`);
  }
  applyGlass(clarity:number,contrast:boolean):void{
    const value=Number.isFinite(clarity)?Math.min(100,Math.max(0,Math.round(clarity))):60;
    this.glassClarity.set(value);this.glassContrast.set(contrast===true);
    const root=document.documentElement;
    root.style.setProperty('--nelvi-glass-opacity',contrast?'100%':`${96-Math.round(value*.44)}%`);
    root.style.setProperty('--nelvi-glass-blur',contrast?'0px':`${Math.round(16+value*.12)}px`);
    root.setAttribute('data-nelvi-glass-contrast',contrast===true?'true':'false');
  }
  applyWallpaperAngle(value:number,refresh=true):void{const numeric=Number(value);const normalized=Number.isFinite(numeric)?((Math.round(numeric)%360)+360)%360:DEFAULT_WALLPAPER_ANGLE;this.wallpaperAngle.set(normalized);document.documentElement.style.setProperty('--nelvi-wallpaper-angle',`${normalized}deg`);if(refresh&&this.wallpaperSource()==='nelvi')this.applyWallpaper();}
  applyWallpaperId(value:string):void{this.wallpaperSource.set('nelvi');this.activeExternalWallpaper.set(null);this.wallpaperId.set(nelviWallpaper(value).id);this.applyWallpaper();}
  wallpaperImage(value:string=this.wallpaperId()):string{return nelviWallpaperImage(value,this.wallpaperAngle(),this.resolved());}
  async prepareExternalWallpaper(external:NelviExternalWallpaper|undefined|null,timeoutMs=6500):Promise<boolean>{
    if(!external||external.source!=='unsplash'||!this.validUnsplashImageURL(external.imageUrl)){this.wallpaperSource.set('nelvi');this.activeExternalWallpaper.set(null);this.applyWallpaper();return false;}
    const loaded=await this.preload(external.imageUrl,timeoutMs); if(!loaded){this.wallpaperSource.set('nelvi');this.activeExternalWallpaper.set(null);this.applyWallpaper();return false;}
    this.wallpaperSource.set('unsplash');this.activeExternalWallpaper.set(external);document.documentElement.style.setProperty('--nelvi-wallpaper-fill-top','#263450');document.documentElement.style.setProperty('--nelvi-wallpaper-fill-bottom','#172337');document.documentElement.setAttribute('data-nelvi-wallpaper','unsplash');document.documentElement.style.setProperty('--nelvi-wallpaper-image',`url("${external.imageUrl.replace(/"/g,'%22')}")`);return true;
  }
  private validUnsplashImageURL(raw:string):boolean{try{const u=new URL(raw);return u.protocol==='https:'&&u.hostname==='images.unsplash.com';}catch{return false;}}
  private preload(src:string,timeoutMs:number):Promise<boolean>{return new Promise(resolve=>{const img=new Image();let done=false;const finish=(ok:boolean)=>{if(done)return;done=true;clearTimeout(timer);img.onload=null;img.onerror=null;resolve(ok);};const timer=window.setTimeout(()=>finish(false),Math.max(1000,timeoutMs));img.decoding='async';img.onload=()=>{if(typeof img.decode==='function')img.decode().then(()=>finish(true)).catch(()=>finish(true));else finish(true);};img.onerror=()=>finish(false);img.src=src;if(img.complete&&img.naturalWidth>0)finish(true);});}
  private applyWallpaper():void{
    const wallpaper=nelviWallpaper(this.wallpaperId());
    const style=document.documentElement.style;
    style.setProperty('--nelvi-wallpaper-fill-top',wallpaper.fillTop||this.backgroundColor());
    style.setProperty('--nelvi-wallpaper-fill-bottom',wallpaper.fillBottom||this.backgroundColor());
    // Variants resolve via media queries, with no additional app state and no
    // pixel/image probes on resize. Keep all layers aligned to the same artwork.
    for(const variant of ['ultrawide','superwide','landscape','square','portrait','tall'] as NelviWallpaperVariant[]){
      const property=`--nelvi-wallpaper-image-${variant}`;
      if(wallpaper.assetUrl)style.setProperty(property,nelviWallpaperImage(wallpaper.id,this.wallpaperAngle(),this.resolved(),variant));
      else style.removeProperty(property);
    }
    document.documentElement.setAttribute('data-nelvi-wallpaper',wallpaper.id);
    style.setProperty('--nelvi-wallpaper-image',this.wallpaperImage(wallpaper.id));
  }
}
