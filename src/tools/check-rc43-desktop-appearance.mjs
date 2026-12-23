import { existsSync, readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};const ok=m=>console.log(`OK  ${m}`);const read=f=>readFileSync(f,'utf8');const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

const catalog=read('frontend/src/app/core/nelvi-wallpapers.ts');
const wallpaperIds=[...catalog.matchAll(/\{ id:'([a-z0-9-]+)', nameKey:'wallpaper\.[a-z0-9-]+' \}/g)].map(match=>match[1]);
if(wallpaperIds.length<15)fail(`at least 15 procedural wallpaper styles required, found ${wallpaperIds.length}`);
if(existsSync('frontend/public/wallpapers'))fail('legacy raster wallpaper directory must be removed');
for(const token of ['nelviWallpaperImage','linear-gradient','radial-gradient','conic-gradient','repeating-linear-gradient'])need(catalog,token,`procedural wallpaper renderer missing ${token}`);
ok(`${wallpaperIds.length} local procedural wallpaper styles are shipped without raster assets`);

const theme=read('frontend/src/app/core/nelvi-theme.service.ts');
for(const token of ['readonly wallpaperId','readonly wallpaperAccentColor','readonly wallpaperAngle','--nelvi-wallpaper-image','--nelvi-wallpaper-accent','applyWallpaperId','applyWallpaperAccentColor','applyWallpaperAngle'])need(theme,token,`customizable wallpaper handling missing ${token}`);
ok('theme service supports per-user wallpaper style, two colors and gradient angle');

const settings=read('apps/settings/ui/settings.nxsh')+read('apps/settings/locales/de-DE.json');for(const token of ['wallpaperPicker','changes.wallpaperId','changes.accentColor','Hintergrund'])need(settings,token,`Settings wallpaper controls missing ${token}`);
if(settings.includes('changes.wallpaperAngle')||settings.includes('changes.wallpaperAccentColor'))fail('obsolete gradient tuning must not appear in Settings');
if(!settings.includes('changes.backgroundColor')||!settings.includes('settings.colors.background'))fail('independent background palette must be available');
ok('Settings app exposes wallpaper choice and independent fixed accent/background palettes');

const store=read('backend/internal/store/store.go');for(const token of ['WallpaperID','WallpaperAccentColor','WallpaperAngle','"ui", "wallpaper"','"ui", "wallpaperaccentcolor"','"ui", "wallpaperangle"'])need(store,token,`persistent user wallpaper setting missing ${token}`);
const server=read('backend/internal/server/server.go');for(const token of ['distributionDefaultWallpaper','settings.WallpaperID = s.distributionDefaultWallpaper()'])need(server,token,`distribution wallpaper default handling missing ${token}`);
const settingsServer=read('backend/internal/server/settings.go');for(const token of ['WallpaperID','WallpaperAccentColor','WallpaperAngle','validWallpaperID'])need(settingsServer,token,`settings API wallpaper contract missing ${token}`);
ok('wallpaper preferences persist per user and fall back to the selected distribution default');

for(const file of ['distributions/nelvi/distribution.json','distributions/nelvi-minimal/distribution.json'])need(read(file),'"wallpaper": "silk"',`${file} does not select the procedural wallpaper default`);
const desktop=read('frontend/src/app/app.component.scss');for(const token of ['background-image:var(--nelvi-wallpaper-image)','--nelvi-wallpaper-accent','background-size:cover'])need(desktop,token,`desktop wallpaper renderer missing ${token}`);
ok('RC4.3 desktop appearance contract is preserved by the procedural wallpaper system');
console.log('\nNelvi 1.0 RC4.3 DESKTOP & APPEARANCE CHECK OK');
