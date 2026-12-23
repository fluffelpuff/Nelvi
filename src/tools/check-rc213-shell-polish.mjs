import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};const ok=m=>console.log(`OK  ${m}`);const read=f=>readFileSync(f,'utf8');
const defs=read('backend/internal/systemapps/catalog_generated.go');for(const icon of ['background','building','users','settings','cpu','folder','key','network','addons'])if(!defs.includes(`Icon: "${icon}"`))fail(`managed system app icon missing: ${icon}`);
const runtime=read('backend/internal/server/app_runtime.go');for(const t of ['icon := "app"','systemApp := false','"system": systemApp'])if(!runtime.includes(t))fail(`NAR shell metadata bridge missing ${t}`);
const start=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.ts');if(!start.includes('app.system||app.sourceKind'))fail('managed NAR system apps are not classified as system apps in Start');
ok('managed NAR apps expose shell icons and system classification');
const topbar=read('frontend/src/app/shell/topbar/nelvi-topbar.component.html');for(const t of ['topbar-task-list','topbar-task','window.active','window.minimized','activateTask(window.id)','@for(window of tasks()'])if(!topbar.includes(t))fail(`taskbar surface missing ${t}`);
const topbarTs=read('frontend/src/app/shell/topbar/nelvi-topbar.component.ts');for(const t of ['readonly tasks = computed','this.apps.windows()','this.windows.windows()'])if(!topbarTs.includes(t))fail(`taskbar runtime aggregation missing ${t}`);
const manager=read('frontend/src/app/shell/window-manager/nelvi-window-manager.service.ts');if(!manager.includes('toggleFromTaskbar(id: string)'))fail('window manager taskbar minimize/restore toggle missing');
for(const file of ['frontend/src/app/app.component.scss','frontend/src/app/shell/topbar/nelvi-topbar.component.scss']){
  const source=read(file);let depth=0;
  for(const ch of source){if(ch==='{')depth++;else if(ch==='}'){depth--;if(depth<0)fail(`${file} contains an unmatched closing brace`)}}
  if(depth!==0)fail(`${file} has unbalanced stylesheet braces (${depth})`);
}
ok('shell stylesheets have balanced block delimiters');
const styles=read('frontend/src/app/app.component.scss')+read('frontend/src/app/shell/topbar/nelvi-topbar.component.scss');for(const t of ['.topbar-task.is-active','.topbar-task.is-minimized','.desktop::before','prefers-reduced-motion','--nelvi-wallpaper-color','color-mix(in srgb,var(--nelvi-wallpaper-color)'])if(!styles.includes(t))fail(`shell polish style missing ${t}`);
if(!styles.includes('.desktop::after')||/\.desktop::after\s*\{[^}]*animation\s*:(?!\s*none)/.test(styles))fail('desktop ambience must be static in idle');
const settingsProgram=read('apps/settings/ui/settings.nxsh');for(const t of ['changes.accentColor','changes.backgroundColor','kind="color"'])if(!settingsProgram.includes(t))fail(`background setting missing ${t}`);
const settingsStore=read('backend/internal/store/store.go');if(!/BackgroundColor\s+string/.test(settingsStore))fail('persistent background color field missing');for(const t of ['backgroundcolor','validBackgroundColor'])if(!settingsStore.includes(t))fail(`persistent background color missing ${t}`);
const theme=read('frontend/src/app/core/nelvi-theme.service.ts');for(const t of ['backgroundColor = signal','--nelvi-wallpaper-color','applyBackgroundColor'])if(!theme.includes(t))fail(`theme wallpaper bridge missing ${t}`);
ok('taskbar aggregates real runtime windows; legacy background preferences persist and the appearance UI exposes the accent color');
console.log('\nNELVI RC2.13 SHELL POLISH BUILDFIX CHECK OK');
