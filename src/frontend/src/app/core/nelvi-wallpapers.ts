export interface NelviWallpaper {
  id: string;
  nameKey: string;
  assetUrl?: string;
  fillTop?: string;
  fillBottom?: string;
}

export const NELVI_DEFAULT_WALLPAPER = 'silk';

export const NELVI_WALLPAPERS: readonly NelviWallpaper[] = [
  { id:'silk', nameKey:'wallpaper.silk' },
  { id:'mesh', nameKey:'wallpaper.mesh' },
  { id:'halo', nameKey:'wallpaper.halo' },
  { id:'prism', nameKey:'wallpaper.prism' },
  { id:'ribbons', nameKey:'wallpaper.ribbons' },
  { id:'waves', nameKey:'wallpaper.waves' },
  { id:'orbit', nameKey:'wallpaper.orbit' },
  { id:'facets', nameKey:'wallpaper.facets' },
  { id:'grid', nameKey:'wallpaper.grid' },
  { id:'strata', nameKey:'wallpaper.strata' },
  { id:'comet', nameKey:'wallpaper.comet' },
  { id:'dunes', nameKey:'wallpaper.dunes' },
  { id:'horizon', nameKey:'wallpaper.horizon' },
  { id:'pulse', nameKey:'wallpaper.pulse' },
  { id:'lattice', nameKey:'wallpaper.lattice' },
  { id:'nebula', nameKey:'wallpaper.nebula' },
  { id:'folds', nameKey:'wallpaper.folds' },
  { id:'studio', nameKey:'wallpaper.studio' },
  { id:'collection-aurora-glas', nameKey:'wallpaper.collection-aurora-glas', assetUrl:'/wallpaper-collection/01-aurora-glas.svg', fillTop:'#061b48', fillBottom:'#063b55' },
  { id:'collection-blaue-seide', nameKey:'wallpaper.collection-blaue-seide', assetUrl:'/wallpaper-collection/02-blaue-seide.svg', fillTop:'#dcefff', fillBottom:'#6eb0e8' },
  { id:'collection-lichtbrise', nameKey:'wallpaper.collection-lichtbrise', assetUrl:'/wallpaper-collection/03-lichtbrise.svg', fillTop:'#1264b6', fillBottom:'#b6ecff' },
  { id:'collection-violette-facetten', nameKey:'wallpaper.collection-violette-facetten', assetUrl:'/wallpaper-collection/04-violette-facetten.svg', fillTop:'#281046', fillBottom:'#a74868' },
  { id:'collection-fliessende-wellen', nameKey:'wallpaper.collection-fliessende-wellen', assetUrl:'/wallpaper-collection/05-fliessende-wellen.svg', fillTop:'#064a87', fillBottom:'#057782' },
  { id:'collection-sommerwiese', nameKey:'wallpaper.collection-sommerwiese', assetUrl:'/wallpaper-collection/06-sommerwiese.svg', fillTop:'#0872ba', fillBottom:'#369b4c' },
  { id:'collection-sanfte-huegel', nameKey:'wallpaper.collection-sanfte-huegel', assetUrl:'/wallpaper-collection/07-sanfte-huegel.svg', fillTop:'#147dc8', fillBottom:'#54ae47' },
  { id:'collection-morgenlicht', nameKey:'wallpaper.collection-morgenlicht', assetUrl:'/wallpaper-collection/08-morgenlicht.svg', fillTop:'#357baf', fillBottom:'#486d48' },
  { id:'collection-herbstgold', nameKey:'wallpaper.collection-herbstgold', assetUrl:'/wallpaper-collection/09-herbstgold.svg', fillTop:'#2772b0', fillBottom:'#bd7646' },
  { id:'collection-fruehlingsblumen', nameKey:'wallpaper.collection-fruehlingsblumen', assetUrl:'/wallpaper-collection/10-fruehlingsblumen.svg', fillTop:'#1684c7', fillBottom:'#40a95a' },
  { id:'collection-kuestenblick', nameKey:'wallpaper.collection-kuestenblick', assetUrl:'/wallpaper-collection/11-kuestenblick.svg', fillTop:'#1784ce', fillBottom:'#083e75' },
  { id:'collection-fjordmorgen', nameKey:'wallpaper.collection-fjordmorgen', assetUrl:'/wallpaper-collection/12-fjordmorgen.svg', fillTop:'#286595', fillBottom:'#1a5069' },
  { id:'collection-bergsee', nameKey:'wallpaper.collection-bergsee', assetUrl:'/wallpaper-collection/13-bergsee.svg', fillTop:'#166dbe', fillBottom:'#143d58' },
  { id:'collection-mondwiese', nameKey:'wallpaper.collection-mondwiese', assetUrl:'/wallpaper-collection/14-mondwiese.svg', fillTop:'#081936', fillBottom:'#233e64' },
  { id:'collection-violette-daemmerung', nameKey:'wallpaper.collection-violette-daemmerung', assetUrl:'/wallpaper-collection/15-violette-daemmerung.svg', fillTop:'#151b55', fillBottom:'#75528a' },
  { id:'collection-sternennacht', nameKey:'wallpaper.collection-sternennacht', assetUrl:'/wallpaper-collection/16-sternennacht.svg', fillTop:'#07112e', fillBottom:'#172953' }
];

