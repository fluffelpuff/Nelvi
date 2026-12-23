import type { NelviLanguageTransitionService } from './nelvi-language-transition.service';
import type { NelviLocaleService } from './nelvi-locale.service';
import type { NelviExternalWallpaper, NelviTheme, NelviWallpaperSource } from './nelvi.models';
import type { NelviThemeService } from './nelvi-theme.service';

/** The parts of a `settings.update` answer the Shell has to take over. */
export interface NelviSettingsAnswer {
  theme?: NelviTheme;
  accentColor?: string;
  backgroundColor?: string;
  wallpaperAccentColor?: string;
  wallpaperAngle?: number;
  glassClarity?: number;
  glassContrast?: boolean;
  wallpaperId?: string;
  wallpaperSource?: NelviWallpaperSource;
  wallpaperExternal?: NelviExternalWallpaper | null;
  locale?: string;
  resolvedLocale?: string;
}

/** Makes saved settings the appearance and language of the Shell. Used by both application engines. */
export async function applyNelviSettings(
  settings: NelviSettingsAnswer,
  theme: NelviThemeService,
  locale: NelviLocaleService,
  languageTransition: NelviLanguageTransitionService,
): Promise<void> {
  theme.apply(settings.theme || theme.preference(), settings.backgroundColor || theme.backgroundColor(), settings.wallpaperId || theme.wallpaperId(), settings.wallpaperAccentColor || theme.wallpaperAccentColor(), settings.wallpaperAngle ?? theme.wallpaperAngle(), settings.wallpaperSource || 'nelvi', settings.accentColor);
  theme.applyGlass(settings.glassClarity ?? theme.glassClarity(), settings.glassContrast ?? theme.glassContrast());
  if (settings.wallpaperSource === 'unsplash' && settings.wallpaperExternal) await theme.prepareExternalWallpaper(settings.wallpaperExternal);
  if (settings.locale || settings.resolvedLocale) await languageTransition.apply(settings.locale || locale.preference(), settings.resolvedLocale || locale.resolved());
}