export function nelviWallpaper(id: string | undefined | null): NelviWallpaper {
  return NELVI_WALLPAPERS.find(item => item.id === id) || NELVI_WALLPAPERS[0];
}

export type NelviWallpaperVariant = 'standard' | 'ultrawide' | 'superwide' | 'landscape' | 'square' | 'portrait' | 'tall';

/** A curated wallpaper keeps one ID/settings entry; its responsive artboards are
 * assets of that same motif, not separate wallpapers or duplicated settings. */
export function nelviWallpaperVariantUrl(wallpaper: NelviWallpaper, variant: NelviWallpaperVariant): string | undefined {
  if (!wallpaper.assetUrl) return undefined;
  return variant === 'standard' ? wallpaper.assetUrl : wallpaper.assetUrl.replace(/\.svg$/i, `--${variant}.svg`);
}

export function nelviWallpaperImage(id: string | undefined | null, angle = 135, mode: 'light' | 'dark' = 'light', variant: NelviWallpaperVariant = 'standard'): string {
  const wallpaper = nelviWallpaper(id);
  // Bundled vector artwork is deliberately left untouched by accent settings.
  if (wallpaper.assetUrl) return `url("${nelviWallpaperVariantUrl(wallpaper, variant)}")`;
  const a = Number.isFinite(angle) ? ((Math.round(angle) % 360) + 360) % 360 : 135;
  const p = 'var(--nelvi-wallpaper-color)';
  const q = 'var(--nelvi-wallpaper-accent)';
  const pSoft = `color-mix(in srgb,${p} 62%,transparent)`;
  const qSoft = `color-mix(in srgb,${q} 58%,transparent)`;
  const pDeep = mode === 'dark' ? `color-mix(in srgb,${p} 52%,#07101c)` : `color-mix(in srgb,${p} 34%,#f7f9fc)`;
  const qDeep = mode === 'dark' ? `color-mix(in srgb,${q} 48%,#07101c)` : `color-mix(in srgb,${q} 32%,#f7f9fc)`;
  const pLight = `color-mix(in srgb,${p} 66%,#fff)`;
  const qLight = `color-mix(in srgb,${q} 62%,#fff)`;

  switch (wallpaper.id) {
    case 'mesh':
      return `radial-gradient(circle at 18% 18%,${pSoft} 0 0,transparent 34%),radial-gradient(circle at 82% 24%,${qSoft} 0 0,transparent 38%),radial-gradient(circle at 58% 82%,color-mix(in srgb,${p} 38%,${q}) 0 0,transparent 42%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'halo':
      return `radial-gradient(circle at 50% 48%,transparent 0 17%,color-mix(in srgb,${q} 38%,transparent) 18% 22%,transparent 23% 34%,color-mix(in srgb,${p} 30%,transparent) 35% 39%,transparent 40%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'prism':
      return `conic-gradient(from ${a}deg at 54% 46%,${pDeep},${q},${pLight},${qDeep},${pDeep}),radial-gradient(circle at 50% 50%,transparent 0 42%,rgba(7,16,28,.24) 100%)`;
    case 'ribbons':
      return `linear-gradient(${a}deg,transparent 0 24%,${pSoft} 25% 34%,transparent 35% 46%,${qSoft} 47% 58%,transparent 59% 72%,color-mix(in srgb,${p} 34%,${q}) 73% 82%,transparent 83%),linear-gradient(${(a + 34) % 360}deg,${pDeep},${qDeep})`;
    case 'waves':
      return `radial-gradient(ellipse at 12% 64%,transparent 0 34%,${pSoft} 35% 38%,transparent 39% 48%,${qSoft} 49% 52%,transparent 53%),radial-gradient(ellipse at 88% 36%,transparent 0 30%,${qSoft} 31% 35%,transparent 36% 46%,${pSoft} 47% 50%,transparent 51%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'orbit':
      return `radial-gradient(circle at 68% 34%,color-mix(in srgb,${q} 72%,#fff) 0 3%,transparent 3.5%),radial-gradient(circle at 68% 34%,transparent 0 15%,${qSoft} 15.5% 16.5%,transparent 17% 29%,${pSoft} 29.5% 30.5%,transparent 31%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'facets':
      return `conic-gradient(from ${a}deg at 28% 64%,${pDeep} 0 16%,${p} 16% 31%,${qDeep} 31% 47%,${q} 47% 63%,${pLight} 63% 78%,${qLight} 78% 100%)`;
    case 'grid':
      return `repeating-linear-gradient(0deg,transparent 0 31px,color-mix(in srgb,${q} 18%,transparent) 32px),repeating-linear-gradient(90deg,transparent 0 31px,color-mix(in srgb,${p} 18%,transparent) 32px),radial-gradient(circle at 22% 18%,${pSoft},transparent 42%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'strata':
      return `repeating-linear-gradient(${a}deg,color-mix(in srgb,${p} 70%,#07101c) 0 8%,color-mix(in srgb,${p} 42%,${q}) 8% 16%,color-mix(in srgb,${q} 66%,#07101c) 16% 25%,color-mix(in srgb,${q} 38%,${p}) 25% 34%)`;
    case 'comet':
      return `radial-gradient(circle at 74% 28%,${qLight} 0 2%,${qSoft} 3% 8%,transparent 18%),linear-gradient(${(a + 28) % 360}deg,transparent 0 46%,${qSoft} 47% 49%,color-mix(in srgb,${p} 35%,transparent) 50% 53%,transparent 55%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'dunes':
      return `radial-gradient(ellipse at 15% 112%,${pLight} 0 42%,transparent 43%),radial-gradient(ellipse at 58% 112%,color-mix(in srgb,${p} 44%,${q}) 0 47%,transparent 48%),radial-gradient(ellipse at 102% 112%,${qLight} 0 52%,transparent 53%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'horizon':
      return `radial-gradient(circle at 50% 64%,color-mix(in srgb,${q} 72%,#fff) 0 7%,${qSoft} 8% 18%,transparent 32%),linear-gradient(180deg,${pDeep} 0 54%,color-mix(in srgb,${p} 48%,${q}) 55% 58%,${qDeep} 59% 100%)`;
    case 'pulse':
      return `radial-gradient(circle at 50% 50%,${qLight} 0 2%,transparent 3% 9%,${qSoft} 10% 11%,transparent 12% 21%,${pSoft} 22% 23%,transparent 24% 36%,color-mix(in srgb,${q} 22%,transparent) 37% 38%,transparent 39%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'lattice':
      return `repeating-linear-gradient(${a}deg,transparent 0 22px,color-mix(in srgb,${p} 22%,transparent) 23px 24px),repeating-linear-gradient(${(180 - a + 360) % 360}deg,transparent 0 22px,color-mix(in srgb,${q} 22%,transparent) 23px 24px),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'nebula':
      return `radial-gradient(ellipse at 22% 28%,${pSoft} 0,transparent 40%),radial-gradient(ellipse at 78% 34%,${qSoft} 0,transparent 38%),radial-gradient(ellipse at 55% 78%,color-mix(in srgb,${p} 34%,${q}) 0,transparent 46%),radial-gradient(circle at 70% 18%,rgba(255,255,255,.42) 0 1px,transparent 2px),radial-gradient(circle at 34% 64%,rgba(255,255,255,.28) 0 1px,transparent 2px),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'folds':
      return `linear-gradient(${a}deg,transparent 0 24%,color-mix(in srgb,${p} 34%,transparent) 25% 49%,transparent 50%),linear-gradient(${(a + 90) % 360}deg,transparent 0 38%,color-mix(in srgb,${q} 28%,transparent) 39% 62%,transparent 63%),conic-gradient(from ${a}deg at 50% 50%,${pDeep},${qDeep},${p},${q},${pDeep})`;
    case 'studio':
      return `radial-gradient(ellipse at 50% -10%,color-mix(in srgb,${p} 46%,#fff) 0,transparent 54%),radial-gradient(ellipse at 50% 118%,color-mix(in srgb,${q} 52%,#07101c) 0,transparent 58%),linear-gradient(${a}deg,${pDeep},${qDeep})`;
    case 'silk':
    default:
      return `radial-gradient(ellipse at 18% 16%,${pLight} 0,transparent 38%),radial-gradient(ellipse at 82% 78%,${qSoft} 0,transparent 42%),linear-gradient(${a}deg,${pDeep} 0%,color-mix(in srgb,${p} 44%,${q}) 48%,${qDeep} 100%)`;
  }
}
